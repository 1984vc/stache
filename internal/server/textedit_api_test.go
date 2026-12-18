package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestFSReadEditGlobCaseCollisionAndHistoryDiff(t *testing.T) {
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
	rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/Docs/plan.md", []byte(doc), admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"url":"https://stache.example.com/main/Docs/plan.md"`) {
		t.Fatalf("seed doc: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/Docs/img.bin", []byte{0x00, 0x01, 0x02, 0x03}, admin); rec.Code != 200 {
		t.Fatalf("seed bin: %d %s", rec.Code, rec.Body.String())
	}

	// Share /Docs so responses also include shareUrl.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares", []byte(`{"bucket":"main","path":"/Docs","public":true}`), admin); rec.Code != 201 {
		t.Fatalf("share Docs: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/fs/read with line_numbers=1 + canonical url + shareUrl.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/read?bucket=main&path=/Docs/plan.md&line_numbers=1&outline=1", nil, admin)
	if rec.Code != 200 {
		t.Fatalf("fs/read: %d %s", rec.Code, rec.Body.String())
	}
	var readResp struct {
		URL        string `json:"url"`
		ShareURL   string `json:"shareUrl"`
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
	if readResp.SHA256 == "" || readResp.URL != "https://stache.example.com/main/Docs/plan.md" || !strings.HasPrefix(readResp.ShareURL, "https://stache.example.com/s/main/Docs/plan.md?share=") || !strings.Contains(readResp.Content, "3: ## Tasks") || len(readResp.Headings) != 3 {
		t.Fatalf("unexpected read response: %+v", readResp)
	}

	// Binary guard on /api/fs/read and /api/fs/edit.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/read?bucket=main&path=/Docs/img.bin", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"binary":true`) {
		t.Fatalf("expected binary guard on read: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/Docs/img.bin","old_text":"a","new_text":"b"}`), admin)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"binary_file"`) {
		t.Fatalf("expected binary rejection on edit: %d %s", rec.Code, rec.Body.String())
	}

	// Read-only token and unauthorized user cannot call POST /api/fs/edit.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/Docs/plan.md","old_text":"first item","new_text":"ONE"}`), ro); rec.Code != http.StatusForbidden {
		t.Fatalf("read-only edit should be 403, got %d", rec.Code)
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/edit",
		[]byte(`{"bucket":"main","path":"/Docs/plan.md","old_text":"first item","new_text":"ONE"}`), member); rec.Code != http.StatusForbidden {
		t.Fatalf("member edit should be 403, got %d", rec.Code)
	}

	// Commit multi-hunk edit with CAS.
	commitBody := []byte(`{"bucket":"main","path":"/Docs/plan.md","expected_sha256":"` + readResp.SHA256 + `","edits":[{"old_text":"- first item","new_text":"- [x] first item"},{"old_text":"hello world","new_text":"hello stache"}]}`)
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit", commitBody, admin)
	if rec.Code != 200 {
		t.Fatalf("commit edit: %d %s", rec.Code, rec.Body.String())
	}
	var editResp struct {
		URL      string `json:"url"`
		ShareURL string `json:"shareUrl"`
		SHA256   string `json:"sha256"`
		Applied  int    `json:"applied"`
		Diff     string `json:"diff"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &editResp); err != nil {
		t.Fatalf("decode edit: %v", err)
	}
	if editResp.Applied != 2 || editResp.SHA256 == readResp.SHA256 || editResp.URL != "https://stache.example.com/main/Docs/plan.md" || !strings.HasPrefix(editResp.ShareURL, "https://stache.example.com/s/main/Docs/plan.md?share=") || !strings.Contains(editResp.Diff, "+- [x] first item") {
		t.Fatalf("unexpected edit resp: %+v", editResp)
	}

	// Stale expected_sha256 returns 409 conflict.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/edit", commitBody, admin)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale sha should 409, got %d %s", rec.Code, rec.Body.String())
	}

	// Case-collision guardrail returns 409 case_collision on PUT, mkdir, and sync.
	rec = doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/docs/other.md", []byte("hi"), admin)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"case_collision"`) || !strings.Contains(rec.Body.String(), `"/Docs"`) {
		t.Fatalf("expected 409 case_collision on PUT: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/dir", []byte(`{"bucket":"main","path":"/docs"}`), admin)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"case_collision"`) {
		t.Fatalf("expected 409 case_collision on mkdir: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/fs/glob returns files with metadata + url; GET /api/search supports context.
	rec = doReq(srv, "GET", "stache.example.com", "/api/fs/glob?bucket=main&pattern=**/*.md", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"files":[`) || !strings.Contains(rec.Body.String(), `"/Docs/plan.md"`) || !strings.Contains(rec.Body.String(), `"updatedAt"`) || !strings.Contains(rec.Body.String(), `"url":"https://stache.example.com/main/Docs/plan.md"`) {
		t.Fatalf("fs/glob: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(srv, "GET", "stache.example.com", "/api/search?bucket=main&q=stache&context=1", nil, admin)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"before"`) {
		t.Fatalf("search context: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/history/diff when git history is enabled on bucket.
	b := srv.buckets.Get("main")
	if b.History != nil && b.History.Enabled() {
		v1, _, err := b.History.Commit(context.Background(), "v1")
		if err != nil {
			t.Fatalf("commit v1: %v", err)
		}
		if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/edit", []byte(`{"bucket":"main","path":"/Docs/plan.md","old_text":"hello stache","new_text":"hello history"}`), admin); rec.Code != 200 {
			t.Fatalf("edit v2: %d %s", rec.Code, rec.Body.String())
		}
		rec = doReq(srv, "GET", "stache.example.com", "/api/history/diff?bucket=main&path=/Docs/plan.md&from_sha="+v1, nil, admin)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "+hello history") || !strings.Contains(rec.Body.String(), `"toSha":"working"`) {
			t.Fatalf("history diff: %d %s", rec.Code, rec.Body.String())
		}
		rec = doReq(srv, "GET", "stache.example.com", "/api/history/diff?bucket=main&path=/Docs/img.bin&from_sha="+v1, nil, admin)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"binary_file"`) {
			t.Fatalf("binary history diff should fail: %d %s", rec.Code, rec.Body.String())
		}
	}
}
