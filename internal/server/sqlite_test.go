package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestSQLiteAPIAndAdminMetadataFS(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	adminHdr := map[string]string{"X-Test-User": "admin"}

	// Create SQLite DB via API.
	rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/contacts.sqlite","sql":"CREATE TABLE contacts (id INTEGER PRIMARY KEY, name TEXT, email TEXT)","create":true}`), adminHdr)
	if rec.Code != 200 {
		t.Fatalf("sqlite create: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.SHA256 == "" {
		t.Fatalf("create response: %s %v", rec.Body.String(), err)
	}

	// Insert with params + CAS.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/contacts.sqlite","sql":"INSERT INTO contacts (name, email) VALUES (?, ?)","params":["Ada","ada@example.com"],"expected_sha256":"`+created.SHA256+`"}`), adminHdr)
	if rec.Code != 200 {
		t.Fatalf("sqlite insert: %d %s", rec.Code, rec.Body.String())
	}
	// Stale CAS -> 409.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/crm/contacts.sqlite","sql":"DELETE FROM contacts","expected_sha256":"`+created.SHA256+`"}`), adminHdr)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stale CAS, got %d %s", rec.Code, rec.Body.String())
	}
	// Read-only query.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/contacts.sqlite","sql":"SELECT name, email FROM contacts"}`), adminHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ada@example.com") {
		t.Fatalf("sqlite query: %d %s", rec.Code, rec.Body.String())
	}
	// Query endpoint cannot write.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sqlite/query",
		[]byte(`{"bucket":"main","path":"/crm/contacts.sqlite","sql":"DELETE FROM contacts"}`), adminHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for write through query, got %d %s", rec.Code, rec.Body.String())
	}
	// Cookie mutation needs CSRF (sqlite exec).
	cookieSrv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin-cookie" {
			return &Identity{Email: "admin@1984.vc", Via: "cookie"}
		}
		return nil
	})
	rec = doReq(cookieSrv, "POST", "stache.example.com", "/api/fs/sqlite/exec",
		[]byte(`{"bucket":"main","path":"/x.sqlite","sql":"CREATE TABLE t(a)","create":true}`), map[string]string{"X-Test-User": "admin-cookie"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF for cookie sqlite exec, got %d", rec.Code)
	}

	// Share /crm, then admin sees .stache/share.json via filesystem API.
	rec = doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/crm","slug":"crm","title":"CRM","access":{"public":true,"emails":["ada@example.com"],"roles":["sales"]}}`), adminHdr)
	if rec.Code != 201 {
		t.Fatalf("share /crm: %d %s", rec.Code, rec.Body.String())
	}
	crmToken := shareTokenFromResponse(t, rec.Body.String())
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/crm", nil, adminHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `".stache"`) {
		t.Fatalf("admin list should include .stache: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/.stache/share.json", nil, adminHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"slug": "crm"`) || !strings.Contains(rec.Body.String(), `"ada@example.com"`) || !strings.Contains(rec.Body.String(), `"sales"`) {
		t.Fatalf("admin read share.json: %d %s", rec.Code, rec.Body.String())
	}
	// Metadata is read-only through the FS API.
	rec = doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/crm/.stache/share.json", []byte(`{}`), adminHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 writing .stache via FS API, got %d %s", rec.Code, rec.Body.String())
	}
	// Public content cannot read metadata or sqlite file renders as download content type.
	rec = doReq(srv, "GET", "staches.example.com", "/s/main/crm/.stache/share.json", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for public .stache, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/crm/contacts.sqlite", crmToken), nil, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/vnd.sqlite3" {
		t.Fatalf("public sqlite file: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}
