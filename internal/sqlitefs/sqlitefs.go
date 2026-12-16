// Package sqlitefs lets agents and scripts operate on ordinary SQLite database
// files stored in the stache filesystem.
package sqlitefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/1984vc/1984-stache/internal/store"
	"modernc.org/sqlite"
)

const (
	maxSQLBytes    = 64 * 1024
	defaultMaxRows = 500
	maxMaxRows     = 5000
	queryTimeout   = 10 * time.Second
	execTimeout    = 15 * time.Second
)

type QueryResult struct {
	Path      string   `json:"path,omitempty"`
	SHA256    string   `json:"sha256,omitempty"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"rowCount"`
	Truncated bool     `json:"truncated"`
}

type ExecResult struct {
	Path            string `json:"path,omitempty"`
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	RowsAffected    int64  `json:"rowsAffected"`
	LastInsertRowID int64  `json:"lastInsertRowid"`
}

var (
	locksMu   sync.Mutex
	pathLocks = map[string]*sync.Mutex{}

	sqliteDriverOnce sync.Once
)

const sqliteDriverName = "stache-sqlite"

// ensureSQLiteDriver registers an isolated SQLite driver whose connections
// always install an authorizer policy selected by the DSN's _stache_authz
// parameter ("ro" or "rw"). This prevents user SQL from attaching external
// database files, escaping transactions, or running dangerous pragmas.
func ensureSQLiteDriver() {
	sqliteDriverOnce.Do(func() {
		drv := &sqlite.Driver{}
		drv.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, dsn string) error {
			u, err := url.Parse(dsn)
			if err != nil {
				return fmt.Errorf("invalid sqlite dsn: %w", err)
			}
			policy := u.Query().Get("_stache_authz")
			if policy != "ro" && policy != "rw" {
				return errors.New("sqlite connection missing authorizer policy")
			}
			reg, ok := conn.(sqlite.AuthorizerRegisterer)
			if !ok {
				return errors.New("sqlite driver does not support authorizers")
			}
			return reg.RegisterAuthorizer(authorizerFor(policy == "ro", false))
		})
		sql.Register(sqliteDriverName, drv)
	})
}

// readOnlyPragmas are introspection pragmas safe to allow for SQLite apps.
var readOnlyPragmas = map[string]bool{
	"collation_list":    true,
	"compile_options":   true,
	"database_list":     true,
	"foreign_key_list":  true,
	"foreign_key_check": true,
	"freelist_count":    true,
	"function_list":     true,
	"index_info":        true,
	"index_list":        true,
	"index_xinfo":       true,
	"integrity_check":   true,
	"module_list":       true,
	"page_count":        true,
	"page_size":         true,
	"pragma_list":       true,
	"quick_check":       true,
	"table_info":        true,
	"table_list":        true,
	"table_xinfo":       true,
}

func pragmaAllowed(searchAll bool, arg1, arg2 string) bool {
	name := strings.ToLower(strings.TrimSpace(arg1))
	if readOnlyPragmas[name] {
		return true
	}
	switch name {
	case "encoding", "journal_mode", "synchronous", "foreign_keys", "busy_timeout", "schema_version":
		return arg2 == ""
	case "user_version":
		return searchAll || arg2 == ""
	}
	return false
}

func authorizerFor(readOnly, allowTx bool) sqlite.AuthorizerFn {
	return func(action sqlite.AuthorizerActionCode, arg1, arg2, databaseName, triggerOrView string) sqlite.AuthorizerReturnCode {
		switch action {
		case sqlite.AuthAttach, sqlite.AuthDetach:
			return sqlite.AuthorizerDeny
		case sqlite.AuthFunction:
			if strings.EqualFold(strings.TrimSpace(arg1), "load_extension") ||
				strings.EqualFold(strings.TrimSpace(arg2), "load_extension") {
				return sqlite.AuthorizerDeny
			}
			return sqlite.AuthorizerOK
		case sqlite.AuthPragma:
			if !pragmaAllowed(!readOnly, arg1, arg2) {
				return sqlite.AuthorizerDeny
			}
			return sqlite.AuthorizerOK
		case sqlite.AuthTransaction, sqlite.AuthSavepoint:
			if !allowTx {
				return sqlite.AuthorizerDeny
			}
			return sqlite.AuthorizerOK
		}
		if readOnly {
			switch action {
			case sqlite.AuthSelect, sqlite.AuthRead, sqlite.AuthRecursive:
				return sqlite.AuthorizerOK
			default:
				return sqlite.AuthorizerDeny
			}
		}
		return sqlite.AuthorizerOK
	}
}

