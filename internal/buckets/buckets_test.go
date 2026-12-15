package buckets

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/1984vc/1984-stache/internal/store"
)

func TestBucketsPersistenceAdminsAndIndependentGit(t *testing.T) {
	root := t.TempDir()
	_, hasGit := exec.LookPath("git")
	m, err := New(root, hasGit == nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	team, err := m.Create(CreateInput{
		Slug:   "team",
		Title:  "Team",
		Admins: &Admins{Emails: []string{"*@1984.vc"}, Roles: []string{"staff"}},
	}, "")
	if err != nil {
		t.Fatalf("create team: %v", err)
	}
	mdp, err := m.Create(CreateInput{
		Slug:   "mdp",
		Title:  "MDP",
		Admins: &Admins{Emails: []string{"mdp@1984.vc"}},
	}, "")
	if err != nil {
		t.Fatalf("create mdp: %v", err)
	}

	if !team.IsAdmin("someone@1984.vc", nil) {
		t.Fatalf("team glob admin should match")
	}
	if !mdp.IsAdmin("mdp@1984.vc", nil) {
		t.Fatalf("mdp admin should match")
	}
	if mdp.IsAdmin("someone@1984.vc", nil) {
		t.Fatalf("team admin should not administer mdp")
	}
	if !team.IsAdmin("outside@example.com", []string{"staff"}) {
		t.Fatalf("team role admin should match")
	}
	if team.IsAdmin("", nil) {
		t.Fatalf("empty identity must not be admin")
	}

	// Metadata persists in the bucket's own .stache directory and reloads.
	raw, err := os.ReadFile(filepath.Join(root, "team", ".stache", "bucket.json"))
	if err != nil || len(raw) == 0 {
		t.Fatalf("bucket.json: %v %s", err, raw)
	}
	m2, err := New(root, false)
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	if b := m2.Get("team"); b == nil || b.Title != "Team" || !b.IsAdmin("x@1984.vc", nil) {
		t.Fatalf("reloaded team bucket: %+v", b)
	}
	if got := len(m2.AdminBuckets("mdp@1984.vc", nil)); got != 2 {
		t.Fatalf("mdp admin buckets = %d, want 2 (team glob + mdp)", got)
	}
	if got := len(m2.AdminBuckets("someone@1984.vc", nil)); got != 1 {
		t.Fatalf("team-only admin buckets = %d, want 1", got)
	}
	updated, err := m2.Update("mdp", UpdateInput{Title: ptr("MDP Team"), Admins: &Admins{Emails: []string{"mdp@1984.vc", "ops@1984.vc"}}})
	if err != nil {
		t.Fatalf("update mdp: %v", err)
	}
	if updated.Title != "MDP Team" || !updated.IsAdmin("ops@1984.vc", nil) {
		t.Fatalf("updated bucket: %+v", updated)
	}
	if _, err := m2.Update("mdp", UpdateInput{Admins: &Admins{}}); err == nil {
		t.Fatalf("expected error for empty admin list")
	}

	if hasGit != nil {
		return
	}
	// Each bucket is its own git repository.
	if _, err := team.Store.WriteFile("notes/a.md", []byte("# A\n"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, _, err := team.History.Commit(context.Background(), "team change"); err != nil {
		t.Fatalf("team commit: %v", err)
	}
	teamLog, err := team.History.Log(context.Background(), "", 10)
	if err != nil || len(teamLog) != 1 {
		t.Fatalf("team log: %+v %v", teamLog, err)
	}
	mdpLog, err := mdp.History.Log(context.Background(), "", 10)
	if err != nil || len(mdpLog) != 0 {
		t.Fatalf("mdp log should be independent and empty: %+v %v", mdpLog, err)
	}
	if _, err := os.Stat(filepath.Join(root, "team", ".git")); err != nil {
		t.Fatalf("team .git missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "mdp", ".git")); err != nil {
		t.Fatalf("mdp .git missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		t.Fatalf("root must not be a git repo: %v", err)
	}
}

func TestCrossBucketStoreCopyAndMove(t *testing.T) {
	m, err := New(t.TempDir(), false)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a, _ := m.Create(CreateInput{Slug: "a", Admins: &Admins{Emails: []string{"x@example.com"}}}, "")
	b, _ := m.Create(CreateInput{Slug: "b", Admins: &Admins{Emails: []string{"x@example.com"}}}, "")
	if err := a.Store.MkdirAll("dir"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := a.Store.WriteFile("dir/file.txt", []byte("hello"), ""); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, _, err := a.Store.ShareDirectory("dir", store.ShareInput{Slug: ptr("shared")}, "x@example.com"); err != nil {
		t.Fatalf("share: %v", err)
	}
	if err := b.Store.MkdirAll("dest"); err != nil {
		t.Fatalf("mkdir b: %v", err)
	}
	// Cross-bucket copy skips .stache metadata.
	if err := b.Store.CopyFromStore(a.Store, "dir", "dest/copied", true); err != nil {
		t.Fatalf("CopyFromStore: %v", err)
	}
	raw, err := b.Store.ReadFile("dest/copied/file.txt")
	if err != nil || string(raw) != "hello" {
		t.Fatalf("copied file: %q %v", raw, err)
	}
	if other := b.Store.ShareAtPath("dest/copied"); other != nil {
		t.Fatalf("copied directory must not be shared")
	}
	// Cross-bucket move preserves share metadata and state.
	if err := b.Store.MkdirAll("moved"); err != nil {
		t.Fatalf("mkdir moved: %v", err)
	}
	if err := b.Store.MoveFromStore(a.Store, "dir", "moved/dir"); err != nil {
		t.Fatalf("MoveFromStore: %v", err)
	}
	if a.Store.Exists("dir") {
		t.Fatalf("source still exists")
	}
	sh := b.Store.ShareAtPath("moved/dir")
	if sh == nil || sh.Slug != "shared" {
		t.Fatalf("moved share = %+v", sh)
	}
	if raw, err := b.Store.ReadFile("moved/dir/file.txt"); err != nil || string(raw) != "hello" {
		t.Fatalf("moved file: %q %v", raw, err)
	}
}

func ptr[T any](v T) *T { return &v }
