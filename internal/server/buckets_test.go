package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/state"
)

func newBucketTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Config{
		Listen:        "127.0.0.1:8080",
		DataDir:       t.TempDir(),
		PublicOrigin:  "https://stache.example.com",
		ContentOrigin: "https://staches.example.com",
		AdminEmails:   []string{"super@example.com"},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	bm, err := buckets.New(cfg.DataDir, false)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	srv := New(cfg, bm, state.NewCache(), nil)
	srv.SetAuthenticator(func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "super":
			return &Identity{Email: "super@example.com", Name: "Super", Via: "bearer"}
		case "team":
			return &Identity{Email: "team@example.com", Name: "Team", Via: "bearer"}
		case "mdp":
			return &Identity{Email: "mdp@example.com", Name: "MDP", Via: "bearer"}
		case "menu":
			return &Identity{Email: "other@example.com", Name: "Other", Via: "bearer"}
		}
		return nil
	})
	return srv
}

func TestBucketsIsolationCrossMoveAndShares(t *testing.T) {
	srv := newBucketTestServer(t)
	super := map[string]string{"X-Test-User": "super"}
	team := map[string]string{"X-Test-User": "team"}
	mdp := map[string]string{"X-Test-User": "mdp"}
	other := map[string]string{"X-Test-User": "menu"}

	// Non-instance admin cannot create buckets.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/buckets", []byte(`{"slug":"x","title":"X"}`), team); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 creating bucket as non-super, got %d %s", rec.Code, rec.Body.String())
	}

	// Instance admin creates Team and MDP with independent admin lists.
	rec := doReq(srv, "POST", "stache.example.com", "/api/buckets",
		[]byte(`{"slug":"team","title":"Team","admins":{"emails":["team@example.com","mdp@example.com"]}}`), super)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create team: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/buckets",
		[]byte(`{"slug":"mdp","title":"MDP","admins":{"emails":["mdp@example.com"]}}`), super)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mdp: %d %s", rec.Code, rec.Body.String())
	}

	// Bucket list is scoped to bucket admins; super sees none unless ?all=1.
	rec = doReq(srv, "GET", "stache.example.com", "/api/buckets", nil, team)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"team"`) || strings.Contains(rec.Body.String(), `"mdp"`) {
		t.Fatalf("team bucket list: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/buckets", nil, mdp)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"team"`) || !strings.Contains(rec.Body.String(), `"mdp"`) {
		t.Fatalf("mdp bucket list: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/buckets", nil, super)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"team"`) || strings.Contains(rec.Body.String(), `"mdp"`) || !strings.Contains(rec.Body.String(), `"canCreate":true`) {
		t.Fatalf("super bucket list should be empty with canCreate: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PATCH", "stache.example.com", "/api/buckets/mdp", []byte(`{"title":"Hacked"}`), super); rec.Code != http.StatusForbidden {
		t.Fatalf("global admin not bucket admin must not edit bucket: %d %s", rec.Code, rec.Body.String())
	}

	// Missing bucket is rejected; non-admin bucket access is denied.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?path=/", nil, team); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bucket_required, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=team&path=/", nil, super); rec.Code != http.StatusForbidden {
		t.Fatalf("super not bucket admin should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=mdp&path=/", nil, team); rec.Code != http.StatusForbidden {
		t.Fatalf("team admin on mdp should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=team&path=/", nil, other); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider on team should be 403, got %d", rec.Code)
	}

	// Team admin writes a file in Team; MDP admin cannot see it.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=team&path=/shared/note.md", []byte("# Team note\n"), team); rec.Code != 200 {
		t.Fatalf("put team file: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=mdp&path=/shared/note.md", nil, mdp); rec.Code != http.StatusNotFound {
		t.Fatalf("expected mdp not to see team file, got %d", rec.Code)
	}

	// MDP (admin of both) can copy and move between buckets.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"mdp","path":"/import"}`), mdp); rec.Code != 201 {
		t.Fatalf("mkdir mdp: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/copy",
		[]byte(`{"from_bucket":"team","from":"/shared/note.md","to_bucket":"mdp","to":"/import/note.md"}`), mdp); rec.Code != 200 {
		t.Fatalf("cross-bucket copy: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=mdp&path=/import/note.md", nil, mdp)
	if rec.Code != 200 || rec.Body.String() != "# Team note\n" {
		t.Fatalf("copied file: %d %q", rec.Code, rec.Body.String())
	}
	// Team admin is not admin of MDP, so cross-bucket move fails.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/move",
		[]byte(`{"from_bucket":"team","from":"/shared/note.md","to_bucket":"mdp","to":"/import/note2.md"}`), team); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross move by single-bucket admin, got %d", rec.Code)
	}
	// Missing source returns 404; copying into a missing parent auto-creates it.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/move",
		[]byte(`{"from_bucket":"team","from":"/shared/does-not-exist.md","to_bucket":"mdp","to":"/import/nope.md"}`), mdp); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 missing source, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/copy",
		[]byte(`{"from_bucket":"team","from":"/shared/note.md","to_bucket":"mdp","to":"/auto-created/sub/note.md"}`), mdp); rec.Code != 200 {
		t.Fatalf("expected cross-bucket copy to auto-create parent dirs, got %d %s", rec.Code, rec.Body.String())
	}
	// Cross-bucket move by admin of both.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/move",
		[]byte(`{"from_bucket":"team","from":"/shared/note.md","to_bucket":"mdp","to":"/import/moved.md"}`), mdp); rec.Code != 200 {
		t.Fatalf("cross-bucket move: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/stat?bucket=team&path=/shared/note.md", nil, team); rec.Code != http.StatusNotFound {
		t.Fatalf("source should be gone, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=mdp&path=/import/moved.md", nil, mdp)
	if rec.Code != 200 || rec.Body.String() != "# Team note\n" {
		t.Fatalf("moved file: %d %q", rec.Code, rec.Body.String())
	}

	// Shares are scoped to their bucket; public serving still works.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"mdp","path":"/import","slug":"imports","public":true}`), mdp)
	if rec.Code != 201 {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	importsToken := shareTokenFromResponse(t, rec.Body.String())
	if rec := doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=mdp", nil, team); rec.Code != http.StatusForbidden {
		t.Fatalf("team admin listing mdp shares should be 403, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=mdp", nil, mdp)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug":"imports"`) || !strings.Contains(rec.Body.String(), `"bucket":"mdp"`) {
		t.Fatalf("mdp list shares: %d %s", rec.Code, rec.Body.String())
	}
	// Duplicate slug across buckets is rejected.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"team","path":"/dup"}`), team)
	if rec.Code != 201 {
		t.Fatalf("mkdir team dup: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"team","path":"/dup","slug":"imports","public":true}`), team)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate slug across buckets, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/mdp/import/moved.md", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("public share without token should be 404: %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/mdp/import/moved.md", importsToken), nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Team note") {
		t.Fatalf("public share serve: %d %s", rec.Code, rec.Body.String())
	}

	// SQLite/state/search/history require a bucket.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"mdp","path":"/import/data.sqlite","create":true,"sql":"CREATE TABLE t (name TEXT); INSERT INTO t VALUES ('ok')"}`), mdp)
	if rec.Code != 200 {
		t.Fatalf("sqlite exec: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"mdp","path":"/import/data.sqlite","sql":"SELECT name FROM t"}`), mdp)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("sqlite query: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/search?q=Team", nil, team); rec.Code != http.StatusBadRequest {
		t.Fatalf("search without bucket should be 400, got %d", rec.Code)
	}
	// State and comments work through the share slug in the moved bucket.
	rec = doReq(srv, "PUT", "stache.example.com", "/api/stashes/imports/state", []byte(`{"ok":true}`), mdp)
	if rec.Code != 200 {
		t.Fatalf("state put through share: %d %s", rec.Code, rec.Body.String())
	}
	var st map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected state: %s", rec.Body.String())
	}
}

func TestBucketsCrossMoveSharedDirCarriesShareAndState(t *testing.T) {
	srv := newBucketTestServer(t)
	super := map[string]string{"X-Test-User": "super"}
	team := map[string]string{"X-Test-User": "team"}
	mdp := map[string]string{"X-Test-User": "mdp"}
	for _, b := range []string{
		`{"slug":"team","title":"Team","admins":{"emails":["team@example.com","mdp@example.com"]}}`,
		`{"slug":"mdp","title":"MDP","admins":{"emails":["mdp@example.com"]}}`,
	} {
		if rec := doReq(srv, "POST", "stache.example.com", "/api/buckets", []byte(b), super); rec.Code != 201 {
			t.Fatalf("create bucket: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=team&path=/docs/index.md", []byte("# Docs\n"), team); rec.Code != 200 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"mdp","path":"/dest"}`), mdp); rec.Code != 201 {
		t.Fatalf("mkdir: %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"team","path":"/docs","slug":"docs","public":true}`), team)
	if rec.Code != 201 {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	docsToken := shareTokenFromResponse(t, rec.Body.String())
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/stashes/docs/state", []byte(`{"v":1}`), team); rec.Code != 200 {
		t.Fatalf("state: %d %s", rec.Code, rec.Body.String())
	}
	// Cross-bucket move of the shared directory preserves share + state.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/move",
		[]byte(`{"from_bucket":"team","from":"/docs","to_bucket":"mdp","to":"/dest/docs"}`), mdp); rec.Code != 200 {
		t.Fatalf("cross move shared dir: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=team", nil, team); rec.Code != 200 || strings.Contains(rec.Body.String(), `"slug":"docs"`) {
		t.Fatalf("team should no longer own share: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=mdp", nil, mdp)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug":"docs"`) || !strings.Contains(rec.Body.String(), `"path":"/dest/docs"`) {
		t.Fatalf("mdp should own moved share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/mdp/dest/docs/", docsToken), nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Docs") {
		t.Fatalf("public moved share: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", withShareToken("/api/stashes/docs/state", docsToken), nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"v":1`) {
		t.Fatalf("moved share state: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBucketDeleteRequiresInstanceAdmin(t *testing.T) {
	srv := newBucketTestServer(t)
	super := map[string]string{"X-Test-User": "super"}
	team := map[string]string{"X-Test-User": "team"}

	if rec := doReq(srv, "POST", "stache.example.com", "/api/buckets",
		[]byte(`{"slug":"temp","title":"Temp","admins":{"emails":["team@example.com","super@example.com"]}}`), super); rec.Code != 201 {
		t.Fatalf("create bucket: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=temp&path=/note.md", []byte("bye"), team); rec.Code != 200 {
		t.Fatalf("seed file: %d %s", rec.Code, rec.Body.String())
	}

	// Bucket settings shell route renders HTML.
	if rec := doReq(srv, "GET", "stache.example.com", "/settings/buckets/temp", nil, super); rec.Code != 200 || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Fatalf("settings page: %d", rec.Code)
	}
	// GET /api/buckets/{bucket} reports canDelete based on instance admin status.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/buckets/temp", nil, team); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canDelete":false`) {
		t.Fatalf("team get bucket: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/buckets/temp", nil, super); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canDelete":true`) {
		t.Fatalf("super get bucket: %d %s", rec.Code, rec.Body.String())
	}
	// Non-instance-admin bucket admin cannot delete the bucket.
	if rec := doReq(srv, "DELETE", "stache.example.com", "/api/buckets/temp", nil, team); rec.Code != http.StatusForbidden {
		t.Fatalf("team delete bucket should be 403, got %d %s", rec.Code, rec.Body.String())
	}
	// Instance admin can delete the bucket and all its files.
	if rec := doReq(srv, "DELETE", "stache.example.com", "/api/buckets/temp", nil, super); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"deleted":"temp"`) {
		t.Fatalf("super delete bucket: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/buckets/temp", nil, super); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted bucket still exists: %d %s", rec.Code, rec.Body.String())
	}
}
