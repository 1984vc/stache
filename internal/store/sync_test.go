package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func shaFor(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func TestTreeSkipsHiddenAndSymlinks(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("repo/a.md", []byte("# A\n"), ""); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if _, err := s.WriteFile("repo/sub/b.txt", []byte("b"), ""); err != nil {
		t.Fatalf("write b: %v", err)
	}
	// Hidden metadata and protected files must not appear in sync trees.
	if err := os.WriteFile(filepath.Join(root, "repo", ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "repo", ".stache"), 0o755); err != nil {
		t.Fatalf("mkdir .stache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "repo", ".stache", "share.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write share.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "repo", ".env"), []byte("SECRET=1"), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "repo", "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	files, rev, err := s.Tree("repo")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	if rev == "" {
		t.Fatalf("expected non-empty revision")
	}
	if len(files) != 2 || files[0].Path != "/repo/a.md" || files[1].Path != "/repo/sub/b.txt" {
		t.Fatalf("unexpected files: %+v", files)
	}
	if files[0].SHA256 != shaFor("# A\n") || files[1].SHA256 != shaFor("b") {
		t.Fatalf("bad hashes: %+v", files)
	}
	if _, _, err := s.Tree("repo/a.md"); !errors.Is(err, ErrBadRequest) {
		t.Fatalf("Tree(file) err = %v, want ErrBadRequest", err)
	}
}

func TestApplySyncRevisionAndBatch(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("repo/a.md", []byte("v1"), ""); err != nil {
		t.Fatalf("seed a: %v", err)
	}
	if _, err := s.WriteFile("repo/sub/b.txt", []byte("bye"), ""); err != nil {
		t.Fatalf("seed b: %v", err)
	}
	_, baseRev, err := s.Tree("repo")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}

	// A stale expected_revision rejects the entire batch before writing anything.
	_, err = s.ApplySync("repo", "wrong-revision", []SyncChange{
		{Kind: "put", Path: "repo/new.txt", Data: []byte("new")},
		{Kind: "delete", Path: "repo/sub/b.txt"},
	})
	var ce *ConflictError
	if !errors.As(err, &ce) || ce.Actual != baseRev {
		t.Fatalf("expected ConflictError with actual=%s, got %v", baseRev, err)
	}
	if s.Exists("repo/new.txt") || !s.Exists("repo/sub/b.txt") {
		t.Fatalf("conflicting batch partially applied")
	}

	// Matching expected_revision applies puts and deletes and returns the new revision.
	res, err := s.ApplySync("repo", baseRev, []SyncChange{
		{Kind: "put", Path: "repo/a.md", Data: []byte("v2")},
		{Kind: "put", Path: "repo/nested/new.txt", Data: []byte("created")},
		{Kind: "delete", Path: "repo/sub/b.txt"},
	})
	if err != nil {
		t.Fatalf("ApplySync: %v", err)
	}
	if len(res.Writes) != 2 || len(res.Deletes) != 1 || res.Revision == "" || res.Revision == baseRev {
		t.Fatalf("unexpected result: %+v", res)
	}
	if data, _ := s.ReadFile("repo/a.md"); string(data) != "v2" {
		t.Fatalf("a.md = %q", data)
	}
	if data, _ := s.ReadFile("repo/nested/new.txt"); string(data) != "created" {
		t.Fatalf("new.txt = %q", data)
	}
	if s.Exists("repo/sub/b.txt") || s.Exists("repo/sub") {
		t.Fatalf("expected repo/sub/b.txt and empty parent repo/sub to be removed")
	}

	// Reusing the old baseRev now fails with ConflictError.
	if _, err := s.ApplySync("repo", baseRev, []SyncChange{{Kind: "put", Path: "repo/x.txt", Data: []byte("x")}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision err = %v, want ErrConflict", err)
	}
}
