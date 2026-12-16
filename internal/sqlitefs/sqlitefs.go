// Package sqlitefs lets agents and scripts operate on ordinary SQLite database
// files stored in the stache filesystem.
package sqlitefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/1984vc/1984-stache/internal/filehash"
	"github.com/1984vc/1984-stache/internal/fslock"
	"github.com/1984vc/1984-stache/internal/store"
	"modernc.org/sqlite"
)

const (
	maxSQLBytes        = 64 * 1024
	maxBatchStatements = 200
	defaultMaxRows     = 500
	maxMaxRows         = 5000
	queryTimeout       = 10 * time.Second
	execTimeout        = 15 * time.Second
	// Writers must wait for a concurrent read transaction (bounded by
	// queryTimeout) instead of failing with SQLITE_BUSY after 5s. Keep the
	// write busy wait below execTimeout, and the reader wait below queryTimeout.
	queryBusyTimeoutMS = 9000
	writeBusyTimeoutMS = 12000
)

type ExecOptions struct {
	// ForeignKeys controls PRAGMA foreign_keys for this operation. Nil means
	// enabled (the default). Set false for schema migrations that rebuild
	// referenced tables and need FK enforcement temporarily suspended.
	ForeignKeys *bool
}

func (o ExecOptions) foreignKeysEnabled() bool {
	return o.ForeignKeys == nil || *o.ForeignKeys
}

type Statement struct {
	SQL    string `json:"sql"`
	Params []any  `json:"params,omitempty"`
}

type StatementResult struct {
	Columns         []string `json:"columns,omitempty"`
	Rows            [][]any  `json:"rows,omitempty"`
	RowCount        int      `json:"rowCount,omitempty"`
	RowsAffected    int64    `json:"rowsAffected"`
	LastInsertRowID int64    `json:"lastInsertRowid"`
	Truncated       bool     `json:"truncated,omitempty"`
}

type QueryResult struct {
	Path      string   `json:"path,omitempty"`
	SHA256    string   `json:"sha256,omitempty"`
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	RowCount  int      `json:"rowCount"`
	Truncated bool     `json:"truncated"`
}

type ExecResult struct {
	Path            string   `json:"path,omitempty"`
	SHA256          string   `json:"sha256"`
	Size            int64    `json:"size"`
	RowsAffected    int64    `json:"rowsAffected"`
	LastInsertRowID int64    `json:"lastInsertRowid"`
	Columns         []string `json:"columns,omitempty"`
	Rows            [][]any  `json:"rows,omitempty"`
	RowCount        int      `json:"rowCount,omitempty"`
	Truncated       bool     `json:"truncated,omitempty"`
}

type BatchResult struct {
	Path       string            `json:"path,omitempty"`
	SHA256     string            `json:"sha256"`
	Size       int64             `json:"size"`
	Statements []StatementResult `json:"statements"`
}

var (
	locksMu   sync.Mutex
	pathLocks = map[string]*sync.Mutex{}
)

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

type sqliteConnector struct {
	drv *sqlite.Driver
	dsn string
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.drv.Open(c.dsn)
}

func (c *sqliteConnector) Driver() driver.Driver { return c.drv }

// openDB opens a private SQLite driver whose authorizer and stache_actor SQL
// functions are scoped to this database handle only. No process-global driver
// state is shared between requests.
func openDB(abs string, q url.Values, readOnly bool, actor Actor) (*sql.DB, error) {
	drv := &sqlite.Driver{}
	drv.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		reg, ok := conn.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("sqlite driver does not support authorizers")
		}
		return reg.RegisterAuthorizer(authorizerFor(readOnly, false))
	})
	email := actor.Email
	via := actor.Via
	if err := drv.RegisterFunction("stache_actor", &sqlite.FunctionImpl{
		NArgs: 0,
		Scalar: func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			return email, nil
		},
	}); err != nil {
		return nil, err
	}
	if err := drv.RegisterFunction("stache_actor_via", &sqlite.FunctionImpl{
		NArgs: 0,
		Scalar: func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			return via, nil
		},
	}); err != nil {
		return nil, err
	}
	dsn := openDSN(abs, q)
	return sql.OpenDB(&sqliteConnector{drv: drv, dsn: dsn}), nil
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
	res, err := queryFile(qctx, abs, sqlText, params, maxRows, ActorFromContext(ctx))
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
	return ExecWithOptions(ctx, st, rawPath, sqlText, params, create, expectedSHA, ExecOptions{})
}

