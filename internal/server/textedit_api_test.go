package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestFSReadEditGlobAndSearchContext(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "admin-ro":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Scope: "read", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		default:
			return nil
		}
	})
	admin := map[string]string{"X-Test-User": "admin"}
	ro := map[string]string{"X-Test-User": "admin-ro"}
	member := map[string]string{"X-Test-User": "member"}

	doc := "# Project\n\n## Tasks\n- first item\n- second item\n\n## Notes\nhello world\n"
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/plan.md", []byte(doc), admin); rec.Code != 200 {
		t.Fatalf("seed doc: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/img.bin", []byte{0x00, 0x01, 0x02, 0x03}, admin); rec.Code != 200 {
		t.Fatalf("seed bin: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/fs/read with line_numbers + outline.
	rec := doReq(srv, "GET", "stache.example.com", "/api/fs/read?bucket=main&path=/docs/plan.md&line_numbers=1&outline=1", nil, admin)
	if rec.Code != 200 {
		t.Fatalf("fs/read: %d %s", rec.Code, rec.Body.String())
	}
	var readResp struct {
		SHA256     string `json:"sha256"`
		TotalLines int    `json:"totalLines"`
		Content    string `json:"content"`
		Headings   []struct {
			Line  int    `json:"line"`
			Level int    `json:"level"`
			Text  string `json:"text"`
		} `json:"headings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &readResp); err != nil {
		t.Fatalf("decode read: %v", err)
	}
	if readResp.SHA256 == "" || !strings.Contains(readResp.Content, "3: ## Tasks") || len(readResp.Headings) != 3 {
		t.Fatalf("unexpected read response: %+v", readResp)
	}

	// Binary guard on /api/fs/read and /api/fs/edit.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/read?bucket=main&path=/docs/img.bin", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"binary":true`) {
		t.Fatalf("expected binary guard on read: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/docs/img.bin","old_text":"a","new_text":"b"}`), admin)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"binary_file"`) {
		t.Fatalf("expected binary rejection on edit: %d %s", rec.Code, rec.Body.String())
	}

	// Read-only token and unauthorized user cannot call POST /api/fs/edit.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/docs/plan.md","old_text":"first item","new_text":"ONE"}`), ro); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only edit should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/docs/plan.md","old_text":"first item","new_text":"ONE"}`), member); rec.Code != http.StatusForbidden {
		t.Fatalf("member edit should be 403, got %d", rec.Code)
	}

	// Dry-run multi-hunk edit returns diff without modifying the file.
	dryBody := []byte(`{"bucket":"main","path":"/docs/plan.md","expected_sha256":"` + readResp.SHA256 + `","dry_run":true,"edits":[{"old_text":"- first item","new_text":"- [x] first item"},{"insert":"after_heading","heading":"Tasks","new_text":"- third item"}]}`)
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit", dryBody, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"dryRun":true`) || !strings.Contains(rec.Body.String(), `+- third item`) {
		t.Fatalf("dry-run edit: %d %s", rec.Code, rec.Body.String())
	}

	// Commit the multi-hunk edit.
	commitBody := []byte(`{"bucket":"main","path":"/docs/plan.md","expected_sha256":"` + readResp.SHA256 + `","edits":[{"old_text":"- first item","new_text":"- [x] first item"},{"insert":"after_heading","heading":"Tasks","new_text":"- third item"}]}`)
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit", commitBody, admin)
	if rec.Code != 200 {
		t.Fatalf("commit edit: %d %s", rec.Code, rec.Body.String())
	}
	var editResp struct {
		SHA256  string `json:"sha256"`
		Applied int    `json:"applied"`
		Diff    string `json:"diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &editResp); err != nil {
		t.Fatalf("decode edit: %v", err)
	}
	if editResp.Applied != 2 || editResp.SHA256 == readResp.SHA256 || !strings.Contains(editResp.Diff, "+- [x] first item") {
		t.Fatalf("unexpected edit resp: %+v", editResp)
	}

	// Stale expected_sha256 returns 409 conflict.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit", commitBody, admin)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale sha should 409, got %d %s", rec.Code, rec.Body.String())
	}

	// Line-range edit without expected_sha256 is rejected (400), succeeds with current sha.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/docs/plan.md","start_line":1,"end_line":1,"new_text":"# Updated Project"}`), admin)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("line-range without sha should 400, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/docs/plan.md","expected_sha256":"`+editResp.SHA256+`","start_line":1,"end_line":1,"new_text":"# Updated Project"}`), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "+# Updated Project") {
		t.Fatalf("line-range with sha failed: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/fs/glob + GET /api/search with context.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/glob?bucket=main&pattern=**/*.md&sort=mtime", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"/docs/plan.md"`) {
		t.Fatalf("fs/glob: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/search?bucket=main&q=third+item&context=1", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"after"`) {
		t.Fatalf("search context: %d %s", rec.Code, rec.Body.String())
	}
}
