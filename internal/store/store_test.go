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

func strPtr(s string) *string { return &s }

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

	// Additive grants: nested child and ancestor shares are allowed alongside it.
	childSlug := "q4-nested"
	if _, created, err := s.ShareDirectory("team/q4/nested", ShareInput{Slug: &childSlug}, "alice@example.com"); err != nil || !created {
		t.Fatalf("nested child share: created=%v err=%v", created, err)
	}
	ancestorSlug := "team-root"
	if _, created, err := s.ShareDirectory("team", ShareInput{Slug: &ancestorSlug}, "alice@example.com"); err != nil || !created {
		t.Fatalf("ancestor share: created=%v err=%v", created, err)
	}
	if got := s.ShareForPath("team/q4/nested/deep/x.md"); got == nil || got.Slug != childSlug {
		t.Fatalf("expected nearest nested share, got %+v", got)
	}
	if all := s.SharesForPath("team/q4/report.md"); len(all) < 2 {
		t.Fatalf("expected inherited shares, got %+v", all)
	}

	// Copy skips .stache so destination is not shared.
	if err := s.Copy("team/q4", "other/q4-copy", true); err != nil {
		t.Fatalf("Copy: %v", err)
	}
	if got := s.ShareAtPath("other/q4-copy"); got != nil {
		t.Fatalf("copied directory should not be shared, got %+v", got)
	}

	// Share other/place, then move team/q4 inside it: overlapping shares are allowed.
	otherSlug := "other-place"
	if _, _, err := s.ShareDirectory("other/place", ShareInput{Slug: &otherSlug}, "alice@example.com"); err != nil {
		t.Fatalf("ShareDirectory other/place: %v", err)
	}
	if err := s.Move("team/q4", "other/place/q4"); err != nil {
		t.Fatalf("Move into another share: %v", err)
	}
	if len(evicted) != 1 || evicted[0] != filepath.Join(root, "team", "q4") {
		t.Fatalf("expected evict hook for moved path, got %v", evicted)
	}
	moved := s.ResolveShare("q4-report")
	if moved == nil || moved.Path != "other/place/q4" {
		t.Fatalf("expected moved share at other/place/q4, got %+v", moved)
	}
	movedChild := s.ResolveShare(childSlug)
	if movedChild == nil || movedChild.Path != "other/place/q4/nested" {
		t.Fatalf("expected nested share to move with folder, got %+v", movedChild)
	}

	// Non-recursive delete fails on non-empty dir; recursive succeeds and cleans shares.
	if err := s.Delete("other/place/q4", false); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("expected ErrNotEmpty, got %v", err)
	}
	if err := s.Delete("other/place/q4", true); err != nil {
		t.Fatalf("Delete recursive: %v", err)
	}
	if s.ResolveShare("q4-report") != nil || s.ResolveShare(childSlug) != nil {
		t.Fatalf("nested shares should be gone after recursive delete")
	}
	if s.ResolveShare(otherSlug) == nil || s.ResolveShare(ancestorSlug) == nil {
		t.Fatalf("unrelated shares should survive delete")
	}
	if len(evicted) != 2 {
		t.Fatalf("expected second evict hook on delete, got %v", evicted)
	}
}