// ExecWithOptions is Exec with per-operation options.
func ExecWithOptions(ctx context.Context, st *store.Store, rawPath, sqlText string, params []any, create bool, expectedSHA *string, opts ExecOptions) (ExecResult, error) {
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

	rootUnlock := fslock.RLock(st.Root())
	defer rootUnlock()
	unlock := lockPath(abs)
	defer unlock()

	exists, err := checkWriteTarget(abs, create, expectedSHA, rel)
	if err != nil {
		return ExecResult{}, err
	}
	if !exists {
		if err := mkdirParent(st, rel); err != nil {
			return ExecResult{}, err
		}
	}

	ectx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	results, err := execStatementsAbs(ectx, abs, exists, ActorFromContext(ctx), opts.foreignKeysEnabled(), []Statement{{SQL: sqlText, Params: params}})
	if err != nil {
		if !exists {
			_ = os.Remove(abs)
			_ = os.Remove(abs + "-journal")
		}
		return ExecResult{}, err
	}
	res, err := resultForFile("/"+rel, abs, results[0])
	if err != nil {
		return ExecResult{}, err
	}
	return res, nil
}

// Batch executes a slice of parameterized statements inside a single automatic
// BEGIN IMMEDIATE transaction. Every statement commits or all roll back.
func Batch(ctx context.Context, st *store.Store, rawPath string, stmts []Statement, create bool, expectedSHA *string, opts ExecOptions) (BatchResult, error) {
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return BatchResult{}, err
	}
	abs, err := st.AbsPath(rel)
	if err != nil {
		return BatchResult{}, err
	}
	if err := validateBatch(stmts); err != nil {
		return BatchResult{}, err
	}

	rootUnlock := fslock.RLock(st.Root())
	defer rootUnlock()
	unlock := lockPath(abs)
	defer unlock()

	exists, err := checkWriteTarget(abs, create, expectedSHA, rel)
	if err != nil {
		return BatchResult{}, err
	}
	if !exists {
		if err := mkdirParent(st, rel); err != nil {
			return BatchResult{}, err
		}
	}

	ectx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	results, err := execStatementsAbs(ectx, abs, exists, ActorFromContext(ctx), opts.foreignKeysEnabled(), stmts)
	if err != nil {
		if !exists {
			_ = os.Remove(abs)
			_ = os.Remove(abs + "-journal")
		}
		return BatchResult{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return BatchResult{}, err
	}
	sha, _, err := fileSHA(abs)
	if err != nil {
		return BatchResult{}, err
	}
	return BatchResult{
		Path:       "/" + rel,
		SHA256:     sha,
		Size:       info.Size(),
		Statements: results,
	}, nil
}

func checkWriteTarget(abs string, create bool, expectedSHA *string, rel string) (bool, error) {
	info, err := os.Stat(abs)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if exists && info.IsDir() {
		return false, fmt.Errorf("%w: path is a directory", store.ErrBadRequest)
	}
	if !exists && !create {
		return false, store.ErrNotFound
	}
	if expectedSHA != nil {
		actual := ""
		if exists {
			actual, _, err = fileSHA(abs)
			if err != nil {
				return false, err
			}
		}
		if actual != *expectedSHA {
			return false, &store.ConflictError{Path: rel, Expected: *expectedSHA, Actual: actual}
		}
	}
	return exists, nil
}

func mkdirParent(st *store.Store, rel string) error {
	parent := ""
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		parent = rel[:i]
	}
	if parent == "" {
		return nil
	}
	return st.MkdirAll(parent)
}

func resultForFile(path, abs string, r StatementResult) (ExecResult, error) {
	info, err := os.Stat(abs)
	if err != nil {
		return ExecResult{}, err
	}
	sha, _, err := fileSHA(abs)
	if err != nil {
		return ExecResult{}, err
	}
	return ExecResult{
		Path:            path,
		SHA256:          sha,
		Size:            info.Size(),
		RowsAffected:    r.RowsAffected,
		LastInsertRowID: r.LastInsertRowID,
		Columns:         r.Columns,
		Rows:            r.Rows,
		RowCount:        r.RowCount,
		Truncated:       r.Truncated,
	}, nil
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
	res, err := queryFile(qctx, abs, sqlText, params, maxRows, ActorFromContext(ctx))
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
	return ExecBytesWithOptions(ctx, data, sqlText, params, ExecOptions{})
}

