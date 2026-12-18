package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestViewerGatePagesForPrivateAndMissingTokenPaths(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	srv.cfg.DevMode = true
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/team/folder/a.md", []byte("# A\n"), admin); rec.Code != 200 {
		t.Fatalf("seed: %d", rec.Code)
	}
	recShare := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/team/folder","public":true}`), admin)
	if recShare.Code != 201 {
		t.Fatalf("share: %d %s", recShare.Code, recShare.Body.String())
	}

	// Navigating above a public share as an anonymous user gets a friendly
	// sign-in gate (401) on the content origin and /api/open, not a raw 404 or
	// an OAuth redirect inside the viewer iframe.
	for _, tc := range []struct {
		host string
		path string
	}{
		{"staches.example.com", "/s/main/team/"},
		{"stache.example.com", "/api/open?next=" + url.QueryEscape("/s/main/team/")},
	} {
		rec := doReq(srv, "GET", tc.host, tc.path, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s%s: expected 401 gate, got %d %s", tc.host, tc.path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Sign in to view this page") || !strings.Contains(body, "/auth/login?next=") || !strings.Contains(body, "Sign in to continue") {
			t.Fatalf("GET %s%s: missing sign-in gate content: %s", tc.host, tc.path, body)
		}
	}

	// Public shares without their token return a friendly 404 gate on the content origin.
	rec := doReq(srv, "GET", "staches.example.com", "/s/main/team/folder/", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("public without token: expected 404, got %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Private page") || !strings.Contains(rec.Body.String(), "Sign in to continue") {
		t.Fatalf("public without token: missing pretty gate: %s", rec.Body.String())
	}
}

