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
	if !strings.Contains(html, `<div class="table-scroll"><table>`) {
		t.Fatalf("missing wrapped GFM table in html: %s", html)
	}
	if !strings.Contains(html, "width:max-content") || strings.Contains(html, "display:block;overflow-x:auto") {
		t.Fatalf("markdown table CSS should scroll without squeezing: %s", html)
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

func TestSingleFileShareIsolationMetadataAndMoves(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for path, body := range map[string]string{
		"team/q4/report.md":   "# Report\n",
		"team/q4/sibling.txt": "sibling secret",
		"team/q4/sub/plan.md": "# Plan\n",
	} {
		if _, err := s.WriteFile(path, []byte(body), ""); err != nil {
			t.Fatalf("WriteFile %s: %v", path, err)
		}
	}

	slug := "q4-report"
	pub := true
	sh, created, err := s.SharePath("team/q4/report.md", ShareInput{Slug: &slug, Public: &pub}, "alice@example.com")
	if err != nil || !created {
		t.Fatalf("SharePath file: created=%v err=%v", created, err)
	}
	if !sh.IsFile() || sh.File != "report.md" || sh.Path != "team/q4/report.md" || !sh.Access.Public {
		t.Fatalf("unexpected file share: %+v", sh)
	}
	raw, err := s.ReadFileAdmin("team/q4/.stache/share.json")
	if err != nil || !strings.Contains(string(raw), `"file": "report.md"`) {
		t.Fatalf("share.json missing file field: %s err=%v", string(raw), err)
	}

	// Reload from disk: the file share persists and only authorizes that exact file.
	s2, err := New(root)
	if err != nil {
		t.Fatalf("New reload: %v", err)
	}
	loaded := s2.ResolveShare(slug)
	if loaded == nil || loaded.Path != "team/q4/report.md" || loaded.File != "report.md" || !loaded.IsFile() {
		t.Fatalf("reloaded share: %+v", loaded)
	}
	if got := s2.ShareForPath("team/q4/report.md"); got == nil || got.Slug != slug {
		t.Fatalf("ShareForPath target: %+v", got)
	}
	for _, sibling := range []string{"team/q4", "team/q4/sibling.txt", "team/q4/sub", "team/q4/sub/plan.md"} {
		if got := s2.ShareForPath(sibling); got != nil {
			t.Fatalf("file share must not cover %s: %+v", sibling, got)
		}
	}

	// List and Stat mark the shared file (and not siblings).
	entries, err := s2.List("team/q4")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	marked := map[string]string{}
	for _, e := range entries {
		marked[e.Name] = e.Share
	}
	if marked["report.md"] != slug || marked["sibling.txt"] != "" || marked["sub"] != "" {
		t.Fatalf("unexpected list share markers: %+v", marked)
	}
	st, err := s2.Stat("team/q4/report.md")
	if err != nil || st.Share != slug {
		t.Fatalf("Stat shared file: %+v %v", st, err)
	}

	// Updating access keeps the single-file target.
	write := true
	updated, err := s2.UpdateShare(slug, ShareInput{Access: &Access{Public: true, Write: write, Emails: []string{}, Roles: []string{}}}, "alice@example.com")
	if err != nil || updated.Path != "team/q4/report.md" || updated.File != "report.md" || !updated.Access.Write {
		t.Fatalf("UpdateShare: %+v %v", updated, err)
	}

	// Another file share in the same directory and an overlapping directory share are rejected.
	otherSlug := "q4-sibling"
	if _, _, err := s2.SharePath("team/q4/sibling.txt", ShareInput{Slug: &otherSlug}, "alice@example.com"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare for sibling file in same dir, got %v", err)
	}
	if _, _, err := s2.ShareDirectory("team/q4", ShareInput{}, "alice@example.com"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare for containing directory, got %v", err)
	}
	if _, _, err := s2.SharePath("team", ShareInput{}, "alice@example.com"); !errors.Is(err, ErrNestedShare) {
		t.Fatalf("expected ErrNestedShare for ancestor directory, got %v", err)
	}

	// Renaming the shared file keeps the share attached to its new path.
	if err := s2.Move("team/q4/report.md", "team/q4/renamed.md"); err != nil {
		t.Fatalf("Move rename: %v", err)
	}
	moved := s2.ResolveShare(slug)
	if moved == nil || moved.Path != "team/q4/renamed.md" || moved.File != "renamed.md" {
		t.Fatalf("share after rename: %+v", moved)
	}
	if s2.ShareForPath("team/q4/report.md") != nil {
		t.Fatalf("old path should no longer be shared")
	}
	raw, _ = s2.ReadFileAdmin("team/q4/.stache/share.json")
	if !strings.Contains(string(raw), `"file": "renamed.md"`) || strings.Contains(string(raw), `"file": "report.md"`) {
		t.Fatalf("share.json not updated after rename: %s", string(raw))
	}

	// Moving the file to another directory moves its metadata beside it.
	if err := s2.Move("team/q4/renamed.md", "team/other/final.md"); err != nil {
		t.Fatalf("Move across dirs: %v", err)
	}
	final := s2.ResolveShare(slug)
	if final == nil || final.Path != "team/other/final.md" || final.File != "final.md" {
		t.Fatalf("share after cross-dir move: %+v", final)
	}
	if _, err := os.Stat(filepath.Join(root, "team/q4/.stache/share.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old metadata should be removed, got err=%v", err)
	}
	raw, err = s2.ReadFileAdmin("team/other/.stache/share.json")
	if err != nil || !strings.Contains(string(raw), `"file": "final.md"`) {
		t.Fatalf("new metadata missing: %s err=%v", string(raw), err)
	}

	// Deleting the target removes the share metadata and share.
	if err := s2.Delete("team/other/final.md", false); err != nil {
		t.Fatalf("Delete target: %v", err)
	}
	if s2.ResolveShare(slug) != nil {
		t.Fatalf("share should be gone after deleting target")
	}
	if _, err := os.Stat(filepath.Join(root, "team/other/.stache/share.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("share.json should be removed on target delete, got err=%v", err)
	}
}

func TestManualSingleFileShareJSONAndFileSelection(t *testing.T) {
	root := t.TempDir()
	for path, body := range map[string]string{
		"notes/a.md":   "# A\n",
		"notes/b.txt":  "B",
		"tools/run.sh": "#!/bin/sh\n",
		"tools/secret": "no",
	} {
		abs := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	shareJSON := `{
  "schemaVersion": 1,
  "slug": "manual-notes",
  "file": "a.md",
  "title": "Notes",
  "kind": "auto",
  "entry": "",
  "entryMode": "auto",
  "tags": [],
  "access": {"public": true, "members": false, "emails": [], "roles": []},
  "state": {"enabled": true, "maxBytes": 262144, "write": null},
  "csp": {"mode": "artifact", "scriptHashes": [], "connect": [], "images": []}
}
`
	if err := os.MkdirAll(filepath.Join(root, "notes/.stache"), 0o755); err != nil {
		t.Fatalf("mkdir .stache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes/.stache/share.json"), []byte(shareJSON), 0o644); err != nil {
		t.Fatalf("write share json: %v", err)
	}
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sh := s.ResolveShare("manual-notes")
	if sh == nil || !sh.IsFile() || sh.Path != "notes/a.md" || sh.File != "a.md" {
		t.Fatalf("manual share: %+v", sh)
	}
	if s.ShareForPath("notes/b.txt") != nil || s.ShareForPath("notes") != nil {
		t.Fatalf("manual share leaked sibling/dir")
	}

	// ShareInput.File selects a single file relative to a directory path.
	slug := "tools-run"
	file := "run.sh"
	pub := true
	createdShare, created, err := s.SharePath("tools", ShareInput{Slug: &slug, File: &file, Public: &pub}, "alice@example.com")
	if err != nil || !created || !createdShare.IsFile() || createdShare.Path != "tools/run.sh" || createdShare.File != "run.sh" {
		t.Fatalf("share file selection: share=%+v created=%v err=%v", createdShare, created, err)
	}
	if s.ShareForPath("tools/secret") != nil {
		t.Fatalf("selected file share leaked unselected sibling")
	}
}

func TestAutoShareSlugAndAdminOverride(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("docs/a.md", []byte("# A\n"), ""); err != nil {
		t.Fatalf("write docs: %v", err)
	}
	pub := true
	sh, created, err := s.SharePath("docs", ShareInput{Public: &pub}, "alice@example.com")
	if err != nil || !created {
		t.Fatalf("auto share: created=%v err=%v", created, err)
	}
	prefix := "docs-"
	if !strings.HasPrefix(sh.Slug, prefix) || len(sh.Slug) != len(prefix)+12 {
		t.Fatalf("expected docs-<12 base36>, got %q", sh.Slug)
	}
	for _, r := range sh.Slug[len(prefix):] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z')) {
			t.Fatalf("slug suffix is not base36: %q", sh.Slug)
		}
	}
	if !isBase36Token(sh.Token) {
		t.Fatalf("expected 12-char base36 share token, got %q", sh.Token)
	}
	originalToken := sh.Token

	// Re-sharing the same path without a slug updates in place and keeps the slug.
	same, created2, err := s.SharePath("docs", ShareInput{}, "alice@example.com")
	if err != nil || created2 || same.Slug != sh.Slug {
		t.Fatalf("re-share path should keep slug: created=%v slug=%q err=%v", created2, same.Slug, err)
	}

	// Admins can override the slug on update.
	custom := "my-docs"
	updated, err := s.UpdateShare(sh.Slug, ShareInput{Slug: &custom}, "alice@example.com")
	if err != nil || updated.Slug != custom || updated.Token != originalToken {
		t.Fatalf("override slug should preserve token: %+v %v", updated, err)
	}
	if s.ResolveShare(sh.Slug) != nil || s.ResolveShare(custom) == nil {
		t.Fatalf("old slug should resolve to nil and new slug should resolve")
	}

	// Re-sharing by path with an explicit new slug also renames it.
	renamed := "docs-custom"
	renamedShare, created3, err := s.SharePath("docs", ShareInput{Slug: &renamed}, "alice@example.com")
	if err != nil || created3 || renamedShare.Slug != renamed {
		t.Fatalf("rename via share path: created=%v share=%+v err=%v", created3, renamedShare, err)
	}
	if s.ResolveShare(custom) != nil || s.ResolveShare(renamed) == nil {
		t.Fatalf("rename via share path did not update slug index")
	}

	// Duplicate slug in the same bucket is rejected.
	if _, err := s.WriteFile("other/x.txt", []byte("x"), ""); err != nil {
		t.Fatalf("write other: %v", err)
	}
	dup := renamed
	if _, _, err := s.SharePath("other", ShareInput{Slug: &dup}, "alice@example.com"); !errors.Is(err, ErrExists) {
		t.Fatalf("expected ErrExists for duplicate slug, got %v", err)
	}
}

func TestDirectoryCaseCollisionRejected(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("Content/Substack/draft.md", []byte("hi"), ""); err != nil {
		t.Fatalf("seed Content: %v", err)
	}

	// Direct MkdirAll with different casing fails with ErrCaseCollision.
	err = s.MkdirAll("content")
	var cce *CaseCollisionError
	if !errors.Is(err, ErrCaseCollision) || !errors.As(err, &cce) || cce.Requested != "/content" || cce.Existing != "/Content" {
		t.Fatalf("expected CaseCollisionError for /content vs /Content, got %v", err)
	}

	// Nested auto-mkdir on WriteFile / WriteFileCAS also fails cleanly.
	_, err = s.WriteFile("Content/substack/new.md", []byte("nope"), "")
	if !errors.Is(err, ErrCaseCollision) || !errors.As(err, &cce) || cce.Requested != "/Content/substack" || cce.Existing != "/Content/Substack" {
		t.Fatalf("expected CaseCollisionError for nested /Content/substack, got %v", err)
	}
	_, err = s.WriteFileCAS("content/a.md", []byte("nope"), "", nil, false)
	if !errors.Is(err, ErrCaseCollision) {
		t.Fatalf("expected CaseCollisionError on WriteFileCAS, got %v", err)
	}

	// ApplySync also rejects case collision before mutating disk.
	_, rev, err := s.Tree("")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	_, err = s.ApplySync("", rev, []SyncChange{
		{Kind: "put", Path: "/content/sync.md", Data: []byte("nope")},
	})
	if !errors.Is(err, ErrCaseCollision) {
		t.Fatalf("expected CaseCollisionError on ApplySync, got %v", err)
	}

	// Exact matching casing continues to work.
	if _, err := s.WriteFile("Content/Substack/draft2.md", []byte("ok"), ""); err != nil {
		t.Fatalf("exact casing write should succeed: %v", err)
	}
}
