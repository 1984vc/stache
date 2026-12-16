package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestJSAPI(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "admin-cookie":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "cookie"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		}
		return nil
	})
	adminHdr := map[string]string{"X-Test-User": "admin"}

	rec := doReq(srv, "POST", "stache.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"fs.write('/calc.txt','2+2'); console.log('done'); return 2+2;"}`), adminHdr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"result":4`) || !strings.Contains(rec.Body.String(), `"committed":true`) || !strings.Contains(rec.Body.String(), "done") {
		t.Fatalf("run_js: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/calc.txt", nil, adminHdr)
	if rec.Code != http.StatusOK || rec.Body.String() != "2+2" {
		t.Fatalf("expected written file, got %d %q", rec.Code, rec.Body.String())
	}

	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"fs.write('/dry.txt','x');","dry_run":true}`), adminHdr)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"dryRun":true`) {
		t.Fatalf("dry run: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/stat?bucket=main&path=/dry.txt", nil, adminHdr)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("dry run wrote file: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"fs.write('/x.txt','x');"}`), map[string]string{"X-Test-User": "member"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin run_js, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"fs.write('/x.txt','x');"}`), map[string]string{"X-Test-User": "admin-cookie"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF for cookie run_js, got %d", rec.Code)
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"fs.write('/x.txt','x');"}`), map[string]string{"X-Test-User": "admin-cookie", "X-Stache-CSRF": "1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie run_js with CSRF failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/js", []byte(`{"bucket":"main","code":"  "}`), adminHdr)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty code, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "staches.example.com", "/api/fs/js",
		[]byte(`{"bucket":"main","code":"return 1;"}`), adminHdr)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for run_js on content origin, got %d %s", rec.Code, rec.Body.String())
	}
}
