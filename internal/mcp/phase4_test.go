package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func newMCPTestHandler(t *testing.T, history bool, actorFn func(*http.Request) *Actor) (*Handler, *buckets.Manager) {
	t.Helper()
	cfg := config.Config{
		Listen:       "127.0.0.1:8080",
		DataDir:      t.TempDir(),
		PublicOrigin: "https://stache.example.com",
		AdminEmails:  []string{"admin@1984.vc"},
	}
	_ = cfg.Validate()
	bm, err := buckets.New(cfg.DataDir, history)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	cache := state.NewCache()
	t.Cleanup(cache.CloseAll)
	return New(cfg, bm, cache, actorFn), bm
}

func mcpCall(t *testing.T, h *Handler, authz, name string, args map[string]any) string {
	t.Helper()
	body := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	}
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+authz)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("%s status %d: %s", name, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestMCPPhase4ToolsAndScopedActor(t *testing.T) {
	h, bm := newMCPTestHandler(t, false, func(r *http.Request) *Actor {
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		case "Bearer scoped":
			return &Actor{Email: "admin@1984.vc", Name: "Admin", TokenBucket: "main", TokenPath: "/crm"}
		}
		return nil
	})
	// Schema introspection + batch + RETURNING.
	if out := mcpCall(t, h, "good", "sqlite_batch", map[string]any{
		"bucket": "main", "path": "/crm/vc.sqlite", "create": true,
		"statements": []map[string]any{
			{"sql": "CREATE TABLE orgs (id INTEGER PRIMARY KEY, name TEXT)"},
			{"sql": "CREATE TABLE contacts (id INTEGER PRIMARY KEY, org_id INTEGER REFERENCES orgs(id), email TEXT)"},
			{"sql": "INSERT INTO orgs(name) VALUES (?) RETURNING id, name", "params": []any{"Acme"}},
			{"sql": "INSERT INTO contacts(org_id, email) VALUES (?, ?)", "params": []any{1, "ada@acme.test"}},
		},
	}); strings.Contains(out, `"isError":true`) || !strings.Contains(out, "Acme") || !strings.Contains(out, "rowsAffected") {
		t.Fatalf("sqlite_batch failed: %s", out)
	}
	out := mcpCall(t, h, "good", "sqlite_schema", map[string]any{"bucket": "main", "path": "/crm/vc.sqlite"})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "orgs") || !strings.Contains(out, "rowCount") || !strings.Contains(out, "foreignKeys") {
		t.Fatalf("sqlite_schema failed: %s", out)
	}
	// Folder-level AGENTS.md discovery.
	if rec := mcpCall(t, h, "good", "write_file", map[string]any{"bucket": "main", "path": "/AGENTS.md", "content": "root rules"}); strings.Contains(rec, `"isError":true`) {
		t.Fatalf("write root AGENTS: %s", rec)
	}
	mcpCall(t, h, "good", "write_file", map[string]any{"bucket": "main", "path": "/crm/AGENTS.md", "content": "crm rules"})
	mcpCall(t, h, "good", "write_file", map[string]any{"bucket": "main", "path": "/crm/companies/AGENTS.md", "content": "company rules"})
	out = mcpCall(t, h, "good", "get_context", map[string]any{"bucket": "main", "path": "/crm/companies"})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "root rules") || !strings.Contains(out, "crm rules") || !strings.Contains(out, "company rules") {
		t.Fatalf("get_context failed: %s", out)
	}
	// ls hint lists ancestor AGENTS.md files.
	out = mcpCall(t, h, "good", "ls", map[string]any{"bucket": "main", "path": "/crm"})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "contextFiles") || !strings.Contains(out, "/crm/AGENTS.md") {
		t.Fatalf("ls contextFiles hint failed: %s", out)
	}
	// Scoped token: inside prefix works; outside, cross-bucket, scripts, management fail.
	if out := mcpCall(t, h, "scoped", "read_file", map[string]any{"bucket": "main", "path": "/crm/AGENTS.md"}); strings.Contains(out, `"isError":true`) || !strings.Contains(out, "crm rules") {
		t.Fatalf("scoped read inside prefix failed: %s", out)
	}
	if out := mcpCall(t, h, "scoped", "read_file", map[string]any{"bucket": "main", "path": "/AGENTS.md"}); !strings.Contains(out, `"isError":true`) {
		t.Fatalf("scoped read outside prefix should fail: %s", out)
	}
	if out := mcpCall(t, h, "scoped", "write_file", map[string]any{"bucket": "main", "path": "/crm/x.md", "content": "ok"}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("scoped write inside prefix failed: %s", out)
	}
	if out := mcpCall(t, h, "scoped", "run_js", map[string]any{"bucket": "main", "code": "return 1;"}); !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "path-scoped") {
		t.Fatalf("scoped run_js should fail: %s", out)
	}
	if out := mcpCall(t, h, "scoped", "get_context", map[string]any{"bucket": "main", "path": "/crm/companies"}); strings.Contains(out, `"isError":true`) || strings.Contains(out, "root rules") || !strings.Contains(out, "crm rules") || !strings.Contains(out, "company rules") {
		t.Fatalf("scoped get_context should skip root AGENTS outside prefix: %s", out)
	}
	if out := mcpCall(t, h, "scoped", "sqlite_exec", map[string]any{"bucket": "main", "path": "/outside.sqlite", "create": true, "sql": "CREATE TABLE t(a)"}); !strings.Contains(out, `"isError":true`) {
		t.Fatalf("scoped sqlite outside prefix should fail: %s", out)
	}
	// Actor attribution via MCP trigger.
	if out := mcpCall(t, h, "good", "sqlite_exec", map[string]any{
		"bucket": "main", "path": "/crm/audit.sqlite", "create": true,
		"sql": "CREATE TABLE log (id INTEGER PRIMARY KEY, actor TEXT, via TEXT); CREATE TRIGGER log_ai AFTER INSERT ON log BEGIN UPDATE log SET actor=stache_actor(), via=stache_actor_via() WHERE id=NEW.id; END; INSERT INTO log DEFAULT VALUES;",
	}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("audit setup failed: %s", out)
	}
	if out := mcpCall(t, h, "good", "sqlite_query", map[string]any{"bucket": "main", "path": "/crm/audit.sqlite", "sql": "SELECT actor, via FROM log"}); !strings.Contains(out, "admin@1984.vc") {
		t.Fatalf("actor attribution failed: %s", out)
	}
	_ = bm
}

