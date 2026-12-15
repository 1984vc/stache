package lua

import (
	"context"
	"strings"
	"testing"
	"time"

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