func ExecBytesWithOptions(ctx context.Context, data []byte, sqlText string, params []any, opts ExecOptions) ([]byte, ExecResult, error) {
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
	results, err := execStatementsAbs(ectx, abs, exists, ActorFromContext(ctx), opts.foreignKeysEnabled(), []Statement{{SQL: sqlText, Params: params}})
	if err != nil {
		return nil, ExecResult{}, err
	}
	out, err := os.ReadFile(abs)
	if err != nil {
		return nil, ExecResult{}, err
	}
	sum := sha256.Sum256(out)
	res := results[0]
	er := ExecResult{
		SHA256:          hex.EncodeToString(sum[:]),
		Size:            int64(len(out)),
		RowsAffected:    res.RowsAffected,
		LastInsertRowID: res.LastInsertRowID,
		Columns:         res.Columns,
		Rows:            res.Rows,
		RowCount:        res.RowCount,
		Truncated:       res.Truncated,
	}
	return out, er, nil
}

// BatchBytes applies a batch of statements to a SQLite database supplied as
// bytes inside a single transaction.
func BatchBytes(ctx context.Context, data []byte, stmts []Statement, opts ExecOptions) ([]byte, BatchResult, error) {
	if err := validateBatch(stmts); err != nil {
		return nil, BatchResult{}, err
	}
	dir, err := os.MkdirTemp("", "stache-sqlite-batch-*")
	if err != nil {
		return nil, BatchResult{}, err
	}
	defer os.RemoveAll(dir)
	abs := filepath.Join(dir, "db.sqlite")
	exists := len(data) > 0
	if exists {
		if err := os.WriteFile(abs, data, 0o600); err != nil {
			return nil, BatchResult{}, err
		}
	}
	ectx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	results, err := execStatementsAbs(ectx, abs, exists, ActorFromContext(ctx), opts.foreignKeysEnabled(), stmts)
	if err != nil {
		return nil, BatchResult{}, err
	}
	out, err := os.ReadFile(abs)
	if err != nil {
		return nil, BatchResult{}, err
	}
	sum := sha256.Sum256(out)
	return out, BatchResult{
		SHA256:     hex.EncodeToString(sum[:]),
		Size:       int64(len(out)),
		Statements: results,
	}, nil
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

func validateBatch(stmts []Statement) error {
	if len(stmts) == 0 {
		return fmt.Errorf("%w: statements is required", store.ErrBadRequest)
	}
	if len(stmts) > maxBatchStatements {
		return fmt.Errorf("%w: too many statements (max %d)", store.ErrBadRequest, maxBatchStatements)
	}
	for i, s := range stmts {
		if err := validateSQL(s.SQL); err != nil {
			return fmt.Errorf("%w (statement %d)", err, i)
		}
	}
	return nil
}

func openDSN(abs string, params url.Values) string {
	u := &url.URL{Scheme: "file", Path: abs, RawQuery: params.Encode()}
	return u.String()
}

func queryFile(ctx context.Context, abs, sqlText string, params []any, maxRows int, actor Actor) (QueryResult, error) {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Set("_busy_timeout", strconv.Itoa(queryBusyTimeoutMS))
	q.Set("_query_only", "1")
	q.Set("_defensive", "1")
	q.Set("_pragma", "trusted_schema = OFF")
	db, err := openDB(abs, q, true, actor)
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
		row, err := scanRow(rows, len(cols))
		if err != nil {
			return QueryResult{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return QueryResult{}, err
	}
	out.RowCount = len(out.Rows)
	return out, nil
}

func scanRow(rows *sql.Rows, n int) ([]any, error) {
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, err
	}
	for i, v := range vals {
		vals[i] = normalizeValue(v)
	}
	return vals, nil
}

func execStatementsAbs(ctx context.Context, abs string, exists bool, actor Actor, foreignKeys bool, stmts []Statement) ([]StatementResult, error) {
	q := url.Values{}
	if exists {
		q.Set("mode", "rw")
	} else {
		q.Set("mode", "rwc")
	}
	q.Set("_busy_timeout", strconv.Itoa(writeBusyTimeoutMS))
	q.Set("_defensive", "1")
	q.Set("_journal_mode", "DELETE")
	// trusted_schema stays enabled on write connections so triggers may call
	// the read-only stache_actor()/stache_actor_via() audit functions.
	if foreignKeys {
		q.Set("_foreign_keys", "1")
	} else {
		q.Set("_foreign_keys", "0")
	}
	db, err := openDB(abs, q, false, actor)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return nil, err
	}
	if err := setPolicy(false); err != nil {
		_ = rollback(conn, setPolicy)
		return nil, err
	}
	rollbackWithPolicy := func() {
		_ = rollback(conn, setPolicy)
	}

	results := make([]StatementResult, 0, len(stmts))
	for _, stmt := range stmts {
		res, err := execOne(ctx, conn, stmt)
		if err != nil {
			rollbackWithPolicy()
			return nil, wrapExecError(err)
		}
		results = append(results, res)
	}
	if err := setPolicy(true); err != nil {
		rollbackWithPolicy()
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_ = rollback(conn, setPolicy)
		return nil, wrapExecError(err)
	}
	if err := conn.Close(); err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return results, nil
}