func TestMCPSQLiteDiffHistorical(t *testing.T) {
	h, bm := newMCPTestHandler(t, true, func(r *http.Request) *Actor {
		if r.Header.Get("Authorization") == "Bearer good" {
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		}
		return nil
	})
	b := bm.Get("main")
	if b.History == nil || !b.History.Enabled() {
		t.Skip("git history unavailable")
	}
	mcpCall(t, h, "good", "sqlite_exec", map[string]any{
		"bucket": "main", "path": "/crm/vc.sqlite", "create": true,
		"sql": "CREATE TABLE companies (id INTEGER PRIMARY KEY, name TEXT, stage TEXT); INSERT INTO companies (name, stage) VALUES ('Acme','lead');",
	})
	v1, _, err := b.History.Commit(context.Background(), "v1")
	if err != nil {
		t.Fatalf("commit v1: %v", err)
	}
	mcpCall(t, h, "good", "sqlite_exec", map[string]any{
		"bucket": "main", "path": "/crm/vc.sqlite",
		"sql": "UPDATE companies SET stage='partner' WHERE id=1; INSERT INTO companies (name, stage) VALUES ('Beta','lead');",
	})
	v2, _, err := b.History.Commit(context.Background(), "v2")
	if err != nil {
		t.Fatalf("commit v2: %v", err)
	}
	out := mcpCall(t, h, "good", "sqlite_diff", map[string]any{"bucket": "main", "path": "/crm/vc.sqlite", "to_sha": v2})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "insertedCount") || !strings.Contains(out, "updatedCount") || !strings.Contains(out, v1) {
		t.Fatalf("sqlite_diff failed: %s", out)
	}
	// Historical query at v1.
	out = mcpCall(t, h, "good", "sqlite_query", map[string]any{"bucket": "main", "path": "/crm/vc.sqlite", "sha": v1, "sql": "SELECT stage FROM companies WHERE id=1"})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "lead") {
		t.Fatalf("historical mcp query failed: %s", out)
	}
	// Historical schema at v1.
	out = mcpCall(t, h, "good", "sqlite_schema", map[string]any{"bucket": "main", "path": "/crm/vc.sqlite", "sha": v1})
	if strings.Contains(out, `"isError":true`) || !strings.Contains(out, "rowCount") {
		t.Fatalf("historical mcp schema failed: %s", out)
	}
}

