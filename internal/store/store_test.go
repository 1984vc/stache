package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanPath(t *testing.T) {
	cases := []struct {
		raw       string
		allowRoot bool
		want      string
		wantErr   bool
	}{
		{"", true, "", false},
		{"/", true, "", false},
		{"", false, "", true},
		{"/", false, "", true},
		{"/a/b/c/", false, "a/b/c", false},
		{"a/b", false, "a/b", false},
		{"a/../b", false, "", true},
		{"./a", false, "", true},
		{".stache", false, "", true},
		{"foo/.stache/share.json", false, "", true},
		{".env", false, "", true},
		{"sub/.git/config", false, "", true},
		{"a\\b", false, "", true},
		{"a\x00b", false, "", true},
	}
	for _, tc := range cases {
		got, err := CleanPath(tc.raw, tc.allowRoot)
		if tc.wantErr {
			if err == nil {
				t.Errorf("CleanPath(%q, %v) = %q, want error", tc.raw, tc.allowRoot, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("CleanPath(%q, %v) unexpected error: %v", tc.raw, tc.allowRoot, err)
			continue
		}
		if got != tc.want {
			t.Errorf("CleanPath(%q, %v) = %q, want %q", tc.raw, tc.allowRoot, got, tc.want)
		}
	}
}

func TestFilesystemCRUDAndNoSiblingHTML(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := s.MkdirAll("docs/sub"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	st, err := s.WriteFile("docs/readme.md", []byte("# Hello\n\nWorld\n"), "")
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if st.Type != "file" || st.Size != 15 || st.SHA256 == "" {
		t.Fatalf("unexpected stat: %+v", st)
	}

	// Verify markdown is rendered on the fly and no sibling .html is written to disk.
	if _, err := os.Stat(filepath.Join(root, "docs", "readme.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no sibling readme.html on disk, got err=%v", err)
	}

	entries, err := s.List("docs")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "sub" || entries[0].Type != "dir" || entries[1].Name != "readme.md" {
		t.Fatalf("unexpected entries: %+v", entries)
	}

	data, err := s.ReadFile("docs/readme.md")
	if err != nil || string(data) != "# Hello\n\nWorld\n" {
		t.Fatalf("ReadFile: %q, %v", string(data), err)
	}

	// Symlinks must be rejected.
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "docs", "evil")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if _, err := s.ReadFile("docs/evil"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("expected ErrInvalidPath for symlink, got %v", err)
	}
	entries, err = s.List("docs")
	if err != nil {
		t.Fatalf("List with symlink: %v", err)
	}
	for _, e := range entries {
		if e.Name == "evil" {
			t.Fatalf("symlink should be hidden from List")
		}
	}
}

func TestSharesAndMoveDeleteInvariants(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var evicted []string
	s.SetEvictHook(func(absPrefix string) {
		evicted = append(evicted, absPrefix)
	})

	if _, err := s.WriteFile("team/q4/report.md", []byte("# Q4"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := s.MkdirAll("team/q4/nested"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := s.MkdirAll("other/place"); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	slug := "q4-report"
	pub := true
	sh, created, err := s.ShareDirectory("team/q4", ShareInput{Slug: &slug, Public: &pub}, "alice@example.com")
	if err != nil || !created {
		t.Fatalf("ShareDirectory: created=%v err=%v", created, err)
	}
	if sh.Slug != "q4-report" || sh.Path != "team/q4" || !sh.Access.Public {
		t.Fatalf("unexpected share: %+v", sh)
	}

	// .stache must be hidden from List.
	entries, err := s.List("team/q4")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.Name == ".stache" {
			t.Fatalf(".stache must not appear in List")
		}
	}

	// Nested share (child or ancestor) must be rejected.
	if _, _, err := s.ShareDirectory("team/q4/nested", ShareInput{}, "alice@example.com"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare for child, got %v", err)
	}
	if _, _, err := s.ShareDirectory("team", ShareInput{}, "alice@example.com"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare for ancestor, got %v", err)
	}

	// Copy skips .stache so destination is not shared.
	if err := s.Copy("team/q4", "other/q4-copy", true); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if got := s.ShareAtPath("other/q4-copy"); got != nil {
		t.Fatalf("copied directory should not be shared, got %+v", got)
	}

	// Share other/place, then verify Move rejects moving team/q4 inside other/place.
	otherSlug := "other-place"
	if _, _, err := s.ShareDirectory("other/place", ShareInput{Slug: &otherSlug}, "alice@example.com"); err != nil {
		t.Fatalf("ShareDirectory other/place: %v", err)
	}
	if err := s.Move("team/q4", "other/place/q4"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare when moving into another share, got %v", err)
	}

	// Moving team/q4 to team/q4-final carries the share and invokes evict hook.
	if err := s.Move("team/q4", "team/q4-final"); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if len(evicted) != 1 || evicted[0] != filepath.Join(root, "team", "q4") {
		t.Fatalf("expected evict hook for moved path, got %v", evicted)
	}
	moved := s.ResolveShare("q4-report")
	if moved == nil || moved.Path != "team/q4-final" {
		t.Fatalf("expected moved share at team/q4-final, got %+v", moved)
	}

	// Non-recursive delete fails on non-empty dir; recursive succeeds and cleans share.
	if err := s.Delete("team/q4-final", false); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("expected ErrNotEmpty, got %v", err)
	}
	if err := s.Delete("team/q4-final", true); err != nil {
		t.Fatalf("Delete recursive: %v", err)
	}
	if s.ResolveShare("q4-report") != nil {
		t.Fatalf("share should be gone after recursive delete")
	}
	if len(evicted) != 2 {
		t.Fatalf("expected second evict hook on delete, got %v", evicted)
	}
}

func TestRenderMarkdownHTML(t *testing.T) {
	src := "---\ntitle: \"Quarterly Plan\"\n---\n# Heading\n\n| A | B |\n| - | - |\n| 1 | 2 |\n"
	html, err := RenderMarkdownHTML("plan.md", src)
	if err != nil {
		t.Fatalf("RenderMarkdownHTML: %v", err)
	}
	if !strings.Contains(html, "<title>Quarterly Plan</title>") {
		t.Fatalf("missing frontmatter title in html: %s", html)
	}
	if !strings.Contains(html, "<table>") {
		t.Fatalf("missing GFM table in html: %s", html)
	}
}

func TestAdminMetadataAccess(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("team/q4/index.md", []byte("# Q4\n"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	slug := "q4"
	pub := false
	if _, _, err := s.ShareDirectory("team/q4", ShareInput{Slug: &slug, Public: &pub}, "alice@example.com"); err != nil {
		t.Fatalf("ShareDirectory: %v", err)
	}

	// Default listing (public/general) hides .stache.
	entries, err := s.List("team/q4")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, e := range entries {
		if e.Name == ".stache" {
			t.Fatalf("List must hide .stache")
		}
	}

	// Admin listing exposes .stache and its files.
	entries, err = s.ListAdmin("team/q4")
	if err != nil {
		t.Fatalf("ListAdmin: %v", err)
	}
	foundMeta := false
	for _, e := range entries {
		if e.Name == ".stache" {
			foundMeta = true
		}
		if e.Name == ".git" || e.Name == ".gitignore" {
			t.Fatalf("ListAdmin must still hide %s", e.Name)
		}
	}
	if !foundMeta {
		t.Fatalf("ListAdmin should expose .stache")
	}
	metaEntries, err := s.ListAdmin("team/q4/.stache")
	if err != nil || len(metaEntries) == 0 || metaEntries[0].Name != "share.json" {
		t.Fatalf("ListAdmin .stache: %+v %v", metaEntries, err)
	}
	raw, err := s.ReadFileAdmin("team/q4/.stache/share.json")
	if err != nil || !strings.Contains(string(raw), `"slug": "q4"`) || !strings.Contains(string(raw), `"access"`) {
		t.Fatalf("ReadFileAdmin share.json: %q %v", string(raw), err)
	}
	st, err := s.StatAdmin("team/q4/.stache/share.json")
	if err != nil || st.SHA256 == "" {
		t.Fatalf("StatAdmin share.json: %+v %v", st, err)
	}

	// Non-admin read and all writes to metadata stay blocked.
	if _, err := s.ReadFile("team/q4/.stache/share.json"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("expected ReadFile to reject .stache, got %v", err)
	}
	if _, err := s.WriteFile("team/q4/.stache/share.json", []byte("{}"), ""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("expected WriteFile to reject .stache, got %v", err)
	}
}

func TestCopyAndMoveAutoCreateParentDirs(t *testing.T) {
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New a: %v", err)
	}
	b, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New b: %v", err)
	}

	if _, err := a.WriteFile("src/note.md", []byte("hello"), ""); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	// Copy into a nested folder that does not exist yet.
	if err := a.Copy("src/note.md", "new/nested/dir/note.md", false); err != nil {
		t.Fatalf("Copy auto-mkdir: %v", err)
	}
	got, err := a.ReadFile("new/nested/dir/note.md")
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadFile copied: %q %v", string(got), err)
	}

	// Move into a nested folder that does not exist yet.
	if err := a.Move("new/nested/dir/note.md", "moved/deep/note.md"); err != nil {
		t.Fatalf("Move auto-mkdir: %v", err)
	}
	if a.Exists("new/nested/dir/note.md") || !a.Exists("moved/deep/note.md") {
		t.Fatalf("Move did not relocate file")
	}

	// Destination parent that is a regular file returns ErrExists.
	if err := a.Copy("src/note.md", "moved/deep/note.md/child.md", false); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists when parent is a file, got %v", err)
	}

	// Cross-bucket CopyFromStore and MoveFromStore auto-create parents, including same relative path.
	if err := b.CopyFromStore(a, "src/note.md", "cross/sub/note.md", false); err != nil {
		t.Fatalf("CopyFromStore auto-mkdir: %v", err)
	}
	if !b.Exists("cross/sub/note.md") {
		t.Fatalf("expected cross/sub/note.md in bucket b")
	}
	if err := b.MoveFromStore(a, "src/note.md", "src/note.md"); err != nil {
		t.Fatalf("MoveFromStore same rel path: %v", err)
	}
	if a.Exists("src/note.md") || !b.Exists("src/note.md") {
		t.Fatalf("MoveFromStore same rel path did not move file across buckets")
	}
}
