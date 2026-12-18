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

func TestMCPEditMultiHunkURLsAutoOutlineCaseCollisionHistoryAndToolFiltering(t *testing.T) {
	h, bm := newMCPTestHandler(t, true, func(r *http.Request) *Actor {
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			return &Actor{Email: "admin@1984.vc", Name: "Admin", IsAdmin: true}
		case "Bearer bucketadmin":
			return &Actor{Email: "admin@1984.vc", Name: "BucketAdmin", IsAdmin: false}
		case "Bearer ro":
			return &Actor{Email: "admin@1984.vc", Name: "ReadOnly", IsAdmin: true, Scope: "read"}
		case "Bearer scoped":
			return &Actor{Email: "admin@1984.vc", Name: "Scoped", TokenBucket: "main", TokenPath: "/Docs"}
		}
		return nil
	})

	listTools := func(authz string) map[string]bool {
		body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "http://stache.example.com/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+authz)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("tools/list %s status %d: %s", authz, rec.Code, rec.Body.String())
		}
		var resp struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		names := map[string]bool{}
		for _, tl := range resp.Result.Tools {
			names[tl.Name] = true
		}
		return names
	}

	// Permission-filtered tools/list + hidden redundant aliases.
	adminTools := listTools("good")
	if !adminTools["create_bucket"] || !adminTools["file_history"] || !adminTools["sqlite_exec"] {
		t.Fatalf("instance admin missing expected tools: %+v", adminTools)
	}
	if adminTools["share_file"] || adminTools["sqlite_batch"] {
		t.Fatalf("redundant aliases should be hidden from tools/list: %+v", adminTools)
	}
	bucketAdminTools := listTools("bucketadmin")
	if bucketAdminTools["create_bucket"] {
		t.Fatalf("non-instance-admin should not see create_bucket")
	}
	roTools := listTools("ro")
	for _, mut := range []string{"write_file", "edit_file", "mkdir", "rm", "sqlite_exec", "run_js", "create_bucket"} {
		if roTools[mut] {
			t.Fatalf("read-only token should not see mutating tool %q", mut)
		}
	}
	if !roTools["read_file"] || !roTools["file_history"] || !roTools["glob_files"] {
		t.Fatalf("read-only token missing expected read tools")
	}
	scopedTools := listTools("scoped")
	for _, blocked := range []string{"run_js", "create_bucket", "update_bucket", "file_history", "sqlite_diff", "share_directory", "list_shares", "get_state", "list_comments"} {
		if scopedTools[blocked] {
			t.Fatalf("path-scoped token should not see %q", blocked)
		}
	}

	// Write file (omitting bucket for single-bucket actor) and verify canonical url.
	md := "# Spec\n\n## Goals\n- fast\n\n## Open\n- tbd\n"
	writeOut := mcpCall(t, h, "good", "write_file", map[string]any{"path": "/Docs/spec.md", "content": md})
	if strings.Contains(writeOut, `"isError":true`) || !strings.Contains(writeOut, `https://stache.example.com/main/Docs/spec.md`) {
		t.Fatalf("write_file canonical url: %s", writeOut)
	}

	// Legacy share_file alias still works in callTool even though hidden from tools/list.
	shareOut := mcpCall(t, h, "good", "share_file", map[string]any{"bucket": "main", "path": "/Docs/spec.md", "public": true})
	if strings.Contains(shareOut, `"isError":true`) || !strings.Contains(shareOut, `/s/main/Docs/spec.md`) {
		t.Fatalf("legacy share_file callTool should remain compatible: %s", shareOut)
	}
	if strings.Contains(shareOut, `https://stache.example.com/s/main/Docs/spec.md`) {
		t.Fatalf("share url should be path-based like the HTTP shares API: %s", shareOut)
	}

	// Short Markdown file omits auto-outline; truncated/long Markdown auto-attaches headings.
	shortRead := mcpCall(t, h, "good", "read_file", map[string]any{"path": "/Docs/spec.md"})
	if strings.Contains(shortRead, `"isError":true`) || strings.Contains(shortRead, `\"headings\"`) || !strings.Contains(shortRead, `https://stache.example.com/main/Docs/spec.md`) || !strings.Contains(shortRead, `https://stache.example.com/s/main/Docs/spec.md`) {
		t.Fatalf("short read_file: %s", shortRead)
	}
	truncRead := mcpCall(t, h, "good", "read_file", map[string]any{"path": "/Docs/spec.md", "limit": 3})
	if strings.Contains(truncRead, `"isError":true`) || !strings.Contains(truncRead, `\"headings\"`) || !strings.Contains(truncRead, "Goals") {
		t.Fatalf("truncated markdown should auto-outline: %s", truncRead)
	}

	// URL-in-path resolution: workspace URL with query params, /s/ URL, bucket:/path, and wrong-host error.
	urlRead := mcpCall(t, h, "good", "read_file", map[string]any{"path": "https://stache.example.com/main/Docs/spec.md?utm_source=openbot"})
	if strings.Contains(urlRead, `"isError":true`) || !strings.Contains(urlRead, "3: ## Goals") {
		t.Fatalf("URL-in-path workspace read failed: %s", urlRead)
	}
	sURLRead := mcpCall(t, h, "good", "stat", map[string]any{"path": "https://stache.example.com/s/main/Docs/spec.md"})
	if strings.Contains(sURLRead, `"isError":true`) || !strings.Contains(sURLRead, `https://stache.example.com/main/Docs/spec.md`) {
		t.Fatalf("URL-in-path /s/ stat failed: %s", sURLRead)
	}
	colonRead := mcpCall(t, h, "good", "read_file", map[string]any{"path": "main:/Docs/spec.md"})
	if strings.Contains(colonRead, `"isError":true`) || !strings.Contains(colonRead, "3: ## Goals") {
		t.Fatalf("bucket:/path read failed: %s", colonRead)
	}
	wrongHost := mcpCall(t, h, "good", "read_file", map[string]any{"path": "https://stache.other.test/main/Docs/spec.md"})
	if !strings.Contains(wrongHost, `"isError":true`) || !strings.Contains(wrongHost, "stache.other.test") || !strings.Contains(wrongHost, "stache.example.com") {
		t.Fatalf("expected wrong-host error naming both hosts: %s", wrongHost)
	}

	// Multi-hunk edit returns unified diff + canonical url.
	editOut := mcpCall(t, h, "good", "edit_file", map[string]any{
		"path": "https://stache.example.com/main/Docs/spec.md",
		"edits": []map[string]any{
			{"old_text": "- fast", "new_text": "- very fast"},
			{"old_text": "- tbd", "new_text": "- done"},
		},
	})
	if strings.Contains(editOut, `"isError":true`) || !strings.Contains(editOut, `+- very fast`) || !strings.Contains(editOut, `+- done`) || !strings.Contains(editOut, `https://stache.example.com/main/Docs/spec.md`) {
		t.Fatalf("multi-hunk edit: %s", editOut)
	}

	// Case-collision guardrail on write_file and mkdir.
	ccWrite := mcpCall(t, h, "good", "write_file", map[string]any{"path": "/docs/other.md", "content": "nope"})
	if !strings.Contains(ccWrite, `"isError":true`) || !strings.Contains(ccWrite, "case_collision") || !strings.Contains(ccWrite, "/Docs") {
		t.Fatalf("expected case_collision on write_file: %s", ccWrite)
	}
	ccMkdir := mcpCall(t, h, "good", "mkdir", map[string]any{"path": "/docs"})
	if !strings.Contains(ccMkdir, `"isError":true`) || !strings.Contains(ccMkdir, "case_collision") {
		t.Fatalf("expected case_collision on mkdir: %s", ccMkdir)
	}

	// glob_files returns files with size, updatedAt, url (mtime desc default), and grep_files supports context.
	globOut := mcpCall(t, h, "good", "glob_files", map[string]any{"pattern": "**/*.md"})
	if strings.Contains(globOut, `"isError":true`) || !strings.Contains(globOut, `/Docs/spec.md`) || !strings.Contains(globOut, `\"updatedAt\"`) || !strings.Contains(globOut, `https://stache.example.com/main/Docs/spec.md`) || !strings.Contains(globOut, `\"truncated\": false`) {
		t.Fatalf("glob_files metadata: %s", globOut)
	}
	grepOut := mcpCall(t, h, "good", "grep_files", map[string]any{"pattern": "very fast", "context": 1})
	if strings.Contains(grepOut, `"isError":true`) || !strings.Contains(grepOut, `## Goals`) {
		t.Fatalf("grep with context: %s", grepOut)
	}

	// sqlite_exec accepts statements[] directly (absorbing sqlite_batch).
	execBatch := mcpCall(t, h, "good", "sqlite_exec", map[string]any{
		"path":   "/Docs/app.sqlite",
		"create": true,
		"statements": []map[string]any{
			{"sql": "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)"},
			{"sql": "INSERT INTO items(name) VALUES (?) RETURNING id, name", "params": []any{"Widget"}},
		},
	})
	if strings.Contains(execBatch, `"isError":true`) || !strings.Contains(execBatch, "Widget") {
		t.Fatalf("sqlite_exec with statements[] failed: %s", execBatch)
	}

	// Text file history: read_file(sha) + file_history (log + diff).
	b := bm.Get("main")
	if b.History != nil && b.History.Enabled() {
		v1, _, err := b.History.Commit(context.Background(), "commit v1")
		if err != nil {
			t.Fatalf("commit v1: %v", err)
		}
		if out := mcpCall(t, h, "good", "edit_file", map[string]any{
			"path":     "/Docs/spec.md",
			"old_text": "- very fast",
			"new_text": "- blazing fast",
		}); strings.Contains(out, `"isError":true`) {
			t.Fatalf("edit v2: %s", out)
		}
		// read_file at historical sha.
		histRead := mcpCall(t, h, "good", "read_file", map[string]any{"path": "/Docs/spec.md", "sha": v1})
		if strings.Contains(histRead, `"isError":true`) || !strings.Contains(histRead, "- very fast") || strings.Contains(histRead, "blazing") {
			t.Fatalf("historical read_file: %s", histRead)
		}
		// Scoped token blocked from historical read_file(sha).
		scopedHist := mcpCall(t, h, "scoped", "read_file", map[string]any{"path": "/Docs/spec.md", "sha": v1})
		if !strings.Contains(scopedHist, `"isError":true`) {
			t.Fatalf("scoped token should not read historical sha: %s", scopedHist)
		}
		// file_history log mode.
		logOut := mcpCall(t, h, "good", "file_history", map[string]any{"path": "/Docs/spec.md"})
		if strings.Contains(logOut, `"isError":true`) || !strings.Contains(logOut, v1) || !strings.Contains(logOut, "commit v1") {
			t.Fatalf("file_history log: %s", logOut)
		}
		// file_history diff mode against working file.
		diffWorking := mcpCall(t, h, "good", "file_history", map[string]any{"path": "/Docs/spec.md", "from_sha": v1})
		if strings.Contains(diffWorking, `"isError":true`) || !strings.Contains(diffWorking, "+- blazing fast") || !strings.Contains(diffWorking, "working") {
			t.Fatalf("file_history diff working: %s", diffWorking)
		}
		// Commit v2 and diff v1..v2.
		v2, _, err := b.History.Commit(context.Background(), "commit v2")
		if err != nil {
			t.Fatalf("commit v2: %v", err)
		}
		diffCommits := mcpCall(t, h, "good", "file_history", map[string]any{"path": "/Docs/spec.md", "from_sha": v1, "to_sha": v2})
		if strings.Contains(diffCommits, `"isError":true`) || !strings.Contains(diffCommits, "+- blazing fast") || !strings.Contains(diffCommits, v2) {
			t.Fatalf("file_history diff v1..v2: %s", diffCommits)
		}
		// Binary file diff rejected cleanly.
		binDiff := mcpCall(t, h, "good", "file_history", map[string]any{"path": "/Docs/app.sqlite", "from_sha": v1})
		if !strings.Contains(binDiff, `"isError":true`) || !strings.Contains(binDiff, "binary") {
			t.Fatalf("expected binary diff error: %s", binDiff)
		}
	}
}