func TestMCPReadFileFastPathAndPagination(t *testing.T) {
	h, _ := newMCPTestHandler(t, false, func(r *http.Request) *Actor {
		if r.Header.Get("Authorization") == "Bearer good" {
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		}
		return nil
	})
	content := "line1\nline2\nline3"
	if out := mcpCall(t, h, "good", "write_file", map[string]any{"bucket": "main", "path": "/lines.txt", "content": content}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("write: %s", out)
	}
	sum := sha256.Sum256([]byte(content))
	sha := hex.EncodeToString(sum[:])
	full := mcpCall(t, h, "good", "read_file", map[string]any{"bucket": "main", "path": "/lines.txt"})
	for _, want := range []string{sha, "line1", "line2", "line3", `\"totalLines\": 3`, `\"size\": 17`} {
		if !strings.Contains(full, want) {
			t.Fatalf("full read missing %q: %s", want, full)
		}
	}
	paged := mcpCall(t, h, "good", "read_file", map[string]any{"bucket": "main", "path": "/lines.txt", "offset": 2, "limit": 1})
	for _, want := range []string{"line2", `\"offset\": 2`, `\"totalLines\": 3`} {
		if !strings.Contains(paged, want) {
			t.Fatalf("paged read missing %q: %s", want, paged)
		}
	}
	if strings.Contains(paged, "line1") || strings.Contains(paged, "line3") {
		t.Fatalf("paged read returned unrequested lines: %s", paged)
	}
	if !strings.Contains(paged, "2: line2") {
		t.Fatalf("expected numbered line in paged read: %s", paged)
	}
}

func TestMCPEditMultiHunkDefaultBucketAndOutline(t *testing.T) {
	h, _ := newMCPTestHandler(t, false, func(r *http.Request) *Actor {
		if r.Header.Get("Authorization") == "Bearer good" {
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		}
		return nil
	})
	md := "# Spec\n\n## Goals\n- fast\n\n## Open\n- tbd\n"
	// Single-bucket actor can omit bucket on file calls.
	if out := mcpCall(t, h, "good", "write_file", map[string]any{"path": "/spec.md", "content": md}); strings.Contains(out, `"isError":true`) {
		t.Fatalf("write without bucket: %s", out)
	}
	readOut := mcpCall(t, h, "good", "read_file", map[string]any{"path": "/spec.md", "outline": true})
	if strings.Contains(readOut, `"isError":true`) || !strings.Contains(readOut, `\"headings\"`) || !strings.Contains(readOut, "3: ## Goals") {
		t.Fatalf("read outline: %s", readOut)
	}

	// Multi-hunk edit + after_heading insert returns unified diff.
	editOut := mcpCall(t, h, "good", "edit_file", map[string]any{
		"path": "/spec.md",
		"edits": []map[string]any{
			{"old_text": "- fast", "new_text": "- very fast"},
			{"insert": "after_heading", "heading": "Goals", "new_text": "- safe"},
		},
	})
	if strings.Contains(editOut, `"isError":true`) || !strings.Contains(editOut, `+- very fast`) || !strings.Contains(editOut, `+- safe`) {
		t.Fatalf("multi-hunk edit: %s", editOut)
	}

	// grep_files with context and glob_files with sort=mtime.
	grepOut := mcpCall(t, h, "good", "grep_files", map[string]any{"pattern": "very fast", "context": 1})
	if strings.Contains(grepOut, `"isError":true`) || !strings.Contains(grepOut, `## Goals`) {
		t.Fatalf("grep with context: %s", grepOut)
	}
	globOut := mcpCall(t, h, "good", "glob_files", map[string]any{"pattern": "**/*.md", "sort": "mtime"})
	if strings.Contains(globOut, `"isError":true`) || !strings.Contains(globOut, `/spec.md`) || !strings.Contains(globOut, `\"truncated\": false`) {
		t.Fatalf("glob with sort: %s", globOut)
	}
}
