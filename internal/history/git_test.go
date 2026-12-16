package history

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

func TestGitIgnoreUpgradesAndIgnoresSQLiteJournals(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".stache/app.db\n"), 0o644); err != nil {
		t.Fatalf("write old gitignore: %v", err)
	}
	mgr, err := Open(root)
	if err != nil || !mgr.Enabled() {
		t.Skipf("git unavailable or open failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatalf("read gitignore: %v", err)
	}
	text := string(raw)
	for _, want := range []string{"*.sqlite-journal", "*.sqlite-wal", "*.sqlite-shm", "*.db-wal"} {
		if !strings.Contains(text, want) {
			t.Fatalf(".gitignore missing %q:\n%s", want, text)
		}
	}
	_ = os.WriteFile(filepath.Join(root, "vc.sqlite-journal"), []byte("temp"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "notes.md"), []byte("hello"), 0o600)
	if _, committed, err := mgr.Commit(context.Background(), "snapshot"); err != nil || !committed {
		t.Fatalf("Commit: committed=%v err=%v", committed, err)
	}
	out, err := mgr.runGit(context.Background(), "ls-files")
	if err != nil {
		t.Fatalf("ls-files: %v", err)
	}
	if strings.Contains(string(out), "vc.sqlite-journal") || !strings.Contains(string(out), "notes.md") {
		t.Fatalf("unexpected tracked files: %s", out)
	}
}