func TestAdditiveOverlappingSharesAndExpand(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "outsider":
			return &Identity{Email: "outsider@example.com", Name: "Outsider", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}
	outsider := map[string]string{"X-Test-User": "outsider"}

	for path, body := range map[string]string{
		"/team/folder/report.md":   "# Report",
		"/team/folder/sibling.txt": "sibling secret",
		"/team/folder/sub/note.md": "note body",
	} {
		if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path="+path, []byte(body), admin); rec.Code != 200 {
			t.Fatalf("seed %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}

	// Share one file and also share its containing folder. Overlap is allowed.
	recFile := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/team/folder/report.md","slug":"file-report","public":true}`), admin)
	if recFile.Code != 201 {
		t.Fatalf("file share: %d %s", recFile.Code, recFile.Body.String())
	}
	fileToken := shareTokenFromResponse(t, recFile.Body.String())

	recFolder := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/team/folder","slug":"folder-team","access":{"public":false,"members":false,"emails":["*@1984.vc"],"roles":[]}}`), admin)
	if recFolder.Code != 201 {
		t.Fatalf("folder share inside existing file share: %d %s", recFolder.Code, recFolder.Body.String())
	}

	// File token still works and remains scoped to the file.
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/report.md?raw=1", fileToken), nil, nil); rec.Code != 200 || rec.Body.String() != "# Report" {
		t.Fatalf("file token target: %d %q", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/sibling.txt", fileToken), nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("file token should not grant anonymous sibling access: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/sibling.txt", fileToken), nil, outsider); rec.Code != http.StatusForbidden {
		t.Fatalf("file token should not grant outsider sibling access: %d %s", rec.Code, rec.Body.String())
	}
	// Public file share without its token stays hidden (404).
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/team/folder/report.md", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("public file without token should be 404: %d", rec.Code)
	}

	// Folder share grants matching signed-in members everything under it,
	// including the file that also has a public token share.
	for _, p := range []string{"/s/main/team/folder/report.md", "/s/main/team/folder/sibling.txt", "/s/main/team/folder/sub/note.md"} {
		if rec := doReq(srv, "GET", "staches.example.com", p, nil, member); rec.Code != 200 {
			t.Fatalf("member should read %s via folder share: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if rec := doReq(srv, "GET", "staches.example.com", "/s/main/team/folder/sibling.txt", nil, outsider); rec.Code != http.StatusForbidden {
		t.Fatalf("outsider sibling should be forbidden: %d", rec.Code)
	}

	// Add a public child share inside the restricted folder share.
	recChild := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/team/folder/sub/note.md","slug":"note-public","public":true}`), admin)
	if recChild.Code != 201 {
		t.Fatalf("public child share: %d %s", recChild.Code, recChild.Body.String())
	}
	childToken := shareTokenFromResponse(t, recChild.Body.String())
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/sub/note.md?raw=1", childToken), nil, nil); rec.Code != 200 || rec.Body.String() != "note body" {
		t.Fatalf("public child note: %d %q", rec.Code, rec.Body.String())
	}

	// Creating a second share on the same exact path requires new=true.
	recSame := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/team/folder","new":true,"access":{"public":false,"members":false,"emails":["outside@example.com"],"roles":[]}}`), admin)
	if recSame.Code != 201 {
		t.Fatalf("create additional share at same path: %d %s", recSame.Code, recSame.Body.String())
	}
	var sameResp struct {
		Share struct {
			Slug string `json:"slug"`
		} `json:"share"`
		Created bool `json:"created"`
	}
	if err := json.Unmarshal(recSame.Body.Bytes(), &sameResp); err != nil || !sameResp.Created || sameResp.Share.Slug == "" || sameResp.Share.Slug == "folder-team" {
		t.Fatalf("unexpected additional share: %+v err=%v body=%s", sameResp, err, recSame.Body.String())
	}

	// Expand the original single-file share to its containing folder, keeping
	// the slug, token, and old link valid while now granting the folder.
	recExpand := doReq(srv, "POST", "stache.example.com", "/api/shares/file-report/expand", nil, admin)
	if recExpand.Code != 200 {
		t.Fatalf("expand share: %d %s", recExpand.Code, recExpand.Body.String())
	}
	var expandResp struct {
		Share shareSummary `json:"share"`
	}
	if err := json.Unmarshal(recExpand.Body.Bytes(), &expandResp); err != nil {
		t.Fatalf("decode expand: %v", err)
	}
	if expandResp.Share.File != "" || expandResp.Share.Path != "/team/folder" || expandResp.Share.Token != fileToken || expandResp.Share.Slug != "file-report" {
		t.Fatalf("unexpected expanded share: %+v", expandResp.Share)
	}
	expandedPath := withShareToken("/s/main/team/folder/sibling.txt", fileToken)
	if rec := doReq(srv, "GET", "staches.example.com", expandedPath, nil, nil); rec.Code != 200 || rec.Body.String() != "sibling secret" {
		t.Fatalf("expanded share token should now grant sibling: %d %q", rec.Code, rec.Body.String())
	}

	// Global share listing across buckets and in-folder visibility for the UI.
	recList := doReq(srv, "GET", "stache.example.com", "/api/shares", nil, admin)
	if recList.Code != 200 {
		t.Fatalf("global shares list: %d %s", recList.Code, recList.Body.String())
	}
	var listResp struct {
		Shares []shareSummary `json:"shares"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	seen := map[string]bool{}
	for _, sh := range listResp.Shares {
		seen[sh.Slug] = true
		if sh.Bucket != "main" || sh.BucketTitle != "Main" {
			t.Fatalf("global list missing bucket metadata: %+v", sh)
		}
	}
	for _, slug := range []string{"file-report", "folder-team", "note-public", sameResp.Share.Slug} {
		if !seen[slug] {
			t.Fatalf("global list missing %s: %+v", slug, seen)
		}
	}
	recListFolder := doReq(srv, "GET", "stache.example.com", "/api/fs/list?bucket=main&path=/team", nil, admin)
	if recListFolder.Code != 200 {
		t.Fatalf("list /team: %d %s", recListFolder.Code, recListFolder.Body.String())
	}
	var folderResp struct {
		Entries []struct {
			Name      string `json:"name"`
			Shared    bool   `json:"shared"`
			HasShares bool   `json:"hasShares"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(recListFolder.Body.Bytes(), &folderResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	foundFolder := false
	for _, e := range folderResp.Entries {
		if e.Name == "folder" {
			foundFolder = true
			if !e.HasShares {
				t.Fatalf("expected /team/folder to report hasShares: %+v", e)
			}
		}
	}
	if !foundFolder {
		t.Fatalf("folder entry missing: %+v", folderResp.Entries)
	}

	// Removing a share only removes that grant; files and other shares remain.
	recRemove := doReq(srv, "DELETE", "stache.example.com", "/api/shares/note-public", nil, admin)
	if recRemove.Code != 200 {
		t.Fatalf("remove note share: %d %s", recRemove.Code, recRemove.Body.String())
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/sub/note.md", childToken), nil, member); rec.Code != 200 {
		t.Fatalf("member should still read note via folder share: %d", rec.Code)
	}
	if rec := doReq(srv, "GET", "staches.example.com", withShareToken("/s/main/team/folder/sub/note.md", childToken), nil, nil); rec.Code == 200 {
		t.Fatalf("removed public note token should no longer grant anonymous access")
	}
}