func lockPath(abs string) func() {
	locksMu.Lock()
	m := pathLocks[abs]
	if m == nil {
		m = &sync.Mutex{}
		pathLocks[abs] = m
	}
	locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

// Query runs a read-only SQL query against an existing SQLite file in the store.
func Query(ctx context.Context, st *store.Store, rawPath, sqlText string, params []any, maxRows int) (QueryResult, error) {
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return QueryResult{}, err
	}
	abs, err := st.AbsPath(rel)
	if err != nil {
		return QueryResult{}, err
	}
	info, err := os.Stat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return QueryResult{}, store.ErrNotFound
	}
	if err != nil {
		return QueryResult{}, err
	}
	if info.IsDir() {
		return QueryResult{}, fmt.Errorf("%w: path is a directory", store.ErrBadRequest)
	}
	if err := validateSQL(sqlText); err != nil {
		return QueryResult{}, err
	}
	if maxRows <= 0 {
		maxRows = defaultMaxRows
	}
	if maxRows > maxMaxRows {
		maxRows = maxMaxRows
	}
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	res, err := queryFile(qctx, abs, sqlText, params, maxRows)
	if err != nil {
		return QueryResult{}, err
	}
	res.Path = "/" + rel
	res.SHA256, _, _ = fileSHA(abs)
	return res, nil
}

// Exec runs a write SQL statement (or several statements) inside a transaction
// against a SQLite file. It can create the file when create is true and supports
// optimistic concurrency via expectedSHA (use "" to require non-existence).
func Exec(ctx context.Context, st *store.Store, rawPath, sqlText string, params []any, create bool, expectedSHA *string) (ExecResult, error) {
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return ExecResult{}, err
	}
	abs, err := st.AbsPath(rel)
	if err != nil {
		return ExecResult{}, err
	}
	if err := validateSQL(sqlText); err != nil {
		return ExecResult{}, err
	}

	unlock := lockPath(abs)
	defer unlock()

	actual, exists, err := fileSHA(abs)
	if err != nil {
		return ExecResult{}, err
	}
	if exists {
		info, err := os.Stat(abs)
		if err != nil {
			return ExecResult{}, err
		}
		if info.IsDir() {
			return ExecResult{}, fmt.Errorf("%w: path is a directory", store.ErrBadRequest)
		}
	}
	if !exists && !create {
		return ExecResult{}, store.ErrNotFound
	}
	if expectedSHA != nil && actual != *expectedSHA {
		return ExecResult{}, &store.ConflictError{Path: rel, Expected: *expectedSHA, Actual: actual}
	}
	if !exists {
		parent := ""
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			parent = rel[:i]
		}
		if parent != "" {
			if err := st.MkdirAll(parent); err != nil {
				return ExecResult{}, err
			}
		}
	}

	ectx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	res, err := execAbs(ectx, abs, exists, sqlText, params)
	if err != nil {
		if !exists {
			_ = os.Remove(abs)
			_ = os.Remove(abs + "-journal")
		}
		return ExecResult{}, err
	}
	res.Path = "/" + rel
	return res, nil
}

// QueryBytes runs a read-only query against a SQLite database supplied as bytes
// (used by the transactional JavaScript runtime).
func QueryBytes(ctx context.Context, data []byte, sqlText string, params []any, maxRows int) (QueryResult, error) {
	if len(data) == 0 {
		return QueryResult{}, store.ErrNotFound
	}
	if err := validateSQL(sqlText); err != nil {
		return QueryResult{}, err
	}
	if maxRows <= 0 {
		maxRows = defaultMaxRows
	}
	if maxRows > maxMaxRows {
		maxRows = maxMaxRows
	}
	dir, err := os.MkdirTemp("", "stache-sqlite-query-*")
	if err != nil {
		return QueryResult{}, err
	}
	defer os.RemoveAll(dir)
	abs := filepath.Join(dir, "db.sqlite")
	if err := os.WriteFile(abs, data, 0o600); err != nil {
		return QueryResult{}, err
	}
	qctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	res, err := queryFile(qctx, abs, sqlText, params, maxRows)
	if err != nil {
		return QueryResult{}, err
	}
	sum := sha256.Sum256(data)
	res.SHA256 = hex.EncodeToString(sum[:])
	return res, nil
}

// ExecBytes applies SQL statements to a SQLite database supplied as bytes and
// returns the resulting database bytes. Empty input creates a new database.
func ExecBytes(ctx context.Context, data []byte, sqlText string, params []any) ([]byte, ExecResult, error) {
	if err := validateSQL(sqlText); err != nil {
		return nil, ExecResult{}, err
	}
	dir, err := os.MkdirTemp("", "stache-sqlite-exec-*")
	if err != nil {
		return nil, ExecResult{}, err
	}
	defer os.RemoveAll(dir)
	abs := filepath.Join(dir, "db.sqlite")
	exists := len(data) > 0
	if exists {
		if err := os.WriteFile(abs, data, 0o600); err != nil {
			return nil, ExecResult{}, err
		}
	}
	ectx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	res, err := execAbs(ectx, abs, exists, sqlText, params)
	if err != nil {
		return nil, ExecResult{}, err
	}
	out, err := os.ReadFile(abs)
	if err != nil {
		return nil, ExecResult{}, err
	}
	sum := sha256.Sum256(out)
	res.SHA256 = hex.EncodeToString(sum[:])
	res.Size = int64(len(out))
	return out, res, nil
}