func rollback(conn *sql.Conn, setPolicy func(bool) error) error {
	_ = setPolicy(true)
	_, err := conn.ExecContext(context.Background(), "ROLLBACK")
	return err
}

func execOne(ctx context.Context, conn *sql.Conn, stmt Statement) (StatementResult, error) {
	if sqlReturnsRows(stmt.SQL) {
		rows, err := conn.QueryContext(ctx, stmt.SQL, stmt.Params...)
		if err != nil {
			return StatementResult{}, err
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			return StatementResult{}, err
		}
		out := StatementResult{Columns: cols, Rows: [][]any{}}
		for rows.Next() {
			if len(out.Rows) >= maxMaxRows {
				out.Truncated = true
				break
			}
			row, err := scanRow(rows, len(cols))
			if err != nil {
				return StatementResult{}, err
			}
			out.Rows = append(out.Rows, row)
		}
		if err := rows.Err(); err != nil {
			return StatementResult{}, err
		}
		if err := rows.Close(); err != nil {
			return StatementResult{}, err
		}
		out.RowCount = len(out.Rows)
		if sqlIsDML(stmt.SQL) {
			var changed, lastID int64
			if err := conn.QueryRowContext(ctx, "SELECT changes(), last_insert_rowid()").Scan(&changed, &lastID); err == nil {
				out.RowsAffected = changed
				out.LastInsertRowID = lastID
			}
		}
		return out, nil
	}
	res, err := conn.ExecContext(ctx, stmt.SQL, stmt.Params...)
	if err != nil {
		return StatementResult{}, err
	}
	rowsAffected, _ := res.RowsAffected()
	lastID, _ := res.LastInsertId()
	return StatementResult{
		RowsAffected:    rowsAffected,
		LastInsertRowID: lastID,
	}, nil
}

// sqlReturnsRows reports whether a statement may return rows (SELECT, PRAGMA,
// EXPLAIN, VALUES, or any statement carrying a RETURNING clause). Comments and
// quoted literals are stripped before scanning so data never triggers it.
func sqlReturnsRows(sqlText string) bool {
	clean := stripSQLNoise(sqlText)
	words := strings.Fields(clean)
	if len(words) == 0 {
		return false
	}
	first := strings.ToUpper(words[0])
	switch first {
	case "SELECT", "PRAGMA", "EXPLAIN", "VALUES":
		return true
	case "WITH":
		for _, w := range words[1:] {
			if strings.EqualFold(w, "SELECT") || strings.EqualFold(w, "VALUES") {
				return true
			}
			if strings.EqualFold(w, "INSERT") || strings.EqualFold(w, "UPDATE") || strings.EqualFold(w, "DELETE") || strings.EqualFold(w, "REPLACE") {
				break
			}
		}
	}
	for _, w := range words {
		if strings.EqualFold(w, "RETURNING") {
			return true
		}
	}
	return false
}

func sqlIsDML(sqlText string) bool {
	clean := stripSQLNoise(sqlText)
	for _, w := range strings.Fields(clean) {
		switch strings.ToUpper(w) {
		case "INSERT", "UPDATE", "DELETE", "REPLACE":
			return true
		case "SELECT", "PRAGMA", "EXPLAIN":
			return false
		}
	}
	return false
}

func stripSQLNoise(sqlText string) string {
	var b strings.Builder
	b.Grow(len(sqlText))
	for i := 0; i < len(sqlText); {
		c := sqlText[i]
		switch {
		case c == '-' && i+1 < len(sqlText) && sqlText[i+1] == '-':
			i += 2
			for i < len(sqlText) && sqlText[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < len(sqlText) && sqlText[i+1] == '*':
			i += 2
			for i+1 < len(sqlText) && !(sqlText[i] == '*' && sqlText[i+1] == '/') {
				i++
			}
			if i+1 < len(sqlText) {
				i += 2
			}
			b.WriteByte(' ')
		case c == '\'' || c == '"' || c == '`':
			quote := c
			i++
			for i < len(sqlText) {
				if sqlText[i] == quote {
					i++
					if i < len(sqlText) && sqlText[i] == quote {
						i++
						continue
					}
					break
				}
				i++
			}
			b.WriteByte(' ')
		case c == '[':
			i++
			for i < len(sqlText) && sqlText[i] != ']' {
				i++
			}
			if i < len(sqlText) {
				i++
			}
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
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
	return filehash.FileSHA256(abs)
}