func TestExtractMarkdownPreview(t *testing.T) {
	src := "```md\n# Not a heading\n```\n\n## **Strix** Q4 [Report](https://example.com)\n\nFirst paragraph with `code` and **bold** text.\n\n![Chart](chart.png)\n"
	got := ExtractMarkdownPreview(src)
	if got.HeadingTitle != "Strix Q4 Report" {
		t.Fatalf("heading title = %q", got.HeadingTitle)
	}
	if got.Description != "First paragraph with code and bold text." {
		t.Fatalf("description = %q", got.Description)
	}
	if got.Image != "chart.png" {
		t.Fatalf("image = %q", got.Image)
	}

	front := "---\ntitle: Front Title\ndescription: Front description\nimage: hero.png\n---\n# Body Heading\n\nBody text.\n"
	frontGot := ExtractMarkdownPreview(front)
	if frontGot.FrontmatterTitle != "Front Title" || frontGot.Description != "Front description" || frontGot.Image != "hero.png" {
		t.Fatalf("frontmatter preview = %+v", frontGot)
	}
	if frontGot.HeadingTitle != "Body Heading" {
		t.Fatalf("body heading = %q", frontGot.HeadingTitle)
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

func TestRenderMarkdownHeadingAnchors(t *testing.T) {
	src := "# Getting Started\n\n## Details\n\n## Details\n\n### See [Docs](https://example.com)\n"
	html, err := RenderMarkdownHTML("guide.md", src)
	if err != nil {
		t.Fatalf("RenderMarkdownHTML: %v", err)
	}
	for _, want := range []string{
		`<h1 id="getting-started"><a class="heading-link" href="#getting-started"><span class="heading-hash" aria-hidden="true">#</span>Getting Started</a></h1>`,
		`<h2 id="details"><a class="heading-link" href="#details"><span class="heading-hash" aria-hidden="true">#</span>Details</a></h2>`,
		`<h2 id="details-1"><a class="heading-link" href="#details-1"><span class="heading-hash" aria-hidden="true">#</span>Details</a></h2>`,
		`<h3 id="see-docshttpsexamplecom"><a class="heading-anchor" href="#see-docshttpsexamplecom" aria-label="Link to this section">#</a>See <a href="https://example.com" target="_blank" rel="noopener noreferrer">Docs</a></h3>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("expected heading anchor %q in html:\n%s", want, html)
		}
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

	// Another file share in the same directory and overlapping directory shares are allowed.
	otherSlug := "q4-sibling"
	siblingShare, createdSibling, err := s2.SharePath("team/q4/sibling.txt", ShareInput{Slug: &otherSlug}, "alice@example.com")
	if err != nil || !createdSibling || siblingShare.Path != "team/q4/sibling.txt" || siblingShare.File != "sibling.txt" {
		t.Fatalf("sibling file share: %+v created=%v err=%v", siblingShare, createdSibling, err)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "team/q4/.stache/shares/q4-sibling.json")); err != nil || !strings.Contains(string(raw), `"file": "sibling.txt"`) {
		t.Fatalf("expected sibling share under .stache/shares/: %s err=%v", string(raw), err)
	}
	dirShare, createdDir, err := s2.ShareDirectory("team/q4", ShareInput{Slug: strPtr("q4-dir")}, "alice@example.com")
	if err != nil || !createdDir || dirShare.Path != "team/q4" || dirShare.IsFile() {
		t.Fatalf("containing directory share: %+v created=%v err=%v", dirShare, createdDir, err)
	}
	ancestorShare, createdAnc, err := s2.SharePath("team", ShareInput{Slug: strPtr("team-all")}, "alice@example.com")
	if err != nil || !createdAnc || ancestorShare.Path != "team" || ancestorShare.IsFile() {
		t.Fatalf("ancestor directory share: %+v created=%v err=%v", ancestorShare, createdAnc, err)
	}
	covering := s2.SharesForPath("team/q4/sibling.txt")
	foundSibling, foundDir, foundAncestor := false, false, false
	for _, sh := range covering {
		switch sh.Slug {
		case otherSlug:
			foundSibling = true
		case "q4-dir":
			foundDir = true
		case "team-all":
			foundAncestor = true
		}
	}
	if !foundSibling || !foundDir || !foundAncestor {
		t.Fatalf("expected file + containing + ancestor shares to cover sibling, got %+v", covering)
	}

	// Renaming the shared file keeps the share attached to its new path.
	if err := s2.Move("team/q4/report.md", "team/q4/renamed.md"); err != nil {
		t.Fatalf("Move rename: %v", err)
	}
	moved := s2.ResolveShare(slug)
	if moved == nil || moved.Path != "team/q4/renamed.md" || moved.File != "renamed.md" {
		t.Fatalf("share after rename: %+v", moved)
	}
	for _, sh := range s2.SharesForPath("team/q4/report.md") {
		if sh.Slug == slug {
			t.Fatalf("old path should no longer carry the moved file share: %+v", sh)
		}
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

func TestDeleteDirectoryCleansAncestorAnchoredFileShare(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("docs/sub/a.md", []byte("# A\n"), ""); err != nil {
		t.Fatalf("write: %v", err)
	}
	file := "sub/a.md"
	slug := "docs-a"
	sh, _, err := s.SharePath("docs", ShareInput{Slug: &slug, File: &file}, "alice@example.com")
	if err != nil || sh.Path != "docs/sub/a.md" || !sh.IsFile() {
		t.Fatalf("share via ancestor anchor: %+v err=%v", sh, err)
	}
	if err := s.Delete("docs/sub", true); err != nil {
		t.Fatalf("delete directory: %v", err)
	}
	if s.ResolveShare(slug) != nil {
		t.Fatalf("file share inside deleted directory should be gone")
	}
	if _, err := os.Stat(filepath.Join(root, "docs/.stache/share.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ancestor share metadata should be removed, got %v", err)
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
