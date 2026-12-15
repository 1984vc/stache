package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/buckets"
)

func TestViewGrantScopeIsolation(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "view-admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "view", ViewBucket: "main", ViewPath: "/crm/vc"}
		case "view-member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "view", ViewBucket: "main", ViewPath: "/crm/vc"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	viewAdmin := map[string]string{"X-Test-User": "view-admin"}
	viewMember := map[string]string{"X-Test-User": "view-member"}

	if _, err := srv.buckets.Create(buckets.CreateInput{
		Slug: "other", Title: "Other", Admins: &buckets.Admins{Emails: []string{"admin@1984.vc"}},
	}, ""); err != nil {
		t.Fatalf("create other bucket: %v", err)
	}
	for _, p := range []struct{ path, body string }{
		{"/secret/private.md", "top secret"},
		{"/crm/vc/views/mark/index.html", "<!doctype html><html><body>custom view</body></html>"},
	} {
		if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path="+p.path, []byte(p.body), admin); rec.Code != 200 {
			t.Fatalf("seed %s: %d %s", p.path, rec.Code, rec.Body.String())
		}
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/vc/vc.sqlite","create":true,"sql":"CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('seed');"}`), admin); rec.Code != 200 {
		t.Fatalf("seed sqlite: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/crm/vc","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":["sales"]}}`), admin); rec.Code != 201 {
		t.Fatalf("share crm: %d %s", rec.Code, rec.Body.String())
	}

	// View cookie scoped to /crm/vc can query the SQLite DB and its subviews.
	rec := doReq(srv, "POST", "staches.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/vc/vc.sqlite","sql":"SELECT v FROM t"}`), viewAdmin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "seed") {
		t.Fatalf("scoped sqlite query: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/crm/vc/views/mark/", nil, viewAdmin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "custom view") {
		t.Fatalf("scoped custom view: %d %s", rec.Code, rec.Body.String())
	}
	// Admin view can write inside the share scope...
	rec = doReq(srv, "PUT", "staches.example.com", "/api/fs/file?bucket=main&path=/crm/vc/note.md",
		[]byte("# ok"), map[string]string{
			"X-Test-User": "view-admin", "Origin": "https://staches.example.com", "X-Stache-CSRF": "1",
		})
	if rec.Code != 200 {
		t.Fatalf("scoped admin write: %d %s", rec.Code, rec.Body.String())
	}
	// ...but cannot escape to siblings, other buckets, .stache metadata, or serve paths.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/secret/private.md", nil, viewAdmin); rec.Code != 403 {
		t.Fatalf("expected 403 for out-of-scope read, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/vc/.stache/share.json", nil, viewAdmin); rec.Code == 200 {
		t.Fatalf("view identity must not read .stache metadata: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"other","path":"/x.sqlite","create":true,"sql":"CREATE TABLE x(a)"}`), map[string]string{
			"X-Test-User": "view-admin", "Origin": "https://staches.example.com", "X-Stache-CSRF": "1",
		}); rec.Code != 403 {
		t.Fatalf("expected 403 for cross-bucket sqlite exec from view identity, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/access?bucket=main&path=/secret/private.md", nil, viewAdmin); rec.Code != 403 {
		t.Fatalf("expected 403 for out-of-scope access check, got %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/secret/private.md", nil, viewAdmin); rec.Code != 403 {
		t.Fatalf("expected 403 for out-of-scope viewer path, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/crm/vc", nil, viewAdmin); rec.Code != 200 || strings.Contains(rec.Body.String(), ".stache") {
		t.Fatalf("view list must not expose .stache: %d %s", rec.Code, rec.Body.String())
	}

	// Non-admin shared viewer can read/query within scope and cannot write;
	// share ACL emails/roles are redacted for non-admin callers.
	access := doReq(srv, "GET", "staches.example.com", "/api/access?bucket=main&path=/crm/vc/vc.sqlite", nil, viewMember)
	if access.Code != 200 || !strings.Contains(access.Body.String(), `"canRead":true`) || !strings.Contains(access.Body.String(), `"canWrite":false`) {
		t.Fatalf("view member access: %d %s", access.Code, access.Body.String())
	}
	if strings.Contains(access.Body.String(), "*@1984.vc") || strings.Contains(access.Body.String(), `"sales"`) {
		t.Fatalf("share ACL leaked to non-admin viewer: %s", access.Body.String())
	}
	if rec := doReq(srv, "POST", "staches.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/vc/vc.sqlite","sql":"SELECT v FROM t"}`), viewMember); rec.Code != 200 {
		t.Fatalf("view member scoped query: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "staches.example.com", "/api/fs/file?bucket=main&path=/crm/vc/note2.md",
		[]byte("no"), map[string]string{
			"X-Test-User": "view-member", "Origin": "https://staches.example.com", "X-Stache-CSRF": "1",
		}); rec.Code != 403 {
		t.Fatalf("expected 403 for read-only view member write, got %d", rec.Code)
	}
}

func TestStateAndCommentsRequireCSRFForCookieAuth(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin-bearer":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "admin-cookie":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "cookie"}
		}
		return nil
	})
	bearer := map[string]string{"X-Test-User": "admin-bearer"}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/dir",
		[]byte(`{"bucket":"main","path":"/pub"}`), bearer); rec.Code != 201 {
		t.Fatalf("mkdir pub: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/pub","slug":"pub","public":true}`), bearer); rec.Code != 201 {
		t.Fatalf("create share: %d %s", rec.Code, rec.Body.String())
	}

	// Missing CSRF header -> 403.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/stashes/pub/state",
		[]byte(`{"a":1}`), map[string]string{"X-Test-User": "admin-cookie"}); rec.Code != 403 {
		t.Fatalf("expected 403 for state PUT without CSRF, got %d", rec.Code)
	}
	// Foreign Origin -> 403 even with CSRF header.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/stashes/pub/state",
		[]byte(`{"a":1}`), map[string]string{
			"X-Test-User": "admin-cookie", "Origin": "https://staches.example.com", "X-Stache-CSRF": "1",
		}); rec.Code != 403 {
		t.Fatalf("expected 403 for cross-origin state PUT, got %d", rec.Code)
	}
	// Same-origin + CSRF -> 200.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/stashes/pub/state",
		[]byte(`{"a":1}`), map[string]string{
			"X-Test-User": "admin-cookie", "Origin": "https://stache.example.com", "X-Stache-CSRF": "1",
		}); rec.Code != 200 {
		t.Fatalf("state PUT with CSRF: %d %s", rec.Code, rec.Body.String())
	}
	// Comments require CSRF too.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/stashes/pub/comments",
		[]byte(`{"file":"index.md","body":"hi"}`), map[string]string{"X-Test-User": "admin-cookie"}); rec.Code != 403 {
		t.Fatalf("expected 403 for comment create without CSRF, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/stashes/pub/comments",
		[]byte(`{"file":"index.md","body":"hi"}`), map[string]string{
			"X-Test-User": "admin-cookie", "Origin": "https://stache.example.com", "X-Stache-CSRF": "1",
		}); rec.Code != 201 {
		t.Fatalf("comment create with CSRF: %d %s", rec.Code, rec.Body.String())
	}
}
