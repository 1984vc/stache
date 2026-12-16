package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func newHistoryTestServer(t *testing.T, authFn Authenticator) *Server {
	t.Helper()
	cfg := config.Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       t.TempDir(),
		PublicOrigin:  "https://stache.example.com",
		ContentOrigin: "https://staches.example.com",
		AdminEmails:   []string{"admin@1984.vc"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(cfg.DataDir, true)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{Slug: "main", Title: "Main", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	b := bm.Get("main")
	if b.History == nil || !b.History.Enabled() {
		t.Skip("git history unavailable")
	}
	srv := New(cfg, bm, state.NewCache())
	srv.SetAuthenticator(authFn)
	t.Cleanup(srv.Close)
	return srv
}

func sqliteExecReq(t *testing.T, srv *Server, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec", []byte(body), headers)
}

func TestSQLiteDiffHistorySchemaAndActorHTTP(t *testing.T) {
	srv := newHistoryTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "view-admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "view", ViewBucket: "main", ViewPath: "/crm"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","create":true,"sql":"CREATE TABLE companies (id INTEGER PRIMARY KEY, name TEXT, stage TEXT); INSERT INTO companies (name, stage) VALUES ('Acme','lead'); INSERT INTO companies (name, stage) VALUES ('Beta','lead');"}`), admin); rec.Code != 200 {
		t.Fatalf("seed exec: %d %s", rec.Code, rec.Body.String())
	}
	b := srv.buckets.Get("main")
	v1, committed, err := b.History.Commit(context.Background(), "v1")
	if err != nil || !committed {
		t.Fatalf("commit v1: committed=%v err=%v", committed, err)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","sql":"UPDATE companies SET stage='partner' WHERE id=1; INSERT INTO companies (name, stage) VALUES ('Gamma','lead');"}`), admin); rec.Code != 200 {
		t.Fatalf("v2 exec: %d %s", rec.Code, rec.Body.String())
	}
	v2, committed, err := b.History.Commit(context.Background(), "v2")
	if err != nil || !committed || v2 == v1 {
		t.Fatalf("commit v2: sha=%q committed=%v err=%v", v2, committed, err)
	}
	// Working tree change after v2.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","sql":"DELETE FROM companies WHERE id=2;"}`), admin); rec.Code != 200 {
		t.Fatalf("working exec: %d %s", rec.Code, rec.Body.String())
	}

	// Commit-to-commit diff: v2 vs parent v1.
	rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/diff",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","to_sha":"`+v2+`"}`), admin)
	if rec.Code != 200 {
		t.Fatalf("diff v1..v2: %d %s", rec.Code, rec.Body.String())
	}
	var diff struct {
		FromSHA       string `json:"fromSha"`
		ToSHA         string `json:"toSha"`
		TotalChanges  int    `json:"totalChanges"`
		SchemaChanged bool   `json:"schemaChanged"`
		Tables        []struct {
			Name          string `json:"name"`
			InsertedCount int    `json:"insertedCount"`
			UpdatedCount  int    `json:"updatedCount"`
			Changes       []struct {
				Type    string                    `json:"type"`
				Changes map[string]map[string]any `json:"changes"`
			} `json:"changes"`
		} `json:"tables"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &diff); err != nil {
		t.Fatalf("decode diff: %v %s", err, rec.Body.String())
	}
	if diff.FromSHA != v1 || diff.ToSHA != v2 || diff.TotalChanges != 2 || len(diff.Tables) != 1 || diff.Tables[0].InsertedCount != 1 || diff.Tables[0].UpdatedCount != 1 {
		t.Fatalf("unexpected v2 diff: %+v", diff)
	}
	// Working tree diff (to_sha omitted): latest commit touching path (v2) -> disk.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/diff",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"deletedCount":1`) || !strings.Contains(rec.Body.String(), `"fromSha":"`+v2+`"`) {
		t.Fatalf("working diff: %d %s", rec.Code, rec.Body.String())
	}
	// Historical read-only query at v1 returns pre-v2 value.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","sha":"`+v1+`","sql":"SELECT stage FROM companies WHERE id=1"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"lead"`) {
		t.Fatalf("historical query: %d %s", rec.Code, rec.Body.String())
	}
	// Historical query requires bucket admin; non-admin and view identities denied.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","sha":"`+v1+`","sql":"SELECT 1"}`), map[string]string{"X-Test-User": "member"})
	if rec.Code != 403 {
		t.Fatalf("expected 403 for non-admin historical query, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite","sha":"`+v1+`","sql":"SELECT 1"}`), map[string]string{"X-Test-User": "view-admin"})
	if rec.Code != 403 {
		t.Fatalf("expected 403 for view identity historical query, got %d %s", rec.Code, rec.Body.String())
	}
	// Content origin must not expose diff.
	rec = doReq(srv, "POST", "staches.example.com", "/api/fs/sqlite/diff",
		[]byte(`{"bucket":"main","path":"/crm/vc.sqlite"}`), admin)
	if rec.Code != 404 {
		t.Fatalf("expected 404 for content-origin diff, got %d", rec.Code)
	}

	// Schema live + historical (content origin allowed for live path read).
	rec = doReq(srv, "GET", "staches.example.com", "/api/fs/sqlite/schema?bucket=main&path=/crm/vc.sqlite", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"companies"`) || !strings.Contains(rec.Body.String(), `"rowCount":2`) {
		t.Fatalf("live schema: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/sqlite/schema?bucket=main&path=/crm/vc.sqlite&sha="+v1, nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"rowCount":2`) {
		t.Fatalf("historical schema: %d %s", rec.Code, rec.Body.String())
	}

	// HTTP batch: RETURNING rows, FK enforcement, and audit actor functions.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","create":true,"sql":"CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT, actor TEXT, via TEXT); CREATE TRIGGER notes_audit AFTER INSERT ON notes BEGIN UPDATE notes SET actor=stache_actor(), via=stache_actor_via() WHERE id=NEW.id; END;"}`), admin)
	if rec.Code != 200 {
		t.Fatalf("audit create: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/batch",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","statements":[{"sql":"INSERT INTO notes(body) VALUES (?) RETURNING id, body","params":["hello"]},{"sql":"INSERT INTO notes(body) VALUES (?)","params":["world"]}]}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"hello"`) || !strings.Contains(rec.Body.String(), `"lastInsertRowid":2`) {
		t.Fatalf("batch: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","sql":"SELECT actor, via FROM notes WHERE id=2"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"admin@1984.vc"`) || !strings.Contains(rec.Body.String(), `"bearer"`) {
		t.Fatalf("actor audit query: %d %s", rec.Code, rec.Body.String())
	}
	// FK rejection through batch and whole-batch rollback.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","sql":"CREATE TABLE parents (id INTEGER PRIMARY KEY); CREATE TABLE children (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES parents(id)); INSERT INTO parents(id) VALUES (1);"}`), admin); rec.Code != 200 {
		t.Fatalf("fk schema: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/batch",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","statements":[{"sql":"INSERT INTO parents(id) VALUES (2)"},{"sql":"INSERT INTO children(parent_id) VALUES (999)"}]}`), admin)
	if rec.Code == 200 {
		t.Fatalf("expected FK failure in batch: %s", rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/audit.sqlite","sql":"SELECT count(*) FROM parents"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `1`) {
		t.Fatalf("expected rollback (parents=1): %d %s", rec.Code, rec.Body.String())
	}
}

func TestScopedTokenHTTPServer(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "scoped":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer", TokenBucket: "main", TokenPath: "/crm"}
		case "bucket-wide":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer", TokenBucket: "main"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	scoped := map[string]string{"X-Test-User": "scoped"}
	bucketWide := map[string]string{"X-Test-User": "bucket-wide"}
	if _, err := srv.buckets.Create(buckets.CreateInput{Slug: "other", Title: "Other", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}}}, ""); err != nil {
		t.Fatalf("create other: %v", err)
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/a.md", []byte("ok"), admin); rec.Code != 200 {
		t.Fatalf("seed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/other"}`), admin); rec.Code != 201 {
		t.Fatalf("mkdir other: %d %s", rec.Code, rec.Body.String())
	}
	// Allowed path inside prefix.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/a.md", nil, scoped); rec.Code != 200 {
		t.Fatalf("scoped read inside prefix: %d %s", rec.Code, rec.Body.String())
	}
	// Sibling path, other bucket, moves leaving prefix, search outside prefix denied.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/secret.md", nil, scoped); rec.Code != 403 && rec.Code != 404 {
		t.Fatalf("expected scoped sibling read denied, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=other&path=/", nil, scoped); rec.Code != 403 {
		t.Fatalf("expected cross-bucket denied, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/move", []byte(`{"bucket":"main","from":"/crm/a.md","to":"/outside/a.md"}`), scoped); rec.Code != 403 {
		t.Fatalf("expected move outside prefix denied, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/search?bucket=main&q=ok&path=/", nil, scoped); rec.Code != 403 {
		t.Fatalf("expected search outside prefix denied, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/search?bucket=main&q=ok&path=/crm", nil, scoped); rec.Code != 200 {
		t.Fatalf("expected search inside prefix allowed, got %d %s", rec.Code, rec.Body.String())
	}
	// Bucket listing filtered; bucket/creation/share management denied.
	rec := doReq(srv, "GET", "stache.example.com", "/api/buckets", nil, scoped)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"main"`) || strings.Contains(rec.Body.String(), `"other"`) || strings.Contains(rec.Body.String(), `"canCreate":true`) {
		t.Fatalf("scoped buckets list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/buckets", []byte(`{"slug":"nope","title":"Nope","admins":{"emails":["admin@1984.vc"]}}`), scoped); rec.Code != 403 {
		t.Fatalf("scoped create bucket should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=main", nil, scoped); rec.Code != 403 {
		t.Fatalf("scoped shares list should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec", []byte(`{"bucket":"main","path":"/crm/x.sqlite","create":true,"sql":"CREATE TABLE t(a)"}`), scoped); rec.Code != 200 {
		t.Fatalf("scoped sqlite inside prefix: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec", []byte(`{"bucket":"main","path":"/x.sqlite","create":true,"sql":"CREATE TABLE t(a)"}`), scoped); rec.Code != 403 {
		t.Fatalf("scoped sqlite outside prefix should be 403, got %d", rec.Code)
	}
	// Path-scoped tokens cannot run scripts; bucket-wide scoped tokens can.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/js", []byte(`{"bucket":"main","code":"return 1;"}`), scoped); rec.Code != 403 {
		t.Fatalf("path-scoped run_js should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/js", []byte(`{"bucket":"main","code":"return 1;"}`), bucketWide); rec.Code != 200 {
		t.Fatalf("bucket-wide run_js should work, got %d %s", rec.Code, rec.Body.String())
	}
	// State/comments for a share outside the token prefix are denied.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares", []byte(`{"bucket":"main","path":"/crm","slug":"crm","public":true}`), admin); rec.Code != 201 {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares", []byte(`{"bucket":"main","path":"/other","slug":"other","public":true}`), admin); rec.Code != 201 {
		t.Fatalf("share other: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/stashes/other/state", nil, scoped); rec.Code != 403 {
		t.Fatalf("scoped share state outside prefix should be 403, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestFSWatchSSE(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/fs/watch?bucket=main&path=/crm", nil)
	req.Host = "stache.example.com"
	req.Header.Set("X-Test-User", "admin")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("watch connect: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected watch response: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	// Wait for connected comment then write inside /crm and outside /other.
	deadline := time.After(2 * time.Second)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("watch stream closed early")
			}
			if strings.HasPrefix(line, ": connected") {
				goto connected
			}
		case <-deadline:
			t.Fatalf("timed out waiting for connected event")
		}
	}
connected:
	// Write outside path first: should be filtered out, then inside path.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/other/x.md", []byte("x"), map[string]string{"X-Test-User": "admin"}); rec.Code != 200 {
		t.Fatalf("write outside: %d", rec.Code)
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/note.md", []byte("hello"), map[string]string{"X-Test-User": "admin"}); rec.Code != 200 {
		t.Fatalf("write inside: %d %s", rec.Code, rec.Body.String())
	}
	gotData := ""
	timeout := time.After(3 * time.Second)
	for gotData == "" {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("stream closed")
			}
			if strings.HasPrefix(line, "data: ") {
				gotData = strings.TrimPrefix(line, "data: ")
			}
		case <-timeout:
			t.Fatalf("timed out waiting for watch event")
		}
	}
	if !strings.Contains(gotData, `"path":"/crm/note.md"`) || !strings.Contains(gotData, `"kind":"write"`) || !strings.Contains(gotData, `"actor":"admin@1984.vc"`) || strings.Contains(gotData, "/other/x.md") {
		t.Fatalf("unexpected watch event: %s", gotData)
	}
	// Watch endpoint requires path read access.
	rec := doReq(srv, "GET", "stache.example.com", "/api/fs/watch?bucket=main&path=/crm", nil, nil)
	if rec.Code != 401 {
		t.Fatalf("expected 401 for anonymous watch, got %d", rec.Code)
	}
	_ = bytes.MinRead
}
