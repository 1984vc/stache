package sqlitefs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/store"
)

func TestSQLiteFileQueryExecCAS(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	// create with multi-statement schema
	res, err := Exec(ctx, st, "crm/contacts.db",
		`CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT NOT NULL, email TEXT, score REAL);
		 CREATE INDEX idx_contacts_name ON contacts(name);`, nil, true, nil)
	if err != nil {
		t.Fatalf("Exec create: %v", err)
	}
	if res.SHA256 == "" || res.Size == 0 || res.Path != "/crm/contacts.db" {
		t.Fatalf("unexpected create result: %+v", res)
	}
	sha := res.SHA256
	// insert with params
	res2, err := Exec(ctx, st, "crm/contacts.db",
		`INSERT INTO contacts (name, email, score) VALUES (?, ?, ?)`,
		[]any{"Ada", "ada@example.com", 9.5}, false, &sha)
	if err != nil {
		t.Fatalf("Exec insert: %v", err)
	}
	if res2.RowsAffected != 1 || res2.LastInsertRowID != 1 || res2.SHA256 == sha {
		t.Fatalf("unexpected insert result: %+v", res2)
	}
	// stale CAS must conflict
	if _, err := Exec(ctx, st, "crm/contacts.db", `DELETE FROM contacts`, nil, false, &sha); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	// query returns rows and JSON
	q, err := Query(ctx, st, "crm/contacts.db", `SELECT id, name, email, score FROM contacts ORDER BY id`, nil, 10)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if q.RowCount != 1 || len(q.Columns) != 4 {
		t.Fatalf("unexpected query: %+v", q)
	}
	raw, _ := json.Marshal(q)
	if !strings.Contains(string(raw), "ada@example.com") {
		t.Fatalf("query JSON missing value: %s", raw)
	}
	// read-only query must reject writes even through query endpoint
	if _, err := Query(ctx, st, "crm/contacts.db", `DELETE FROM contacts`, nil, 10); err == nil {
		t.Fatalf("expected read-only query to reject write")
	}
	// missing without create
	if _, err := Exec(ctx, st, "crm/nope.db", `CREATE TABLE x(a)`, nil, false, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	// create_only via expected ""
	empty := ""
	if _, err := Exec(ctx, st, "crm/contacts.db", `CREATE TABLE x(a)`, nil, true, &empty); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected conflict for existing file with expected empty, got %v", err)
	}
}

func TestSQLiteBytesForScript(t *testing.T) {
	ctx := context.Background()
	data, res, err := ExecBytes(ctx, nil, `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO t(name) VALUES ('one'); INSERT INTO t(name) VALUES ('two');`, nil)
	if err != nil {
		t.Fatalf("ExecBytes create: %v", err)
	}
	if res.RowsAffected < 1 || len(data) == 0 {
		t.Fatalf("unexpected exec bytes result: %+v len=%d", res, len(data))
	}
	q, err := QueryBytes(ctx, data, `SELECT count(*) AS n FROM t`, nil, 10)
	if err != nil {
		t.Fatalf("QueryBytes: %v", err)
	}
	if q.RowCount != 1 {
		t.Fatalf("row count = %d", q.RowCount)
	}
	// bad SQL leaves input unchanged
	if _, _, err := ExecBytes(ctx, data, `INSERT INTO missing VALUES (1)`, nil); err == nil {
		t.Fatalf("expected error for invalid SQL")
	}
}

