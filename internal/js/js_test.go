package js

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
)

func TestJSCSVTransformAndCommit(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := st.WriteFile("sales.csv", []byte("item,price\napple,10\nbanana,20\n"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	script := `
const raw = fs.read("/sales.csv");
const rows = csv.parse(raw, true);
let total = 0;
for (const r of rows) {
  const p = Number(r.price) * 2;
  r.price = String(p);
  total += p;
}
fs.write("/sales.csv", csv.stringify(rows, ["item", "price"]));
fs.write("/summary.json", JSON.stringify({ total }, null, 2));
print("updated total=" + total);
return { total };
`
	res, err := Run(context.Background(), st, script, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Committed || len(res.Written) != 2 {
		t.Fatalf("unexpected commit result: %+v", res)
	}
	if !strings.Contains(res.Output, "updated total=60") {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	m, ok := res.Result.(map[string]any)
	if !ok || m["total"] != float64(60) {
		t.Fatalf("unexpected result: %#v", res.Result)
	}
	gotCSV, _ := st.ReadFile("sales.csv")
	if string(gotCSV) != "item,price\napple,20\nbanana,40\n" {
		t.Fatalf("unexpected csv: %q", string(gotCSV))
	}
	gotJSON, _ := st.ReadFile("summary.json")
	if !strings.Contains(string(gotJSON), `"total": 60`) {
		t.Fatalf("unexpected json: %q", string(gotJSON))
	}
}

func TestJSSandboxAndRollbackOnError(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := st.WriteFile("a.txt", []byte("original"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Script writes then errors -> must roll back cleanly.
	_, err = Run(context.Background(), st, `
fs.write("/a.txt", "mutated");
throw new Error("boom");
`, Options{})
	if err == nil {
		t.Fatalf("expected script error")
	}
	got, _ := st.ReadFile("a.txt")
	if string(got) != "original" {
		t.Fatalf("expected rollback on error, got %q", string(got))
	}

	// Sandbox exposes no Node/process/network globals.
	res, err := Run(context.Background(), st, `
return {
  require: typeof require,
  process: typeof process,
  fetch: typeof fetch,
  module: typeof module,
  globalThisRequire: typeof globalThis.require
};`, Options{DryRun: true})
	if err != nil {
		t.Fatalf("sandbox check failed: %v", err)
	}
	m, ok := res.Result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected sandbox result: %#v", res.Result)
	}
	for _, key := range []string{"require", "process", "fetch", "module", "globalThisRequire"} {
		if m[key] != "undefined" {
			t.Fatalf("expected %s to be undefined, got %#v", key, m[key])
		}
	}

	// Missing host API calls throw catchable JS errors.
	res, err = Run(context.Background(), st, `
try {
  fs.read("/missing.txt");
  return "no-error";
} catch (e) {
  return e instanceof Error;
}`, Options{DryRun: true})
	if err != nil {
		t.Fatalf("catch check failed: %v", err)
	}
	if res.Result != true {
		t.Fatalf("expected catchable error, got %#v", res.Result)
	}

	// Infinite loop hits timeout.
	_, err = Run(context.Background(), st, `while (true) {}`, Options{Timeout: 50 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestJSDryRunDoesNotCommit(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := st.WriteFile("a.txt", []byte("original"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	res, err := Run(context.Background(), st, `
fs.write("/a.txt", "dry");
fs.write("/new.txt", "created");
console.log("dry run");
return 7;`, Options{DryRun: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.DryRun || res.Committed || len(res.Written) != 0 {
		t.Fatalf("unexpected dry run result: %+v", res)
	}
	if res.Result != float64(7) {
		t.Fatalf("unexpected result: %#v", res.Result)
	}
	if !strings.Contains(res.Output, "dry run") {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	got, _ := st.ReadFile("a.txt")
	if string(got) != "original" {
		t.Fatalf("dry run changed a.txt: %q", string(got))
	}
	if _, err := st.ReadFile("new.txt"); err == nil {
		t.Fatalf("dry run created new.txt")
	}
}

func TestJSSQLiteModule(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	script := `
sqlite.exec("/crm/contacts.sqlite", "CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT)");
sqlite.exec("/crm/contacts.sqlite", "INSERT INTO contacts (name, email) VALUES (?, ?)", ["Ada", "ada@example.com"]);
sqlite.exec("/crm/contacts.sqlite", "INSERT INTO contacts (name, email) VALUES (?, ?)", ["Grace", "grace@example.com"]);
const tables = sqlite.tables("/crm/contacts.sqlite");
if (tables.length !== 1 || tables[0] !== "contacts") throw new Error("bad tables");
const res = sqlite.query("/crm/contacts.sqlite", "SELECT name FROM contacts ORDER BY id");
if (res.rowCount !== 2) throw new Error("bad rowCount");
if (res.columns[0] !== "name") throw new Error("bad columns");
if (res.rows[0][0] !== "Ada") throw new Error("bad rows");
fs.write("/crm/names.txt", res.rows[0][0] + "," + res.rows[1][0]);
return res.rowCount;
`
	res, err := Run(ctx, st, script, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Committed || res.Result != float64(2) {
		t.Fatalf("unexpected result: %+v", res)
	}
	q, err := sqlitefs.Query(ctx, st, "crm/contacts.sqlite", "SELECT name, email FROM contacts ORDER BY id", nil, 10)
	if err != nil || q.RowCount != 2 {
		t.Fatalf("query committed sqlite: %+v %v", q, err)
	}
	names, _ := st.ReadFile("crm/names.txt")
	if string(names) != "Ada,Grace" {
		t.Fatalf("names.txt = %q", string(names))
	}

	// SQLite changes roll back together with fs changes if the script errors.
	_, err = Run(ctx, st, `
sqlite.exec("/crm/contacts.sqlite", "DELETE FROM contacts WHERE name = 'Ada'");
fs.write("/crm/names.txt", "changed");
throw new Error("boom");
`, Options{})
	if err == nil {
		t.Fatalf("expected script error")
	}
	q, err = sqlitefs.Query(ctx, st, "crm/contacts.sqlite", "SELECT count(*) AS n FROM contacts", nil, 10)
	if err != nil {
		t.Fatalf("query after rollback: %v", err)
	}
	if fmt.Sprint(q.Rows[0][0]) != "2" {
		t.Fatalf("expected sqlite rollback to keep 2 rows, got %+v", q.Rows)
	}
	names, _ = st.ReadFile("crm/names.txt")
	if string(names) != "Ada,Grace" {
		t.Fatalf("expected fs rollback, got %q", string(names))
	}
}

func TestJSSQLiteBatchReturningAndActor(t *testing.T) {
	ctx := sqlitefs.WithActor(context.Background(), sqlitefs.Actor{Email: "ada@1984.vc", Via: "bearer"})
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	script := `
sqlite.batch("/crm/vc.sqlite", [
  { sql: "CREATE TABLE orgs (id INTEGER PRIMARY KEY, name TEXT)" },
  { sql: "CREATE TABLE notes (id INTEGER PRIMARY KEY, org_id INTEGER REFERENCES orgs(id), actor TEXT)" },
  { sql: "CREATE TRIGGER notes_ai AFTER INSERT ON notes BEGIN UPDATE notes SET actor=stache_actor() WHERE id=NEW.id; END;" },
  { sql: "INSERT INTO orgs(name) VALUES (?) RETURNING id, name", params: ["Acme"] },
  { sql: "INSERT INTO notes(org_id) VALUES (?)", params: [1] }
]);
const ret = sqlite.exec("/crm/vc.sqlite", "INSERT INTO notes(org_id) VALUES (1) RETURNING id, org_id, 'x' AS tag");
if (ret.rowCount !== 1 || ret.rows[0][2] !== "x") throw new Error("bad RETURNING: " + JSON.stringify(ret));
const actorRow = sqlite.query("/crm/vc.sqlite", "SELECT actor FROM notes WHERE id = 1");
if (actorRow.rows[0][0] !== "ada@1984.vc") throw new Error("bad actor: " + JSON.stringify(actorRow));
const res = sqlite.batch("/crm/vc.sqlite", [
  { sql: "UPDATE notes SET actor = actor || '!' WHERE id = 1 RETURNING id, actor" },
  { sql: "INSERT INTO orgs(name) VALUES (?)", params: ["Beta"] }
]);
if (res.statements.length !== 2) throw new Error("bad batch");
if (res.statements[0].rows[0][1] !== "ada@1984.vc!") throw new Error("bad batch RETURNING: " + JSON.stringify(res));
return res.statements[1].lastInsertRowid;
`
	res, err := Run(ctx, st, script, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Committed || res.Result != float64(2) {
		t.Fatalf("unexpected result: %+v", res)
	}
	// FK violation rolls back the entire JS batch and staged file changes.
	_, err = Run(ctx, st, `
sqlite.batch("/crm/vc.sqlite", [
  { sql: "INSERT INTO orgs(name) VALUES ('Gamma')" },
  { sql: "INSERT INTO notes(org_id) VALUES (999)" }
]);
`, Options{})
	if err == nil {
		t.Fatalf("expected FK error from JS batch")
	}
	q, err := sqlitefs.Query(ctx, st, "crm/vc.sqlite", "SELECT count(*) FROM orgs", nil, 10)
	if err != nil || fmt.Sprint(q.Rows[0][0]) != "2" {
		t.Fatalf("expected rolled back orgs count 2, got %+v err=%v", q, err)
	}
}
