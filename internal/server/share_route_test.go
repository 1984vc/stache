package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/gitrepo"
)

func TestPublicShareCapabilityURLs(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}

	// Seed a secret sibling outside the share, plus a project folder with docs and an image.
	for path, body := range map[string]string{
		"/clients/secret.md":            "# Top Secret\n\nDo not leak.\n",
		"/clients/acme/index.md":        "# Acme Portal\n\nWelcome to [Setup](docs/setup.md).\n\n![Logo](assets/logo.png)\n",
		"/clients/acme/docs/setup.md":   "# Setup Guide\n\nStep 1: install.\n",
		"/clients/acme/assets/logo.png": "\x89PNG\r\n\x1a\n",
		"/notes/one-file.md":            "# Single File\n\nShared alone.\n",
		"/notes/sibling.md":             "# Private Sibling\n\nNot shared.\n",
		"/restricted/private-doc.md":    "# Restricted\n\nMembers only.\n",
	} {
		if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path="+path, []byte(body), admin); rec.Code != 200 {
			t.Fatalf("seed %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// Create a public folder share.
	recFolder := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/clients/acme","title":"Acme Portal","public":true}`), admin)
	if recFolder.Code != 201 {
		t.Fatalf("share folder: %d %s", recFolder.Code, recFolder.Body.String())
	}
	var folderRes struct {
		Share struct {
			Slug  string `json:"slug"`
			Token string `json:"token"`
			URL   string `json:"url"`
		} `json:"share"`
	}
	if err := json.Unmarshal(recFolder.Body.Bytes(), &folderRes); err != nil {
		t.Fatalf("decode folder share: %v", err)
	}
	code := folderRes.Share.Token
	wantURL := "/share/" + code + "/"
	if folderRes.Share.URL != wantURL {
		t.Fatalf("folder share url = %q, want %q", folderRes.Share.URL, wantURL)
	}

	// /share/<code> (no trailing slash) redirects to /share/<code>/ so relative links resolve cleanly.
	rec := doReq(srv, "GET", "staches.example.com", "/share/"+code, nil, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/share/"+code+"/" {
		t.Fatalf("trailing slash redirect: %d location=%q", rec.Code, rec.Header().Get("Location"))
	}

	// /share/<code>/ renders index.md without ?share= and without leaking internal bucket/parent path.
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("get share root: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "?share=") {
		t.Fatalf("capability viewer should not emit ?share= query params:\n%s", body)
	}
	if strings.Contains(body, "/s/main/clients/") {
		t.Fatalf("capability viewer leaked internal bucket/parent path:\n%s", body)
	}
	for _, want := range []string{
		"Acme Portal",
		`href="/share/` + code + `/index.md?raw=1"`,
		`href="/share/` + code + `/?view=files"`,
		`property="og:url" content="https://stache.example.com/share/` + code + `/index.md"`,
		`property="og:image" content="https://staches.example.com/share/` + code + `/assets/logo.png"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("share root HTML missing %q:\n%s", want, body)
		}
	}
	// Silently sets the HttpOnly share cookie so same-origin HTML app API calls work.
	if !strings.Contains(rec.Header().Get("Set-Cookie"), shareTokenCookieName(code)+"=1") {
		t.Fatalf("expected share cookie to be set, got Set-Cookie=%q", rec.Header().Get("Set-Cookie"))
	}

	// Subfile navigation works directly with zero cookies and zero ?share= params.
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/docs/setup.md", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("get subfile: %d %s", rec.Code, rec.Body.String())
	}
	subBody := rec.Body.String()
	if !strings.Contains(subBody, "Step 1: install.") {
		t.Fatalf("subfile missing content: %s", subBody)
	}
	if !strings.Contains(subBody, `href="/share/`+code+`/docs/?view=files"`) {
		t.Fatalf("subfile missing clean Folder action: %s", subBody)
	}

	// Directory listing (?view=files) at root has no parent link and no ?share= params.
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/?view=files", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("get root listing: %d %s", rec.Code, rec.Body.String())
	}
	listBody := rec.Body.String()
	if strings.Contains(listBody, `class="row up"`) {
		t.Fatalf("root share listing should not show parent '..' link")
	}
	if strings.Contains(listBody, "?share=") {
		t.Fatalf("listing should not contain ?share=: %s", listBody)
	}
	if !strings.Contains(listBody, `href="/share/`+code+`/docs/?view=files"`) {
		t.Fatalf("listing missing subdir link: %s", listBody)
	}

	// Subdirectory listing DOES show parent '..' link pointing back to /share/<code>/.
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/docs/?view=files", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `href="/share/`+code+`/?view=files"`) {
		t.Fatalf("subdir listing missing parent link: %d %s", rec.Code, rec.Body.String())
	}

	// Path traversal above share root is rejected (encoded .. hits handler -> 404;
	// literal .. is cleaned by ServeMux to /share/secret.md which also 404s).
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/%2e%2e/secret.md", nil, nil)
	if rec.Code != 404 {
		t.Fatalf("encoded traversal expected 404, got %d", rec.Code)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+code+"/../secret.md", nil, nil)
	if rec.Code == 200 || strings.Contains(rec.Body.String(), "Top Secret") {
		t.Fatalf("literal traversal leaked secret: %d %s", rec.Code, rec.Body.String())
	}

	// Split-origin shell route serves SPA + OG meta for /share/<code>/.
	rec = doReq(srv, "GET", "stache.example.com", "/share/"+code+"/", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `property="og:title" content="Acme Portal"`) {
		t.Fatalf("shell /share/ route missing OG meta: %d %s", rec.Code, rec.Body.String())
	}

	// Single-file public share serves only the shared file; siblings return 404.
	recFile := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/notes/one-file.md","public":true}`), admin)
	if recFile.Code != 201 {
		t.Fatalf("share file: %d %s", recFile.Code, recFile.Body.String())
	}
	var fileRes struct {
		Share struct {
			Token string `json:"token"`
			URL   string `json:"url"`
		} `json:"share"`
	}
	if err := json.Unmarshal(recFile.Body.Bytes(), &fileRes); err != nil {
		t.Fatalf("decode file share: %v", err)
	}
	if fileRes.Share.URL != "/share/"+fileRes.Share.Token {
		t.Fatalf("file share url = %q, want %q", fileRes.Share.URL, "/share/"+fileRes.Share.Token)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+fileRes.Share.Token, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Shared alone.") {
		t.Fatalf("get single-file share: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+fileRes.Share.Token+"/sibling.md", nil, nil)
	if rec.Code != 404 {
		t.Fatalf("sibling via single-file share expected 404, got %d", rec.Code)
	}

	// Restricted (non-public) share is NOT accessible via /share/<slug-or-token>.
	recRestr := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/restricted","access":{"members":true}}`), admin)
	if recRestr.Code != 201 {
		t.Fatalf("share restricted: %d %s", recRestr.Code, recRestr.Body.String())
	}
	var restrRes struct {
		Share struct {
			Slug string `json:"slug"`
			URL  string `json:"url"`
		} `json:"share"`
	}
	if err := json.Unmarshal(recRestr.Body.Bytes(), &restrRes); err != nil {
		t.Fatalf("decode restricted share: %v", err)
	}
	if restrRes.Share.URL != "/s/main/restricted/" {
		t.Fatalf("restricted share url = %q, want /s/main/restricted/", restrRes.Share.URL)
	}
	rec = doReq(srv, "GET", "staches.example.com", "/share/"+restrRes.Share.Slug+"/", nil, nil)
	if rec.Code != 404 {
		t.Fatalf("restricted share via /share/ expected 404, got %d", rec.Code)
	}

	// Unknown token returns 404 with no metadata.
	rec = doReq(srv, "GET", "staches.example.com", "/share/doesnotexist99/", nil, nil)
	if rec.Code != 404 {
		t.Fatalf("unknown share code expected 404, got %d", rec.Code)
	}
}

func TestPublicShareAnonymousReadOnlyGitClone(t *testing.T) {
	if !gitrepo.Available() {
		t.Skip("git binary not available")
	}

	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ShellHandler().ServeHTTP(w, r)
	}))
	defer ts.Close()

	admin := map[string]string{"X-Test-User": "admin"}

	// Create a folder with a Git repo at its root and a second nested Git repo.
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pubproj/README.md", []byte("# Public Repo\n"), admin); rec.Code != 200 {
		t.Fatalf("seed pubproj: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/git/init", []byte(`{"bucket":"main","path":"/pubproj"}`), admin); rec.Code != 200 {
		t.Fatalf("init pubproj git: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/pubproj/sub/hello.txt", []byte("nested repo\n"), admin); rec.Code != 200 {
		t.Fatalf("seed sub: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/git/init", []byte(`{"bucket":"main","path":"/pubproj/sub"}`), admin); rec.Code != 200 {
		t.Fatalf("init sub git: %d %s", rec.Code, rec.Body.String())
	}

	// Share /pubproj publicly.
	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/pubproj","public":true}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share pubproj: %d %s", recShare.Code, recShare.Body.String())
	}
	code := shareTokenFromResponse(t, recShare.Body.String())

	// Directory listing (?view=files) shows the anonymous read-only git clone command.
	recList := doReq(srv, "GET", "staches.example.com", "/share/"+code+"/?view=files", nil, nil)
	if recList.Code != 200 || !strings.Contains(recList.Body.String(), "git clone https://stache.example.com/share/"+code+".git") {
		t.Fatalf("expected git clone hint in listing, got %d:\n%s", recList.Code, recList.Body.String())
	}

	// Anonymous git clone of the share root works with ZERO credentials.
	work := t.TempDir()
	cloneDir := filepath.Join(work, "root-clone")
	cloneURL := ts.URL + "/share/" + code + ".git"
	cmd := exec.Command("git", "clone", cloneURL, cloneDir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("anonymous git clone failed: %v\n%s", err, string(out))
	}
	data, err := os.ReadFile(filepath.Join(cloneDir, "README.md"))
	if err != nil || string(data) != "# Public Repo\n" {
		t.Fatalf("cloned README.md = %q (err=%v)", string(data), err)
	}

	// Anonymous git clone of a nested Git repo inside the share also works.
	subCloneDir := filepath.Join(work, "sub-clone")
	subCloneURL := ts.URL + "/share/" + code + "/sub.git"
	cmd = exec.Command("git", "clone", subCloneURL, subCloneDir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("anonymous nested git clone failed: %v\n%s", err, string(out))
	}
	subData, err := os.ReadFile(filepath.Join(subCloneDir, "hello.txt"))
	if err != nil || string(subData) != "nested repo\n" {
		t.Fatalf("cloned sub/hello.txt = %q (err=%v)", string(subData), err)
	}

	// Anonymous push via /share/<code>.git is rejected (403).
	if err := os.WriteFile(filepath.Join(cloneDir, "README.md"), []byte("# Hacked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"config", "user.email", "anon@example.com"},
		{"config", "user.name", "Anon"},
		{"add", "-A"},
		{"commit", "-m", "try push"},
	} {
		c := exec.Command("git", append([]string{"-C", cloneDir}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	pushCmd := exec.Command("git", "-C", cloneDir, "push", "origin", "HEAD")
	pushCmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := pushCmd.CombinedOutput(); err == nil {
		t.Fatalf("expected anonymous push via /share/ to fail, succeeded:\n%s", string(out))
	}

	// Also verify HTTP status for git-receive-pack is explicitly 403.
	recPush := doReq(srv, "GET", "stache.example.com", "/share/"+code+".git/info/refs?service=git-receive-pack", nil, nil)
	if recPush.Code != http.StatusForbidden {
		t.Fatalf("receive-pack expected 403, got %d %s", recPush.Code, recPush.Body.String())
	}
}