func validateSQL(sqlText string) error {
	if strings.TrimSpace(sqlText) == "" {
		return fmt.Errorf("%w: sql is required", store.ErrBadRequest)
	}
	if len(sqlText) > maxSQLBytes {
		return fmt.Errorf("%w: sql exceeds %d bytes", store.ErrBadRequest, maxSQLBytes)
	}
	return nil
}

func openDSN(abs string, params url.Values) string {
	u := &url.URL{Scheme: "file", Path: abs, RawQuery: params.Encode()}
	return u.String()
}

func queryFile(ctx context.Context, abs, sqlText string, params []any, maxRows int) (QueryResult, error) {
	ensureSQLiteDriver()
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("_busy_timeout", "5000")
	q.Set("_query_only", "1")
	q.Set("_defensive", "1")
	q.Set("_pragma", "trusted_schema = OFF")
	q.Set("_stache_authz", "ro")
	db, err := sql.Open(sqliteDriverName, openDSN(abs, q))
	if err != nil {
		return QueryResult{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.QueryContext(ctx, sqlText, params...)
	if err != nil {
		return QueryResult{}, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return QueryResult{}, err
	}
	out := QueryResult{Columns: cols, Rows: [][]any{}}
	for rows.Next() {
		if len(out.Rows) >= maxRows {
			out.Truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return QueryResult{}, err
		}
		for i, v := range vals {
			vals[i] = normalizeValue(v)
		}
		out.Rows = append(out.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return QueryResult{}, err
	}
	out.RowCount = len(out.Rows)
	return out, nil
}

func execAbs(ctx context.Context, abs string, exists bool, sqlText string, params []any) (ExecResult, error) {
	ensureSQLiteDriver()
	q := url.Values{}
	if exists {
		q.Set("mode", "rw")
	} else {
		q.Set("mode", "rwc")
	}
	q.Set("_busy_timeout", "5000")
	q.Set("_defensive", "1")
	q.Set("_journal_mode", "DELETE")
	q.Set("_pragma", "trusted_schema = OFF")
	q.Set("_stache_authz", "rw")
	db, err := sql.Open(sqliteDriverName, openDSN(abs, q))
	if err != nil {
		return ExecResult{}, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		return ExecResult{}, err
	}
	defer conn.Close()

	setPolicy := func(allowTx bool) error {
		return conn.Raw(func(driverConn any) error {
			reg, ok := driverConn.(sqlite.AuthorizerRegisterer)
			if !ok {
				return errors.New("sqlite driver does not support authorizers")
			}
			return reg.RegisterAuthorizer(authorizerFor(false, allowTx))
		})
	}

	// Begin the transaction with a policy that permits our own transaction
	// statements, then switch to a policy that denies transaction control and
	// dangerous operations while user SQL runs.
	if err := setPolicy(true); err != nil {
		return ExecResult{}, err
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return ExecResult{}, err
	}
	if err := setPolicy(false); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return ExecResult{}, err
	}
	res, err := conn.ExecContext(ctx, sqlText, params...)
	if err != nil {
		_ = setPolicy(true)
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return ExecResult{}, wrapExecError(err)
	}
	rowsAffected, _ := res.RowsAffected()
	lastID, _ := res.LastInsertId()
	if err := setPolicy(true); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return ExecResult{}, err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		return ExecResult{}, wrapExecError(err)
	}
	if err := conn.Close(); err != nil {
		return ExecResult{}, err
	}
	if err := db.Close(); err != nil {
		return ExecResult{}, err
	}
	closed = true
	info, err := os.Stat(abs)
	if err != nil {
		return ExecResult{}, err
	}
	sha, _, err := fileSHA(abs)
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{
		SHA256:          sha,
		Size:            info.Size(),
		RowsAffected:    rowsAffected,
		LastInsertRowID: lastID,
	}, nil
}

func wrapExecError(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "cannot start a transaction within a transaction") ||
		strings.Contains(msg, "cannot commit - no transaction is active") ||
		strings.Contains(msg, "cannot rollback - no transaction is active") ||
		strings.Contains(msg, "not authorized") {
		return fmt.Errorf("%w (sqlite_exec already runs your SQL inside an automatic transaction; remove BEGIN/COMMIT/ROLLBACK and send statements directly; ATTACH/DETACH, unsafe PRAGMAs, and load_extension are not allowed)", err)
	}
	return err
}

func normalizeValue(v any) any {
	switch x := v.(type) {
	case []byte:
		if utf8.Valid(x) {
			return string(x)
		}
		return base64.StdEncoding.EncodeToString(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	default:
		return v
	}
}

func fileSHA(abs string) (string, bool, error) {
	f, err := os.Open(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	return hex.EncodeToString(h.Sum(nil)), true, nil
}
