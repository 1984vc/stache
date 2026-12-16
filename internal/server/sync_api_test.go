package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func testSHA(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func decodeTree(t *testing.T, body []byte) struct {
	Bucket   string `json:"bucket"`
	Path     string `json:"path"`
	Revision string `json:"revision"`
	Files    []struct {
		Path   string `json:"path"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
} {
	t.Helper()
	var out struct {
		Bucket   string `json:"bucket"`
		Path     string `json:"path"`
		Revision string `json:"revision"`
		Files    []struct {
			Path   string `json:"path"`
			Size   int64  `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode tree: %v %s", err, body)
	}
	return out
}

func TestFSTreeAndSyncHTTP(t *testing.T) {
	srv := newTestServer(t, func(r *http.Request) *Identity {
		switch r.Header.Get("X-Test-User") {
		case "admin":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		case "member":
			return &Identity{Email: "member@1984.vc", Name: "Member", Via: "bearer"}
		case "readonly":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer", Scope: "read"}
		case "scoped":
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer", TokenBucket: "main", TokenPath: "/repo"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	member := map[string]string{"X-Test-User": "member"}
	readonly := map[string]string{"X-Test-User": "readonly"}
	scoped := map[string]string{"X-Test-User": "scoped"}

	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/common.md", []byte("# Common\n"), admin); rec.Code != 200 {
		t.Fatalf("seed common: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/sub/a.txt", []byte("alpha"), admin); rec.Code != 200 {
		t.Fatalf("seed a: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/secret/x.txt", []byte("secret"), admin); rec.Code != 200 {
		t.Fatalf("seed secret: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/private/report.md", []byte("# Report\n"), admin); rec.Code != 200 {
		t.Fatalf("seed report: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/repo","access":{"members":true,"write":false}}`), admin); rec.Code != 201 {
		t.Fatalf("share repo: %d %s", rec.Code, rec.Body.String())
	}

	// Tree manifest includes visible files and excludes .stache metadata.
	rec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/repo", nil, admin)
	if rec.Code != 200 {
		t.Fatalf("tree: %d %s", rec.Code, rec.Body.String())
	}
	tree := decodeTree(t, rec.Body.Bytes())
	if tree.Bucket != "main" || tree.Path != "/repo" || tree.Revision == "" || len(tree.Files) != 2 {
		t.Fatalf("unexpected tree: %+v", tree)
	}
	if tree.Files[0].Path != "/repo/common.md" || tree.Files[1].Path != "/repo/sub/a.txt" {
		t.Fatalf("unexpected tree files: %+v", tree.Files)
	}
	// File path and metadata path are rejected as tree roots.
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/repo/common.md", nil, admin); rec.Code != 400 || !strings.Contains(rec.Body.String(), "not_a_directory") {
		t.Fatalf("expected 400 for file tree root, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/repo/.stache", nil, admin); rec.Code != 400 {
		t.Fatalf("expected 400 for metadata tree root, got %d %s", rec.Code, rec.Body.String())
	}
	// Content origin exposes tree for share readers.
	if rec := doReq(srv, "GET", "staches.example.com", "/api/fs/tree?bucket=main&path=/repo", nil, member); rec.Code != 200 {
		t.Fatalf("member content tree: %d %s", rec.Code, rec.Body.String())
	}

	// Read-only share and read-only token cannot sync.
	simplePut := `{"bucket":"main","path":"/repo","expected_revision":"` + tree.Revision + `","changes":[{"op":"put","path":"/repo/new.txt","content":"new"}]}`
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(simplePut), member); rec.Code != 403 {
		t.Fatalf("read-only share sync should be 403, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/repo","access":{"members":true,"write":true}}`), admin); rec.Code != 200 {
		t.Fatalf("upgrade repo share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(simplePut), readonly); rec.Code != 403 {
		t.Fatalf("read-only token sync should be 403, got %d %s", rec.Code, rec.Body.String())
	}

	// Stale expected_revision rejects the whole batch with 409 before writing anything.
	conflictBody := `{"bucket":"main","path":"/repo","expected_revision":"stale-rev","changes":[{"op":"put","path":"/repo/valid.txt","content":"valid"}]}`
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(conflictBody), member)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"conflict"`) {
		t.Fatalf("expected 409 conflict, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/stat?bucket=main&path=/repo/valid.txt", nil, admin); rec.Code != 404 {
		t.Fatalf("conflicting sync leaked write: %d %s", rec.Code, rec.Body.String())
	}

	// Paths outside sync root, metadata paths, and root itself are forbidden.
	for _, body := range []string{
		`{"bucket":"main","path":"/repo","changes":[{"op":"put","path":"/secret/x.txt","content":"no"}]}`,
		`{"bucket":"main","path":"/repo","changes":[{"op":"put","path":"/repo/.stache/share.json","content":"{}"}]}`,
		`{"bucket":"main","path":"/repo","changes":[{"op":"delete","path":"/repo"}]}`,
	} {
		rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(body), member)
		if rec.Code != http.StatusForbidden && rec.Code != http.StatusBadRequest {
			t.Fatalf("expected forbidden/bad path for %s, got %d %s", body, rec.Code, rec.Body.String())
		}
	}

	// Member pushes an atomic batch with matching expected_revision.
	encoded := base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 255})
	syncBody := map[string]any{
		"bucket":            "main",
		"path":              "/repo",
		"expected_revision": tree.Revision,
		"message":           "sync from test",
		"changes": []map[string]any{
			{"op": "put", "path": "/repo/common.md", "content": "# Common v2\n", "sha256": testSHA("# Common v2\n")},
			{"op": "put", "path": "/repo/bin.dat", "encoding": "base64", "content": encoded},
			{"op": "delete", "path": "/repo/sub/a.txt"},
		},
	}
	raw, _ := json.Marshal(syncBody)
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sync", raw, member)
	if rec.Code != 200 {
		t.Fatalf("member sync: %d %s", rec.Code, rec.Body.String())
	}
	var syncResp struct {
		Path     string `json:"path"`
		Revision string `json:"revision"`
		Files    []struct {
			Path string `json:"path"`
		} `json:"files"`
		Applied struct {
			Written int `json:"written"`
			Deleted int `json:"deleted"`
		} `json:"applied"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatalf("decode sync response: %v %s", err, rec.Body.String())
	}
	if syncResp.Path != "/repo" || syncResp.Revision == tree.Revision ||
		syncResp.Applied.Written != 2 || syncResp.Applied.Deleted != 1 || len(syncResp.Files) != 2 {
		t.Fatalf("unexpected sync response: %+v", syncResp)
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/bin.dat", nil, admin); rec.Code != 200 || string(rec.Body.Bytes()) != string([]byte{0, 1, 2, 255}) {
		t.Fatalf("binary sync file mismatch: %d %q", rec.Code, rec.Body.Bytes())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/sub/a.txt", nil, admin); rec.Code != 404 {
		t.Fatalf("deleted file still present: %d", rec.Code)
	}

	// Pushing again with the old revision fails with 409 even for a different file.
	rec = doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(simplePut), member)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale revision for unrelated file, got %d %s", rec.Code, rec.Body.String())
	}

	// Scoped token works inside its prefix and fails outside it.
	scopedBody := `{"bucket":"main","path":"/repo","expected_revision":"` + syncResp.Revision + `","changes":[{"op":"put","path":"/repo/scoped.txt","content":"ok"}]}`
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(scopedBody), scoped); rec.Code != 200 {
		t.Fatalf("scoped sync: %d %s", rec.Code, rec.Body.String())
	}
	outsideBody := `{"bucket":"main","path":"/secret","changes":[{"op":"put","path":"/secret/scoped.txt","content":"no"}]}`
	if rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(outsideBody), scoped); rec.Code != 403 {
		t.Fatalf("scoped outside sync should be 403, got %d %s", rec.Code, rec.Body.String())
	}

	// Single-file share isolation.
	if rec := doReq(srv, "POST", "stache.example.com", "/api/shares",
		[]byte(`{"bucket":"main","path":"/private","file":"report.md","access":{"members":true}}`), admin); rec.Code != 201 {
		t.Fatalf("file share: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/private/report.md", nil, member); rec.Code != 400 {
		t.Fatalf("file share tree should be 400, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/private", nil, member); rec.Code != 403 {
		t.Fatalf("file share parent tree should be 403, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestFSSyncHistoryCommitMessage(t *testing.T) {
	srv := newHistoryTestServer(t, func(r *http.Request) *Identity {
		if r.Header.Get("X-Test-User") == "admin" {
			return &Identity{Email: "admin@1984.vc", Name: "Admin", Via: "bearer"}
		}
		return nil
	})
	admin := map[string]string{"X-Test-User": "admin"}
	if rec := doReq(srv, "PUT", "stache.example.com", "/api/fs/file?bucket=main&path=/repo/a.md", []byte("one"), admin); rec.Code != 200 {
		t.Fatalf("seed a: %d %s", rec.Code, rec.Body.String())
	}
	treeRec := doReq(srv, "GET", "stache.example.com", "/api/fs/tree?bucket=main&path=/repo", nil, admin)
	tree := decodeTree(t, treeRec.Body.Bytes())

	body := `{"bucket":"main","path":"/repo","expected_revision":"` + tree.Revision + `","message":"agent sync commit","changes":[{"op":"put","path":"/repo/b.md","content":"two"},{"op":"put","path":"/repo/a.md","content":"one-updated"}]}`
	rec := doReq(srv, "POST", "stache.example.com", "/api/fs/sync", []byte(body), admin)
	if rec.Code != 200 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"committed":true`) || !strings.Contains(rec.Body.String(), `"commit":`) {
		t.Fatalf("expected history commit in sync response: %s", rec.Body.String())
	}
	b := srv.buckets.Get("main")
	entries, err := b.History.Log(context.Background(), "/repo", 5)
	if err != nil {
		t.Fatalf("history log: %v", err)
	}
	if len(entries) == 0 || entries[0].Message != "agent sync commit" {
		t.Fatalf("history entries missing sync message: %+v", entries)
	}
}
