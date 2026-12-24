package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPathBasedViewerRenderingAndSluglessShareAPI(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}

	// Admin previews unshared content via /s/<bucket>/<path>.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/readme.md", []byte("# Hello Viewer\n\nSome **bold** text.\n"), admin); rec.Code != 200 {
		t.Fatalf("put markdown: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/other.txt", []byte("plain"), admin); rec.Code != 200 {
		t.Fatalf("put txt: %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, admin)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "readme.md") || !strings.Contains(rec.Body.String(), "other.txt") {
		t.Fatalf("directory listing: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/readme.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<article>") || !strings.Contains(rec.Body.String(), `<h1 id="hello-viewer">`) || !strings.Contains(rec.Body.String(), "Hello Viewer</a></h1>") || strings.Contains(rec.Body.String(), "**bold**") {
		t.Fatalf("markdown rendered view failed: %d %s", rec.Code, rec.Body.String())
	}
	// /api/fs/file remains the raw view.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/readme.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Hello Viewer") {
		t.Fatalf("raw API view failed: %d %s", rec.Code, rec.Body.String())
	}

	// Anonymous cannot preview unshared content.
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous unshared, got %d", rec.Code)
	}

	// Slugless share: just bucket + path + access. URL is path-based.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}`), admin)
	if rec.Code != 201 {
		t.Fatalf("create slugless share: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"url":"/s/main/notes/"`) {
		t.Fatalf("share url should be path-based: %s", rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 anonymous restricted share, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, member)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "readme.md") {
		t.Fatalf("member restricted listing: %d %s", rec.Code, rec.Body.String())
	}
	// Share modal editing access in place (same bucket+path, new access).
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes","access":{"public":true,"members":false,"emails":[],"roles":[]}}`), admin)
	if rec.Code != 200 {
		t.Fatalf("update slugless share: %d %s", rec.Code, rec.Body.String())
	}
	notesToken := shareTokenFromResponse(t, rec.Body.String())
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/readme.md", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("public share without token should be 404: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/notes/readme.md", notesToken), nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `<h1 id="hello-viewer">`) || !strings.Contains(rec.Body.String(), "Hello Viewer</a></h1>") {
		t.Fatalf("public markdown after update: %d %s", rec.Code, rec.Body.String())
	}
	// Directory with index.md renders index instead of a listing.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/index.md", []byte("# Docs Home\n"), admin); rec.Code != 200 {
		t.Fatalf("put index: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/docs/", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<h1 id="docs-home">`) || !strings.Contains(rec.Body.String(), "Docs Home</a></h1>") || strings.Contains(rec.Body.String(), "role=\"list\"") {
		t.Fatalf("index.md should render: %d %s", rec.Code, rec.Body.String())
	}
	// A share with an explicit entry renders that entry at the share root, with ?view=files still listing.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes","kind":"markdown","entry":"readme.md"}`), admin)
	if rec.Code != 200 && rec.Code != 201 {
		t.Fatalf("set share entry: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<h1 id="hello-viewer">`) || !strings.Contains(rec.Body.String(), "Hello Viewer</a></h1>") || strings.Contains(rec.Body.String(), "role=\"list\"") {
		t.Fatalf("entry markdown should render at share root: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/?view=files", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "other.txt") {
		t.Fatalf("view=files should still list shared folder: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCleanWorkspaceURLsAndFrameChrome(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}

	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/notes/post.md", []byte("# Post\n"), admin); rec.Code != 200 {
		t.Fatalf("put markdown: %d %s", rec.Code, rec.Body.String())
	}

	// Clean workspace URLs serve the shell HTML for known buckets.
	for _, p := range []string{"/main", "/main/notes", "/main/notes/post.md", "/Main/notes/post.md"} {
		rec := doReq(srv, "GET", "stache.example.com", p, nil, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<div id="app">`) || !strings.Contains(rec.Body.String(), "__STACHE_EDITOR__") {
			t.Fatalf("expected shell HTML for %s, got %d", p, rec.Code)
		}
	}

	// Unknown top-level path returns 404.
	if rec := doReq(srv, "GET", "stache.example.com", "/nonexistent-bucket/foo", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown bucket path, got %d", rec.Code)
	}
	// Unknown /api/* path returns JSON 404.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/does-not-exist", nil, nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected JSON 404 for unknown /api path, got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Embedded frame chrome suppression is present in both markdown and directory templates.
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/notes/post.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ".in-frame .top{display:none}") {
		t.Fatalf("markdown missing in-frame rule: %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/notes/", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ".in-frame .top{display:none}") {
		t.Fatalf("listing missing in-frame rule: %d", rec.Code)
	}
}

func TestShareReadOnlyAndWritePermissionsIncludingSQLite(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "outsider":
			return &Identity{Email: "outsider@example.org", Name: "Outsider", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}
	outsider := map[string]string{"X-Test-User": "outsider"}

	// Seed a shared folder with a markdown file and a SQLite database, plus an unshared sibling.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/collab/doc.md", []byte("# Hello\n"), admin); rec.Code != 200 {
		t.Fatalf("put doc: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/secret/private.md", []byte("secret"), admin); rec.Code != 200 {
		t.Fatalf("put secret: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","create":true,"sql":"CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items (name) VALUES ('seed');"}`), admin); rec.Code != 200 {
		t.Fatalf("seed sqlite: %d %s", rec.Code, rec.Body.String())
	}

	// 1. Read-only share for *@1984.vc (write omitted -> defaults to false).
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/collab","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}`), admin); rec.Code != 201 {
		t.Fatalf("create ro share: %d %s", rec.Code, rec.Body.String())
	}

	// Member can read files, list (without .stache), and query SQLite.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/access?bucket=main&path=/collab/doc.md", nil, member); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canRead":true`) || !strings.Contains(rec.Body.String(), `"canWrite":false`) {
		t.Fatalf("ro access check: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/collab", nil, member); rec.Code != 200 || strings.Contains(rec.Body.String(), ".stache") {
		t.Fatalf("ro list: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/collab/doc.md", nil, member); rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Hello") {
		t.Fatalf("ro file get: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","sql":"SELECT name FROM items"}`), member); rec.Code != 200 || !strings.Contains(rec.Body.String(), "seed") {
		t.Fatalf("ro sqlite query: %d %s", rec.Code, rec.Body.String())
	}

	// Member cannot write files or exec SQLite on a read-only share, nor read outside the share.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/collab/doc.md", []byte("hacked"), member); rec.Code != 403 {
		t.Fatalf("expected 403 on ro file put, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","sql":"INSERT INTO items (name) VALUES ('nope')"}`), member); rec.Code != 403 {
		t.Fatalf("expected 403 on ro sqlite exec, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/secret/private.md", nil, member); rec.Code != 403 {
		t.Fatalf("expected 403 reading outside share, got %d", rec.Code)
	}

	// 2. Upgrade share to read & write (write: true).
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/collab","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[],"write":true}}`), admin); rec.Code != 200 {
		t.Fatalf("upgrade rw share: %d %s", rec.Code, rec.Body.String())
	}

	if rec := doReq(srv, "GET", "stache.example.com", "/api/access?bucket=main&path=/collab/doc.md", nil, member); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canWrite":true`) {
		t.Fatalf("rw access check: %d %s", rec.Code, rec.Body.String())
	}

	// Member can write files, mkdir, copy/move/delete inside share, and exec SQLite (existing & new DB).
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/collab/doc.md", []byte("# Updated by member\n"), member); rec.Code != 200 {
		t.Fatalf("rw file put: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/collab/sub"}`), member); rec.Code != 201 {
		t.Fatalf("rw mkdir: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","sql":"INSERT INTO items (name) VALUES ('from-member')"}`), member); rec.Code != 200 {
		t.Fatalf("rw sqlite exec existing: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/collab/sub/new.sqlite","create":true,"sql":"CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('ok');"}`), member); rec.Code != 200 {
		t.Fatalf("rw sqlite create new: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","sql":"SELECT name FROM items ORDER BY id"}`), member); rec.Code != 200 || !strings.Contains(rec.Body.String(), "from-member") {
		t.Fatalf("rw sqlite verify: %d %s", rec.Code, rec.Body.String())
	}

	// Member STILL cannot delete the share root, touch .stache, or write outside the share.
	if rec := doReq(srv, "DELETE", "stache.example.com", "/api/fs?bucket=main&path=/collab&recursive=1", nil, member); rec.Code != 403 {
		t.Fatalf("expected 403 deleting share root, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/collab/.stache/share.json", nil, member); rec.Code == 200 {
		t.Fatalf("non-admin must never read .stache/share.json, got %d", rec.Code)
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/secret/pwn.md", []byte("no"), member); rec.Code != 403 {
		t.Fatalf("expected 403 writing outside share, got %d", rec.Code)
	}
	// Outsider is completely blocked.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/collab/app.sqlite","sql":"DELETE FROM items"}`), outsider); rec.Code != 403 {
		t.Fatalf("expected 403 for outsider sqlite exec, got %d", rec.Code)
	}

	// 3. Content-origin HTML apps (staches.example.com) can call same-origin sqlite/query and sqlite/exec.
	srvView := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "member-view" {
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "view", ViewBucket: "main", ViewPath: "/app"}
		}
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	if rec := doReq(srvView, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/app/crm.sqlite","create":true,"sql":"CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('init');"}`), admin); rec.Code != 200 {
		t.Fatalf("seed app sqlite: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srvView, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/app","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[],"write":true}}`), admin); rec.Code != 201 {
		t.Fatalf("share app rw: %d %s", rec.Code, rec.Body.String())
	}
	// Same-origin query on content host works.
	if rec := doReq(srvView, "POST", "staches.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/app/crm.sqlite","sql":"SELECT v FROM t"}`),
		map[string]string{"X-Test-User": "member-view"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "init") {
		t.Fatalf("content-origin sqlite query: %d %s", rec.Code, rec.Body.String())
	}
	// Mutation on content host without X-Stache-CSRF is rejected (403).
	if rec := doReq(srvView, "POST", "staches.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/app/crm.sqlite","sql":"INSERT INTO t VALUES ('no-csrf')"}`),
		map[string]string{"X-Test-User": "member-view", "Origin": "https://staches.example.com"}); rec.Code != 403 {
		t.Fatalf("expected 403 without CSRF header on content host, got %d", rec.Code)
	}
	// Mutation on content host with X-Stache-CSRF: 1 succeeds.
	if rec := doReq(srvView, "POST", "staches.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/app/crm.sqlite","sql":"INSERT INTO t VALUES ('from-app')"}`),
		map[string]string{"X-Test-User": "member-view", "Origin": "https://staches.example.com", "X-Stache-CSRF": "1"}); rec.Code != 200 {
		t.Fatalf("content-origin sqlite exec: %d %s", rec.Code, rec.Body.String())
	}
	// Admin-only shell endpoints stay unavailable on content host.
	if rec := doReq(srvView, "GET", "staches.example.com", "/api/shares?bucket=main", nil,
		map[string]string{"X-Test-User": "member-view"}); rec.Code != 404 {
		t.Fatalf("expected 404 for /api/shares on content host, got %d", rec.Code)
	}
}

func TestPublicShareOpenRedirectsAnonymousToContentOrigin(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity { return nil })
	admin := map[string]string{"X-Test-User": "admin"}
	srv.SetAuthenticator(func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pub/index.html", []byte("<!doctype html><h1>Public</h1>"), admin); rec.Code != 200 {
		t.Fatalf("seed public file: %d %s", rec.Code, rec.Body.String())
	}
	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/pub","access":{"public":true}}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share public: %d %s", recShare.Code, recShare.Body.String())
	}
	pubToken := shareTokenFromResponse(t, recShare.Body.String())
	// Clean path without token is hidden.
	rec := doReq(srv, "GET", "stache.example.com", "/api/open?next=/s/main/pub/", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("public open without token should be 404, got %d %s", rec.Code, rec.Body.String())
	}
	pubNext := withShareToken("/s/main/pub/", pubToken)
	rec = doReq(srv, "GET", "stache.example.com", "/api/open?next="+url.QueryEscape(pubNext), nil, nil)
	if rec.Code != http.StatusFound {
		t.Fatalf("open public: %d %s", rec.Code, rec.Body.String())
	}
	wantLoc := "https://staches.example.com" + pubNext
	if loc := rec.Header().Get("Location"); loc != wantLoc {
		t.Fatalf("anonymous public open should go to content origin %q, got %q", wantLoc, loc)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/pub/", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("anonymous public content without token should be 404: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", pubNext, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Public") {
		t.Fatalf("anonymous public content: %d %s", rec.Code, rec.Body.String())
	}
}

func TestShellShareRawRedirectsToContentOrigin(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pub/report.md", []byte("# Raw Report\n"), admin); rec.Code != 200 {
		t.Fatalf("seed public file: %d %s", rec.Code, rec.Body.String())
	}
	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/pub","access":{"public":true}}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share public: %d %s", recShare.Code, recShare.Body.String())
	}
	token := shareTokenFromResponse(t, recShare.Body.String())
	rawPath := withShareToken("/s/main/pub/report.md?raw=1", token)

	// Shell /s/...?raw=1 hands off to /api/open instead of returning the SPA shell.
	rec := doReq(srv, "GET", "stache.example.com", rawPath, nil, nil)
	wantOpen := "/api/open?next=" + url.QueryEscape(rawPath)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != wantOpen {
		t.Fatalf("shell raw redirect: %d %q (want %q)", rec.Code, rec.Header().Get("Location"), wantOpen)
	}
	rec = doReq(srv, "GET", "stache.example.com", rec.Header().Get("Location"), nil, nil)
	wantContent := "https://staches.example.com" + rawPath
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != wantContent {
		t.Fatalf("open raw handoff: %d %q (want %q)", rec.Code, rec.Header().Get("Location"), wantContent)
	}
	rec = doReq(srv, "GET", "staches.example.com", rawPath, nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "# Raw Report\n" {
		t.Fatalf("content raw bytes: %d %q", rec.Code, rec.Body.String())
	}
}

func TestPublicShareTokenCookieAndLinkPropagation(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pub/a.txt", []byte("alpha"), admin); rec.Code != 200 {
		t.Fatalf("put a: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pub/sub/b.txt", []byte("beta"), admin); rec.Code != 200 {
		t.Fatalf("put b: %d %s", rec.Code, rec.Body.String())
	}
	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/pub","public":true}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share pub: %d %s", recShare.Code, recShare.Body.String())
	}
	token := shareTokenFromResponse(t, recShare.Body.String())

	// Tokenized listing sets the share cookie and propagates the token in links.
	listPath := withShareToken("/s/main/pub/", token)
	rec := doReq(srv, "GET", "staches.example.com", listPath, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "a.txt") {
		t.Fatalf("tokenized listing: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Set-Cookie"), shareTokenCookieName(token)+"=1") {
		t.Fatalf("viewer did not set share cookie: %q", rec.Header().Get("Set-Cookie"))
	}
	if !strings.Contains(rec.Body.String(), withShareToken("/s/main/pub/a.txt", token)) {
		t.Fatalf("directory listing did not propagate share token: %s", rec.Body.String())
	}

	// The cookie authorizes clean viewer and API reads on the content origin.
	cookieHdr := map[string]string{"Cookie": shareCookieHeader(token)}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/pub/a.txt", nil, cookieHdr); rec.Code != 200 || rec.Body.String() != "alpha" {
		t.Fatalf("viewer with share cookie: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/api/fs/file?bucket=main&path=/pub/a.txt", nil, nil); rec.Code == 200 {
		t.Fatalf("public API without share token/cookie should be denied: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/api/fs/file?bucket=main&path=/pub/a.txt", nil, cookieHdr); rec.Code != 200 || rec.Body.String() != "alpha" {
		t.Fatalf("content API with share cookie: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAppsSkillHTTPEndpoints(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity { return nil })

	for _, p := range []string{"/skills/stache-apps/SKILL.md", "/guides/apps"} {
		rec := doReq(srv, "GET", "stache.example.com", p, nil, nil)
		if rec.Code != 200 {
			t.Fatalf("GET %s: expected 200, got %d", p, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
			t.Fatalf("GET %s: expected text/markdown, got %q", p, ct)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "name: stache-apps") || !strings.Contains(body, "X-Stache-CSRF") {
			t.Fatalf("GET %s: missing expected skill content", p)
		}
		if !strings.Contains(body, "Raw file downloads") || !strings.Contains(body, "/api/fs/file?bucket=") {
			t.Fatalf("GET %s: missing raw file download guidance", p)
		}
	}

	rec := doReq(srv, "GET", "stache.example.com", "/llms.txt", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/skills/stache-apps/SKILL.md") || !strings.Contains(rec.Body.String(), "stache://guides/apps") {
		t.Fatalf("/llms.txt missing apps skill references: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{
		"This Stache server is stache.example.com (https://stache.example.com).",
		"## Authentication",
		"Device login requires a human approval click",
		"Immediately show the user verification_uri",
		"authorization_pending",
		"expired_token",
		"invalid_grant",
		"Codes expire after 10 minutes",
		"curl -sS https://stache.example.com/cli -o stache.mjs",
		"node stache.mjs login https://stache.example.com",
		"Worked upload example after device approval",
		"curl -sS -X PUT 'https://stache.example.com/api/fs/file?bucket=mdp&path=/playbook/README.md'",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("/llms.txt missing auth guidance %q: %s", want, rec.Body.String())
		}
	}
	if !strings.Contains(rec.Body.String(), "Raw file downloads") || !strings.Contains(rec.Body.String(), "/api/fs/file?bucket=") {
		t.Fatalf("/llms.txt missing raw file download guidance: %d %s", rec.Code, rec.Body.String())
	}
	for _, want := range []string{"/api/fs/tree", "/api/fs/sync", "stache clone", "stache login", "stache put", "/AgentFeedback/YYYY-MM-DD-[summary-of-issue].md"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("/llms.txt missing directory sync guidance %q: %s", want, rec.Body.String())
		}
	}
	rec = doReq(srv, "GET", "stache.example.com", "/", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `rel="alternate"`) || !strings.Contains(rec.Body.String(), `href="/llms.txt"`) || !strings.Contains(rec.Body.String(), "<noscript>") {
		t.Fatalf("shell HTML missing agent discovery link/noscript: %d %s", rec.Code, rec.Body.String())
	}
	// Anonymous API 401s include actionable recovery guidance and OAuth metadata.
	rec = doReq(srv, "GET", "stache.example.com", "/api/buckets", nil, nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "/api/device/start") || !strings.Contains(rec.Body.String(), "/mcp") || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "oauth-protected-resource") {
		t.Fatalf("401 missing recovery hint: %d %q %s", rec.Code, rec.Header().Get("WWW-Authenticate"), rec.Body.String())
	}
	for _, want := range []string{"Authentication requires human approval", "immediately show the user", "If no human can approve, stop and report"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("401 missing human-approval guidance %q: %s", want, rec.Body.String())
		}
	}
	rec = doReq(srv, "GET", "stache.example.com", "/cli", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("GET /cli: %d", rec.Code)
	}
	for _, want := range []string{"cloneRepo", "pullRepo", "pushRepo", "handleProfile", "profile mcp", "loginCommand", "/api/device/start", "readLegacyToken", "put <local-file>", "/api/fs/sync", "expected_revision", "/AgentFeedback/YYYY-MM-DD-[summary-of-issue].md", "https://stache.example.com"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("/cli missing %q", want)
		}
	}
}

func TestSingleFileShareViewerAPIAndWriteScope(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "view-file":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "view", ViewBucket: "main", ViewPath: "/private/report.md"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}
	viewFile := map[string]string{"X-Test-User": "view-file"}

	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md",
		[]byte("# Secret Report\n\nDetails **ok**.\n"), admin); rec.Code != 200 {
		t.Fatalf("put report: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/sibling.txt",
		[]byte("sibling secret"), admin); rec.Code != 200 {
		t.Fatalf("put sibling: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/sub/note.md",
		[]byte("# Sub Note\n"), admin); rec.Code != 200 {
		t.Fatalf("put sub note: %d %s", rec.Code, rec.Body.String())
	}

	// Share a single file by directory + file selector.
	rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/private","file":"report.md","slug":"file-report","public":true}`), admin)
	if rec.Code != 201 {
		t.Fatalf("create file share: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	fileToken := shareTokenFromResponse(t, body)
	fileShareURL := "/share/" + fileToken
	for _, want := range []string{`"file":"report.md"`, `"path":"/private/report.md"`, `"token":"` + fileToken + `"`, `"url":"` + fileShareURL + `"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("file share response missing %s: %s", want, body)
		}
	}
	memberWithToken := headersWithCookie(member, fileToken)

	// Open handoff for the file share points at the content origin file URL.
	rec = doReq(srv, "GET", "stache.example.com", "/api/open?next="+url.QueryEscape(fileShareURL), nil, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://staches.example.com"+fileShareURL {
		t.Fatalf("open file share: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// Public viewer renders only that file; raw download works; Folder action is hidden.
	rec = doReq(srv, "GET", "staches.example.com", fileShareURL, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `<h1 id="secret-report">`) || !strings.Contains(rec.Body.String(), "Secret Report</a></h1>") || !strings.Contains(rec.Body.String(), "Raw") {
		t.Fatalf("render shared file: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sibling secret") || strings.Contains(rec.Body.String(), ">Folder<") {
		t.Fatalf("single-file viewer leaked folder chrome or sibling: %s", rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/private/report.md?raw=1", fileToken), nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Secret Report") {
		t.Fatalf("raw shared file: %d %s", rec.Code, rec.Body.String())
	}

	// Sibling files and the directory listing stay inaccessible.
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/sibling.txt", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for sibling anonymous, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/sibling.txt", nil, member); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for sibling member, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/", nil, member); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for directory listing, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/?view=files", nil, member); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for view=files listing, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/sub/note.md", nil, member); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for nested sibling, got %d", rec.Code)
	}

	// Public share APIs require the share token (cookie or query) for non-admin callers.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md", nil, member); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without share token on public API, got %d %s", rec.Code, rec.Body.String())
	}
	// Path APIs enforce the same single-file boundary.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md", nil, memberWithToken); rec.Code != 200 || !strings.Contains(rec.Body.String(), "# Secret Report") {
		t.Fatalf("member raw target: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/private/sibling.txt", nil, memberWithToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member sibling API, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/private", nil, memberWithToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member directory list, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/access?bucket=main&path=/private/report.md", nil, memberWithToken)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canRead":true`) || !strings.Contains(rec.Body.String(), `"file":"report.md"`) {
		t.Fatalf("access target: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/access?bucket=main&path=/private/sibling.txt", nil, memberWithToken)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"canRead":false`) || !strings.Contains(rec.Body.String(), `"share":null`) {
		t.Fatalf("access sibling should be denied: %d %s", rec.Code, rec.Body.String())
	}

	// Content-origin view grants scoped to the file cannot escape to siblings.
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/report.md", nil, viewFile); rec.Code != 200 {
		t.Fatalf("view grant target: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/private/sibling.txt", nil, viewFile); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for view grant sibling, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md", nil, viewFile); rec.Code != 200 {
		t.Fatalf("view grant API target: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/private/sibling.txt", nil, viewFile); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for view grant sibling API, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/private", nil, viewFile); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for view grant directory list, got %d", rec.Code)
	}

	// Write access allows editing only the shared file; the share root cannot be deleted/moved.
	rec = doReq(srv, "PATCH", "stache.example.com", "/api/shares/file-report",
		[]byte(`{"access":{"public":true,"members":false,"emails":[],"roles":[],"write":true}}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"file":"report.md"`) {
		t.Fatalf("upgrade file share write: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md", []byte("# Updated\n"), memberWithToken); rec.Code != 200 {
		t.Fatalf("member write target: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/sibling.txt", []byte("hacked"), memberWithToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 writing sibling, got %d", rec.Code)
	}
	if rec := doReq(srv, "DELETE", "stache.example.com", "/api/fs?bucket=main&path=/private/report.md", nil, memberWithToken); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 deleting shared file target, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/shares?bucket=main", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"file":"report.md"`) {
		t.Fatalf("share list missing file share: %d %s", rec.Code, rec.Body.String())
	}
}

func TestShareFileByDirectPath(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/other/single.txt", []byte("single"), admin); rec.Code != 200 {
		t.Fatalf("put single: %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/other/single.txt","public":true}`), admin)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"file":"single.txt"`) {
		t.Fatalf("share direct file path: %d %s", rec.Code, rec.Body.String())
	}
	directToken := shareTokenFromResponse(t, rec.Body.String())
	if !strings.Contains(rec.Body.String(), `"url":"/share/`+directToken+`"`) {
		t.Fatalf("direct file share url missing token: %s", rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/other/single.txt", directToken), nil, nil)
	if rec.Code != 200 || rec.Body.String() != "single" {
		t.Fatalf("direct file share content: %d %q", rec.Code, rec.Body.String())
	}
}

func TestShareAutoSlugAndAdminOverride(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/slugdir/a.txt", []byte("a"), admin); rec.Code != 200 {
		t.Fatalf("put a.txt: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/slugdir/b.txt", []byte("b"), admin); rec.Code != 200 {
		t.Fatalf("put b.txt: %d %s", rec.Code, rec.Body.String())
	}

	rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/slugdir/a.txt","public":true}`), admin)
	if rec.Code != 201 {
		t.Fatalf("create auto-slug share: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Share struct {
			Slug string `json:"slug"`
		} `json:"share"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	slug := created.Share.Slug
	prefix := "main-slugdir-a-txt-"
	if !strings.HasPrefix(slug, prefix) || len(slug) != len(prefix)+12 {
		t.Fatalf("expected auto slug %s<12 base36>, got %q", prefix, slug)
	}
	for _, r := range slug[len(prefix):] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z')) {
			t.Fatalf("slug suffix not base36: %q", slug)
		}
	}

	// Re-POSTing the same path without slug updates in place and keeps the slug.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/slugdir/a.txt","title":"A"}`), admin)
	if rec.Code != 200 {
		t.Fatalf("update auto-slug share: %d %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Share struct {
			Slug string `json:"slug"`
		} `json:"share"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || updated.Share.Slug != slug {
		t.Fatalf("slug should stay %q, got %q err=%v", slug, updated.Share.Slug, err)
	}

	// Admins can override the slug via PATCH.
	rec = doReq(srv, "PATCH", "stache.example.com", "/api/shares/"+slug,
		[]byte(`{"slug":"custom-slug"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug":"custom-slug"`) {
		t.Fatalf("override slug: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/shares/custom-slug", nil, admin); rec.Code != 200 {
		t.Fatalf("new slug lookup: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/shares/"+slug, nil, admin); rec.Code != 404 {
		t.Fatalf("old slug should be gone, got %d", rec.Code)
	}

	// Duplicate override in the same bucket is rejected.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/slugdir/b.txt","slug":"custom-slug","public":true}`), admin)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "already_exists") {
		t.Fatalf("expected duplicate slug conflict, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestMarkdownExternalLinksOpenInNewTab(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}

	md := "# Digest\n\n[Tweet](https://x.com/example/status/123)\n\nhttps://github.com/1984vc/stache\n\n[Local](./other.md) and [Anchor](#digest)\n\n`https://code.example.com`\n"
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/daily/digest.md", []byte(md), admin); rec.Code != 200 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/daily/digest.md", nil, admin)
	if rec.Code != 200 {
		t.Fatalf("viewer get: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<a href="https://x.com/example/status/123" target="_blank" rel="noopener noreferrer">Tweet</a>`,
		`<a href="https://github.com/1984vc/stache" target="_blank" rel="noopener noreferrer">https://github.com/1984vc/stache</a>`,
		`<a href="./other.md">Local</a>`,
		`<a href="#digest">Anchor</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("rendered markdown missing %q in:\n%s", want, body)
		}
	}
	// /_assets/location.js also marks external links inside iframes.
	jsRec := doReq(srv, "GET", "staches.example.com", "/_assets/location.js", nil, nil)
	if jsRec.Code != 200 || !strings.Contains(jsRec.Body.String(), `a.target="_blank"`) {
		t.Fatalf("location.js missing external link target handling: %d", jsRec.Code)
	}
}
