package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
)

func TestMCPBearerOnlyAndTools(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	st, err := store.New(cfg.DataDir)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()

	h := New(cfg, st, cache, func(r *http.Request) *Actor {
		if r.Header.Get("Authorization") == "Bearer good" {
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		}
		return nil
	})

	call := func(authz string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Unauthenticated -> 401 with WWW-Authenticate
	rec := call("", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Fatalf("expected 401 with resource_metadata, got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	// tools/list returns run_lua and no query_csv/edit_csv
	rec = call("Bearer good", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"run_lua"`) || strings.Contains(rec.Body.String(), `"edit_csv"`) {
		t.Fatalf("unexpected tools/list: %d %s", rec.Code, rec.Body.String())
	}

	// write_file + edit_file + run_lua
	rec = call("Bearer good", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name":      "write_file",
			"arguments": map[string]any{"path": "/data.csv", "content": "k,v\na,1\nb,2\n"},
		},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("write_file failed: %s", rec.Body.String())
	}

	rec = call("Bearer good", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{
			"name": "run_lua",
			"arguments": map[string]any{
				"code": `
local rows = assert(csv.parse(assert(fs.read("/data.csv")), true))
rows[2].v = "99"
assert(fs.write("/data.csv", assert(csv.stringify(rows, {"k","v"}))))
return #rows
`,
			},
		},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("run_lua failed: %s", rec.Body.String())
	}
	got, _ := st.ReadFile("data.csv")
	if string(got) != "k,v\na,1\nb,99\n" {
		t.Fatalf("unexpected data.csv after run_lua: %q", string(got))
	}
}

func TestMCPSQLiteTools(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	st, err := store.New(cfg.DataDir)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()
	h := New(cfg, st, cache, func(r *http.Request) *Actor {
		if r.Header.Get("Authorization") == "Bearer good" {
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		}
		return nil
	})
	call := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer good")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := call(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "sqlite_exec",
			"arguments": map[string]any{
				"path":   "/crm/contacts.sqlite",
				"create": true,
				"sql":    "CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO contacts (name) VALUES (?)",
				"params": []any{"Ada"},
			},
		},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("mcp sqlite_exec failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = call(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name":      "sqlite_query",
			"arguments": map[string]any{"path": "/crm/contacts.sqlite", "sql": "SELECT name FROM contacts"},
		},
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Ada") || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("mcp sqlite_query failed: %d %s", rec.Code, rec.Body.String())
	}
}
