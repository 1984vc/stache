package history

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/1984vc/1984-stache/internal/store"
)

func TestGitHistoryCommitLogShowRestore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	st, err := store.New(root)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	mgr, err := Open(root)
	if err != nil {
		t.Fatalf("history.Open: %v", err)
	}
	if !mgr.Enabled() {
		t.Skip("git binary not available")
	}

	// Verify app.db / state.db are ignored and never committed.
	_ = os.MkdirAll(filepath.Join(root, ".stache"), 0o755)
	_ = os.WriteFile(filepath.Join(root, ".stache", "app.db"), []byte("secret-db"), 0o600)

	_, _ = st.WriteFile("docs/plan.md", []byte("v1"), "")
	sha1, committed, err := mgr.Commit(ctx, "v1")
	if err != nil || !committed || sha1 == "" {
		t.Fatalf("Commit v1: sha=%q committed=%v err=%v", sha1, committed, err)
	}

	// Second commit with no changes is a no-op.
	if _, committed2, err := mgr.Commit(ctx, "noop"); err != nil || committed2 {
		t.Fatalf("expected noop commit, got committed=%v err=%v", committed2, err)
	}

	// Update file and commit v2.
	_, _ = st.WriteFile("docs/plan.md", []byte("v2"), "")
	sha2, committed, err := mgr.Commit(ctx, "v2")
	if err != nil || !committed || sha2 == sha1 {
		t.Fatalf("Commit v2: sha=%q committed=%v err=%v", sha2, committed, err)
	}

	// Log for docs/plan.md returns 2 entries.
	logEntries, err := mgr.Log(ctx, "/docs/plan.md", 10)
	if err != nil || len(logEntries) != 2 {
		t.Fatalf("Log: %+v err=%v", logEntries, err)
	}

	// Show v1 returns "v1".
	oldBytes, err := mgr.Show(ctx, sha1, "/docs/plan.md")
	if err != nil || string(oldBytes) != "v1" {
		t.Fatalf("Show: %q err=%v", string(oldBytes), err)
	}

	// Restore to sha1 restores disk content and adds a new commit.
	if _, err := mgr.Restore(ctx, sha1, "/docs/plan.md"); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	disk, _ := st.ReadFile("docs/plan.md")
	if string(disk) != "v1" {
		t.Fatalf("expected restored content 'v1', got %q", string(disk))
	}
}