func TestSQLiteExecBeginCommitErrorHint(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := Exec(ctx, st, "app.sqlite", `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`, nil, true, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err = Exec(ctx, st, "app.sqlite", `BEGIN; INSERT INTO t(v) VALUES ('x'); COMMIT;`, nil, false, nil)
	if err == nil {
		t.Fatalf("expected error when SQL includes BEGIN/COMMIT")
	}
	if !strings.Contains(err.Error(), "already runs your SQL inside an automatic transaction") {
		t.Fatalf("expected helpful transaction hint, got: %v", err)
	}
}

func TestSQLiteSandboxDeniesAttachPragmaAndEscapes(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.New(dir)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := Exec(ctx, st, "app.sqlite", `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t(v) VALUES ('ok')`, nil, true, nil); err != nil {
		t.Fatalf("create: %v", err)
	}
	outside := dir + "/outside.db"
	// Ensure DSN host-level ATTACH is denied in both query and exec, including
	// transaction-breakout attempts and VACUUM INTO.
	badQueries := []string{
		`ATTACH DATABASE '` + outside + `' AS ext`,
		`SELECT * FROM pragma_table_info('t')`, // allowed; checked separately
	}
	for _, q := range badQueries[:1] {
		if _, err := Query(ctx, st, "app.sqlite", q, nil, 10); err == nil {
			t.Fatalf("Query allowed %q", q)
		}
		if _, err := Exec(ctx, st, "app.sqlite", q, nil, false, nil); err == nil {
			t.Fatalf("Exec allowed %q", q)
		}
	}
	badExecs := []string{
		`COMMIT; ATTACH DATABASE '` + outside + `' AS ext; BEGIN;`,
		`VACUUM INTO '` + outside + `'`,
		`PRAGMA writable_schema = ON`,
		`PRAGMA load_extension = '/tmp/x'`,
		`SELECT load_extension('/tmp/x')`,
	}
	for _, q := range badExecs {
		if _, err := Exec(ctx, st, "app.sqlite", q, nil, false, nil); err == nil {
			t.Fatalf("Exec allowed %q", q)
		}
	}
	// Safe introspection pragmas still work.
	if _, err := Query(ctx, st, "app.sqlite", `PRAGMA table_info(t)`, nil, 10); err != nil {
		t.Fatalf("PRAGMA table_info denied: %v", err)
	}
	if _, err := Query(ctx, st, "app.sqlite", `SELECT * FROM pragma_table_info('t')`, nil, 10); err != nil {
		t.Fatalf("pragma_table_info denied: %v", err)
	}
	// Normal data still intact.
	q, err := Query(ctx, st, "app.sqlite", `SELECT v FROM t`, nil, 10)
	if err != nil || len(q.Rows) != 1 || q.Rows[0][0] != "ok" {
		t.Fatalf("unexpected data after denied statements: %+v %v", q, err)
	}
}

func TestSchemaLiveDirectAndDigestCache(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	created, err := Exec(ctx, st, "crm/app.sqlite", `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t(v) VALUES ('one');`, nil, true, nil)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	q, err := Query(ctx, st, "crm/app.sqlite", `SELECT count(*) FROM t`, nil, 10)
	if err != nil || q.SHA256 != created.SHA256 {
		t.Fatalf("query digest = %q want %q err=%v", q.SHA256, created.SHA256, err)
	}
	// A second query should hit the stat-keyed digest cache and still match.
	q2, err := Query(ctx, st, "crm/app.sqlite", `SELECT count(*) FROM t`, nil, 10)
	if err != nil || q2.SHA256 != created.SHA256 {
		t.Fatalf("second query digest = %q err=%v", q2.SHA256, err)
	}
	// Live schema opens the file directly (no snapshot bytes) and reports the same digest.
	schema, err := Schema(ctx, st, "crm/app.sqlite")
	if err != nil {
		t.Fatalf("Schema: %v", err)
	}
	if schema.SHA256 != created.SHA256 || len(schema.Tables) != 1 || schema.Tables[0].RowCount != 1 {
		t.Fatalf("unexpected schema: %+v", schema)
	}
	// Write invalidates the cached digest; both Query and Schema see the new state.
	updated, err := Exec(ctx, st, "crm/app.sqlite", `INSERT INTO t(v) VALUES ('two')`, nil, false, nil)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	q3, err := Query(ctx, st, "crm/app.sqlite", `SELECT count(*) FROM t`, nil, 10)
	if err != nil || q3.SHA256 != updated.SHA256 || q3.SHA256 == created.SHA256 {
		t.Fatalf("post-write query digest = %q want %q err=%v", q3.SHA256, updated.SHA256, err)
	}
	schema2, err := Schema(ctx, st, "crm/app.sqlite")
	if err != nil || schema2.SHA256 != updated.SHA256 || schema2.Tables[0].RowCount != 2 {
		t.Fatalf("post-write schema: %+v err=%v", schema2, err)
	}
}

func TestBusyTimeoutsCoverOperationDeadlines(t *testing.T) {
	if writeBusyTimeoutMS <= int(queryTimeout/time.Millisecond) {
		t.Fatalf("write busy timeout %dms must exceed query timeout %v", writeBusyTimeoutMS, queryTimeout)
	}
	if writeBusyTimeoutMS >= int(execTimeout/time.Millisecond) {
		t.Fatalf("write busy timeout %dms must stay below exec timeout %v", writeBusyTimeoutMS, execTimeout)
	}
	if queryBusyTimeoutMS >= int(queryTimeout/time.Millisecond) {
		t.Fatalf("query busy timeout %dms must stay below query timeout %v", queryBusyTimeoutMS, queryTimeout)
	}
}
