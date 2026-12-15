package lua

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
)

func TestLuaCSVTransformAndCommit(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := st.WriteFile("sales.csv", []byte("item,price\napple,10\nbanana,20\n"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	script := `
local raw = assert(fs.read("/sales.csv"))
local rows = assert(csv.parse(raw, true))
local total = 0
for _, r in ipairs(rows) do
  local p = tonumber(r.price) * 2
  r.price = tostring(p)
  total = total + p
end
assert(fs.write("/sales.csv", assert(csv.stringify(rows, {"item", "price"}))))
assert(fs.write("/summary.json", assert(json.encode({ total = total }, true))))
print("updated total=" .. total)
return { total = total }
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
	gotCSV, _ := st.ReadFile("sales.csv")
	if string(gotCSV) != "item,price\napple,20\nbanana,40\n" {
		t.Fatalf("unexpected csv: %q", string(gotCSV))
	}
	gotJSON, _ := st.ReadFile("summary.json")
	if !strings.Contains(string(gotJSON), `"total": 60`) {
		t.Fatalf("unexpected json: %q", string(gotJSON))
	}
}

func TestLuaSandboxAndRollbackOnError(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if _, err := st.WriteFile("a.txt", []byte("original"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Script writes then errors -> must roll back cleanly.
	_, err = Run(context.Background(), st, `
fs.write("/a.txt", "mutated")
error("boom")
`, Options{})
	if err == nil {
		t.Fatalf("expected script error")
	}
	got, _ := st.ReadFile("a.txt")
	if string(got) != "original" {
		t.Fatalf("expected rollback on error, got %q", string(got))
	}

	// Sandbox blocks os/io/require.
	res, err := Run(context.Background(), st, `return { os = os, io = io, req = require }`, Options{DryRun: true})
	if err != nil {
		t.Fatalf("sandbox check failed: %v", err)
	}
	if m, ok := res.Result.(map[string]any); ok && len(m) != 0 {
		t.Fatalf("expected os/io/require to be nil, got %+v", m)
	}

	// Infinite loop hits timeout.
	_, err = Run(context.Background(), st, `while true do end`, Options{Timeout: 50 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestLuaSQLiteModule(t *testing.T) {
	ctx := context.Background()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	script := `
assert(sqlite.exec("/crm/contacts.sqlite", "CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT)"))
assert(sqlite.exec("/crm/contacts.sqlite", "INSERT INTO contacts (name, email) VALUES (?, ?)", {"Ada", "ada@example.com"}))
assert(sqlite.exec("/crm/contacts.sqlite", "INSERT INTO contacts (name, email) VALUES (?, ?)", {"Grace", "grace@example.com"}))
local tables = assert(sqlite.tables("/crm/contacts.sqlite"))
assert(#tables == 1 and tables[1] == "contacts")
local res = assert(sqlite.query("/crm/contacts.sqlite", "SELECT name FROM contacts ORDER BY id"))
assert(res.rowCount == 2)
assert(res.columns[1] == "name")
assert(res.rows[1][1] == "Ada")
assert(fs.write("/crm/names.txt", res.rows[1][1] .. "," .. res.rows[2][1]))
return res.rowCount
`
	res, err := Run(ctx, st, script, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Committed {
		t.Fatalf("expected commit: %+v", res)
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
assert(sqlite.exec("/crm/contacts.sqlite", "DELETE FROM contacts WHERE name = 'Ada'"))
assert(fs.write("/crm/names.txt", "changed"))
error("boom")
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
