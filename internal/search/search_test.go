package search

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/store"
)

func TestGlobAndGrep(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	_, _ = st.WriteFile("docs/a.md", []byte("hello world\nneedle here\n"), "")
	_, _ = st.WriteFile("docs/sub/b.md", []byte("another NEEDLE\n"), "")
	_, _ = st.WriteFile("docs/sub/c.txt", []byte("needle txt\n"), "")
	_, _, _ = st.ShareDirectory("docs", store.ShareInput{}, "admin@1984.vc")

	files, err := Glob(st, "/", "**/*.md", 100)
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(files) != 2 || files[0] != "/docs/a.md" || files[1] != "/docs/sub/b.md" {
		t.Fatalf("unexpected glob matches: %+v", files)
	}

	matches, truncated, err := Grep(context.Background(), st, GrepOptions{
		Pattern:       "needle",
		BasePath:      "/docs",
		Include:       "*.md",
		CaseSensitive: false,
		Limit:         10,
	})
	if err != nil {
		t.Fatalf("Grep: %v", err)
	}
	if truncated || len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %+v (truncated=%v)", matches, truncated)
	}

	// Context lines + files_only.
	ctxMatches, _, err := Grep(context.Background(), st, GrepOptions{
		Pattern: "needle", BasePath: "/docs", Include: "*.md", CaseSensitive: true, Context: 1, Limit: 10,
	})
	if err != nil || len(ctxMatches) != 1 || len(ctxMatches[0].Before) != 1 || ctxMatches[0].Before[0] != "hello world" {
		t.Fatalf("expected 1 match with context before, got %+v err=%v", ctxMatches, err)
	}
	filesOnly, _, err := Grep(context.Background(), st, GrepOptions{
		Pattern: "needle", BasePath: "/docs", CaseSensitive: false, FilesOnly: true, Limit: 10,
	})
	if err != nil || len(filesOnly) != 3 {
		t.Fatalf("expected 3 unique files, got %+v err=%v", filesOnly, err)
	}
	for _, m := range filesOnly {
		if m.Line != 0 || m.Text != "" {
			t.Fatalf("files_only should omit line/text: %+v", m)
		}
	}

	// GlobWithOptions defaults to mtime descending with size & updatedAt metadata.
	older := time.Now().Add(-2 * time.Hour)
	newer := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(filepath.Join(st.Root(), "docs/a.md"), older, older)
	_ = os.Chtimes(filepath.Join(st.Root(), "docs/sub/b.md"), newer, newer)
	byMtime, trunc, err := GlobWithOptions(st, GlobOptions{BasePath: "/", Pattern: "**/*.md", Limit: 10})
	if err != nil || trunc || len(byMtime) != 2 {
		t.Fatalf("GlobWithOptions mtime: entries=%+v trunc=%v err=%v", byMtime, trunc, err)
	}
	if byMtime[0].Path != "/docs/sub/b.md" || byMtime[1].Path != "/docs/a.md" || byMtime[0].Size == 0 || byMtime[0].UpdatedAt == "" {
		t.Fatalf("expected newest-first with size/updatedAt, got %+v", byMtime)
	}

	// GlobWithOptions truncation.
	limited, trunc, err := GlobWithOptions(st, GlobOptions{BasePath: "/", Pattern: "**/*", Limit: 2})
	if err != nil || !trunc || len(limited) != 2 {
		t.Fatalf("expected truncated glob of 2, got len=%d trunc=%v err=%v", len(limited), trunc, err)
	}
}

func TestGrepCannotBypassHiddenExclusionsViaInclude(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	_, _ = st.WriteFile("docs/a.md", []byte("needle in docs\n"), "")
	if err := os.MkdirAll(filepath.Join(st.Root(), "docs", ".stache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Root(), "docs", ".stache", "share.json"), []byte("needle secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.Root(), "docs", ".env"), []byte("needle=secret"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, include := range []string{".stache/**", "**/.stache/share.json", ".env", "**/.env", "*.json"} {
		matches, _, err := Grep(context.Background(), st, GrepOptions{
			Pattern:  "needle",
			BasePath: "/",
			Include:  include,
			Literal:  true,
			Limit:    50,
		})
		if err != nil {
			t.Fatalf("Grep include %q: %v", include, err)
		}
		for _, m := range matches {
			if strings.Contains(m.Path, ".stache") || strings.HasSuffix(m.Path, ".env") {
				t.Fatalf("include %q leaked hidden path: %+v", include, m)
			}
		}
	}
}
