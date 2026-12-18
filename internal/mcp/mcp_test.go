package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func TestMCPBearerOnlyAndTools(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()

	h := New(cfg, bm, cache, func(r *http.Request) *Actor {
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

	// Browser-based MCP clients get CORS preflight support.
	pre := httptest.NewRequest(http.MethodOptions, "http://stache.example.com/mcp", nil)
	pre.Header.Set("Origin", "https://inspector.example.com")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	pre.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
	prec := httptest.NewRecorder()
	h.ServeHTTP(prec, pre)
	if prec.Code != http.StatusNoContent ||
		prec.Header().Get("Access-Control-Allow-Origin") != "https://inspector.example.com" ||
		!strings.Contains(prec.Header().Get("Vary"), "Origin") ||
		!strings.Contains(prec.Header().Get("Access-Control-Allow-Methods"), "POST") ||
		!strings.Contains(prec.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("unexpected CORS preflight: %d headers=%v", prec.Code, prec.Header())
	}
	corsRec := call("", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if corsRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("request without Origin should not get CORS headers")
	}

	// tools/list returns run_js and no query_csv/edit_csv
	rec = call("Bearer good", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"run_js"`) || strings.Contains(rec.Body.String(), `"edit_csv"`) {
		t.Fatalf("unexpected tools/list: %d %s", rec.Code, rec.Body.String())
	}

	// write_file + edit_file + run_js
	rec = call("Bearer good", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name":      "write_file",
			"arguments": map[string]any{"bucket": "main", "path": "/data.csv", "content": "k,v\na,1\nb,2\n"},
		},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("write_file failed: %s", rec.Body.String())
	}

	rec = call("Bearer good", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{
			"name": "run_js",
			"arguments": map[string]any{
				"bucket": "main",
				"code": `
const rows = csv.parse(fs.read("/data.csv"), true);
rows[1].v = "99";
fs.write("/data.csv", csv.stringify(rows, ["k", "v"]));
return rows.length;
`,
			},
		},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("run_js failed: %s", rec.Body.String())
	}
	got, _ := bm.Get("main").Store.ReadFile("data.csv")
	if string(got) != "k,v\na,1\nb,99\n" {
		t.Fatalf("unexpected data.csv after run_js: %q", string(got))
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
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()
	h := New(cfg, bm, cache, func(r *http.Request) *Actor {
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
				"bucket": "main",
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
			"arguments": map[string]any{"bucket": "main", "path": "/crm/contacts.sqlite", "sql": "SELECT name FROM contacts"},
		},
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Ada") || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("mcp sqlite_query failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMCPGuidesAndResources(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()
	h := New(cfg, bm, cache, func(r *http.Request) *Actor {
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

	// initialize advertises resources capability, server identity, and points to stache://guides/apps + get_guide
	rec := call(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"resources":{}`) || !strings.Contains(rec.Body.String(), `stache://guides/apps`) || !strings.Contains(rec.Body.String(), `"title":"stache.example.com"`) {
		t.Fatalf("initialize missing resources/identity/guide pointer: %d %s", rec.Code, rec.Body.String())
	}

	// resources/list exposes stache://guides/apps
	rec = call(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/list"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"uri":"stache://guides/apps"`) {
		t.Fatalf("resources/list missing apps guide: %d %s", rec.Code, rec.Body.String())
	}

	// resources/read returns the embedded stache-apps skill
	rec = call(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "resources/read", "params": map[string]any{"uri": "stache://guides/apps"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "X-Stache-CSRF") || !strings.Contains(rec.Body.String(), "name: stache-apps") {
		t.Fatalf("resources/read failed: %d %s", rec.Code, rec.Body.String())
	}

	// resources/read with unknown URI returns JSON-RPC error
	rec = call(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "resources/read", "params": map[string]any{"uri": "stache://guides/nope"}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("expected error for unknown resource URI: %d %s", rec.Code, rec.Body.String())
	}

	// tools/call get_guide returns raw markdown skill
	rec = call(map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "get_guide", "arguments": map[string]any{"topic": "apps"}},
	})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"isError":true`) || !strings.Contains(rec.Body.String(), "name: stache-apps") {
		t.Fatalf("get_guide tool failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMCPBucketScopingAndCrossMove(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"super@example.com"},
	}
	_ = cfg.Validate()
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	for _, in := range []buckets.CreateInput{
		{Slug: "team", Title: "Team", Admins: &buckets.Admins{Emails: []string{"team@example.com", "mdp@example.com"}}},
		{Slug: "mdp", Title: "MDP", Admins: &buckets.Admins{Emails: []string{"mdp@example.com"}}},
	} {
		if _, err := bm.Create(in, ""); err != nil {
			t.Fatalf("create bucket %s: %v", in.Slug, err)
		}
	}
	cache := state.NewCache()
	defer cache.CloseAll()
	h := New(cfg, bm, cache, func(r *http.Request) *Actor {
		switch r.Header.Get("Authorization") {
		case "Bearer team":
			return &Actor{Email: "team@example.com", Name: "Team"}
		case "Bearer mdp":
			return &Actor{Email: "mdp@example.com", Name: "MDP"}
		}
		return nil
	})
	call := func(token, method, name string, args map[string]any) string {
		body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
		if name != "" {
			body["params"] = map[string]any{"name": name, "arguments": args}
		}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s %s status %d: %s", name, method, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	// Team admin sees team only; non-global bucket admin is allowed to use MCP.
	if out := call("team", "tools/call", "list_buckets", map[string]any{}); !strings.Contains(out, `\"team\"`) || strings.Contains(out, `\"mdp\"`) || !strings.Contains(out, `\"origin\": \"https://stache.example.com\"`) {
		t.Fatalf("team list_buckets: %s", out)
	}
	if out := call("team", "tools/call", "write_file", map[string]any{"bucket": "team", "path": "/a.txt", "content": "hello"}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("team write failed: %s", out)
	}
	if out := call("team", "tools/call", "ls", map[string]any{"bucket": "mdp"}); !strings.Contains(out, `"isError":true`) {
		t.Fatalf("team should not list mdp: %s", out)
	}
	if out := call("team", "tools/call", "mv", map[string]any{"from_bucket": "team", "from": "/a.txt", "to_bucket": "mdp", "to": "/a.txt"}); !strings.Contains(out, `"isError":true`) {
		t.Fatalf("team single-bucket admin cross move should fail: %s", out)
	}
	// MDP admin is admin of both and can move between buckets.
	if out := call("mdp", "tools/call", "mkdir", map[string]any{"bucket": "mdp", "path": "/in"}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("mkdir: %s", out)
	}
	if out := call("mdp", "tools/call", "mv", map[string]any{"from_bucket": "team", "from": "/a.txt", "to_bucket": "mdp", "to": "/in/a.txt"}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("mdp cross move failed: %s", out)
	}
	if out := call("mdp", "tools/call", "read_file", map[string]any{"bucket": "mdp", "path": "/in/a.txt"}); !strings.Contains(out, "hello") {
		t.Fatalf("read moved file: %s", out)
	}
}

func TestMCPReadOnlyScopeBlocksMutations(t *testing.T) {
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	cache := state.NewCache()
	defer cache.CloseAll()
	h := New(cfg, bm, cache, func(r *http.Request) *Actor {
		switch r.Header.Get("Authorization") {
		case "Bearer full":
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		case "Bearer ro":
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true, Scope: "read"}
		}
		return nil
	})
	call := func(token, name string, args map[string]any) string {
		body := map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if out := call("full", "write_file", map[string]any{"bucket": "main", "path": "/a.txt", "content": "hello"}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("full write failed: %s", out)
	}
	if out := call("ro", "write_file", map[string]any{"bucket": "main", "path": "/b.txt", "content": "nope"}); !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "read-only") {
		t.Fatalf("read-only write should be denied: %s", out)
	}
	if out := call("ro", "read_file", map[string]any{"bucket": "main", "path": "/a.txt"}); strings.Contains(out, `"isError":true`) || !strings.Contains(out, "hello") {
		t.Fatalf("read-only read failed: %s", out)
	}
	if out := call("ro", "run_js", map[string]any{"bucket": "main", "code": `fs.write("/c.txt", "nope");`}); !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "read-only") {
		t.Fatalf("read-only run_js should be denied: %s", out)
	}
}
