package search

import (
	"context"
	"testing"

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
}
