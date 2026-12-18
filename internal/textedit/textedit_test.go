package textedit

import (
	"strings"
	"testing"
)

func TestReadWindowLineNumbersPaginationAutoOutlineAndBinary(t *testing.T) {
	md := "# Title\n\nIntro\n\n```md\n# Not a heading\n```\n\n## Section A\nBody A\n## Section B\nBody B\n"

	// Small Markdown file omits auto-outline when not truncated.
	small := ReadWindow([]byte(md), ReadOptions{LineNumbers: true, AutoOutline: true})
	if small.Binary {
		t.Fatalf("expected text, got binary")
	}
	if small.TotalLines != 13 || small.Offset != 1 || small.EndLine != 13 || small.Truncated {
		t.Fatalf("unexpected window: %+v", small)
	}
	if !strings.HasPrefix(small.Content, "1: # Title\n2: \n3: Intro") {
		t.Fatalf("unexpected numbered content: %q", small.Content)
	}
	if len(small.Headings) != 0 {
		t.Fatalf("expected no auto headings on short non-truncated file, got %+v", small.Headings)
	}

	// Offset + Limit paging triggers AutoOutline because result is truncated.
	paged := ReadWindow([]byte(md), ReadOptions{Offset: 9, Limit: 3, LineNumbers: true, AutoOutline: true})
	if paged.Offset != 9 || paged.EndLine != 11 || !paged.Truncated || paged.NextOffset != 12 {
		t.Fatalf("unexpected paged result: %+v", paged)
	}
	if !strings.Contains(paged.Content, "9: ## Section A") || strings.Contains(paged.Content, "Body B") {
		t.Fatalf("unexpected paged content: %q", paged.Content)
	}
	if len(paged.Headings) != 3 || paged.Headings[0].Text != "Title" || paged.Headings[1].Text != "Section A" || paged.Headings[2].Line != 11 {
		t.Fatalf("expected auto headings when truncated, got %+v", paged.Headings)
	}

	// Markdown >150 lines triggers AutoOutline even when not truncated.
	longMD := "# Long\n" + strings.Repeat("body line\n", 160) + "## Tail\nend\n"
	longRes := ReadWindow([]byte(longMD), ReadOptions{LineNumbers: true, AutoOutline: true})
	if longRes.Truncated || len(longRes.Headings) != 2 || longRes.Headings[1].Text != "Tail" {
		t.Fatalf("expected auto headings on >150-line markdown: trunc=%v headings=%+v", longRes.Truncated, longRes.Headings)
	}

	// Binary detection.
	bin := ReadWindow([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, ReadOptions{LineNumbers: true})
	if !bin.Binary || bin.Content != "" || bin.SHA256 == "" {
		t.Fatalf("expected binary guard, got %+v", bin)
	}
}

func TestApplyEditsMultiHunkFallbacksAndDiff(t *testing.T) {
	orig := "# Notes\r\n\r\nIt\u2019s a \u201cgreat\u201d day   \r\nSecond line\r\nThird line\r\n"

	// Multi-hunk: typographic quote + trailing whitespace + CRLF preserved.
	res, err := ApplyEdits(orig, []Edit{
		{OldText: `It's a "great" day`, NewText: "It's an awesome day"},
		{OldText: "Second line\nThird line", NewText: "Line 2\nLine 3"},
	})
	if err != nil {
		t.Fatalf("ApplyEdits: %v", err)
	}
	if res.Applied != 2 || res.Replacements != 2 {
		t.Fatalf("unexpected counts: %+v", res)
	}
	if !strings.Contains(res.Content, "It's an awesome day   \r\nLine 2\r\nLine 3\r\n") {
		t.Fatalf("unexpected content: %q", res.Content)
	}

	// Ambiguous match returns line numbers.
	_, err = ApplyEdits("alpha\nbeta\nalpha\n", []Edit{{OldText: "alpha", NewText: "gamma"}})
	ee, ok := IsEditError(err)
	if !ok || ee.Code != "ambiguous" || len(ee.Lines) != 2 || ee.Lines[0] != 1 || ee.Lines[1] != 3 {
		t.Fatalf("expected ambiguous error with lines 1,3, got %v", err)
	}

	// ReplaceAll updates every match.
	all, err := ApplyEdits("alpha\nbeta\nalpha\n", []Edit{{OldText: "alpha", NewText: "gamma", ReplaceAll: true}})
	if err != nil || all.Replacements != 2 || all.Content != "gamma\nbeta\ngamma\n" {
		t.Fatalf("replace_all: err=%v res=%+v", err, all)
	}

	// Line-prefix hint when agent mistakenly passes read_file line prefixes.
	_, err = ApplyEdits("hello world\n", []Edit{{OldText: "1: hello world", NewText: "bye"}})
	ee, ok = IsEditError(err)
	if !ok || ee.Code != "not_found" || !strings.Contains(ee.Hint, "<line>: ") || !strings.Contains(ee.Hint, "closest match near line 1") {
		t.Fatalf("expected line-number prefix + closest match hint, got %v", err)
	}

	// Trailing-whitespace-per-line fallback.
	ws, err := ApplyEdits("alpha   \nbeta\t\ngamma\n", []Edit{{OldText: "alpha\nbeta", NewText: "ALPHA\nBETA"}})
	if err != nil || ws.MatchMode != "whitespace" || ws.Content != "ALPHA\nBETA\ngamma\n" {
		t.Fatalf("whitespace fallback: err=%v res=%+v", err, ws)
	}

	diff := UnifiedDiff("/doc.md", "a\nb\nc\n", "a\nB\nc\n", 2)
	if !strings.Contains(diff, "+B") || !strings.Contains(diff, "--- a/doc.md") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}
}
