package textedit

import (
	"strings"
	"testing"
)

func TestReadWindowLineNumbersPaginationOutlineAndBinary(t *testing.T) {
	md := "# Title\n\nIntro\n\n```md\n# Not a heading\n```\n\n## Section A\nBody A\n## Section B\nBody B\n"
	res := ReadWindow([]byte(md), ReadOptions{LineNumbers: true, Outline: true})
	if res.Binary {
		t.Fatalf("expected text, got binary")
	}
	if res.TotalLines != 13 || res.Offset != 1 || res.EndLine != 13 || res.Truncated {
		t.Fatalf("unexpected window: %+v", res)
	}
	if !strings.HasPrefix(res.Content, "1: # Title\n2: \n3: Intro") {
		t.Fatalf("unexpected numbered content: %q", res.Content)
	}
	if len(res.Headings) != 3 || res.Headings[0].Text != "Title" || res.Headings[1].Text != "Section A" || res.Headings[2].Line != 11 {
		t.Fatalf("unexpected headings: %+v", res.Headings)
	}

	// EndLine + Offset paging.
	paged := ReadWindow([]byte(md), ReadOptions{Offset: 9, EndLine: 11, LineNumbers: true})
	if paged.Offset != 9 || paged.EndLine != 11 || !paged.Truncated || paged.NextOffset != 12 {
		t.Fatalf("unexpected paged result: %+v", paged)
	}
	if !strings.Contains(paged.Content, "9: ## Section A") || strings.Contains(paged.Content, "Body B") {
		t.Fatalf("unexpected paged content: %q", paged.Content)
	}

	// Binary detection.
	bin := ReadWindow([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, ReadOptions{LineNumbers: true})
	if !bin.Binary || bin.Content != "" || bin.SHA256 == "" {
		t.Fatalf("expected binary guard, got %+v", bin)
	}
}

func TestApplyEditsMultiHunkAndFallbacks(t *testing.T) {
	orig := "# Notes\r\n\r\nIt\u2019s a \u201cgreat\u201d day   \r\nSecond line\r\nThird line\r\n"

	// Multi-hunk: typographic quote + trailing whitespace + CRLF preserved.
	res, err := ApplyEdits(orig, []Edit{
		{OldText: `It's a "great" day`, NewText: "It's an awesome day"},
		{OldText: "Second line\nThird line", NewText: "Line 2\nLine 3"},
	}, false)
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
	_, err = ApplyEdits("alpha\nbeta\nalpha\n", []Edit{{OldText: "alpha", NewText: "gamma"}}, false)
	ee, ok := IsEditError(err)
	if !ok || ee.Code != "ambiguous" || len(ee.Lines) != 2 || ee.Lines[0] != 1 || ee.Lines[1] != 3 {
		t.Fatalf("expected ambiguous error with lines 1,3, got %v", err)
	}

	// Line-prefix hint when agent mistakenly passes read_file line prefixes.
	_, err = ApplyEdits("hello world\n", []Edit{{OldText: "1: hello world", NewText: "bye"}}, false)
	ee, ok = IsEditError(err)
	if !ok || ee.Code != "not_found" || !strings.Contains(ee.Hint, "<line>: ") || !strings.Contains(ee.Hint, "closest match near line 1") {
		t.Fatalf("expected line-number prefix + closest match hint, got %v", err)
	}

	// Trailing-whitespace-per-line fallback.
	ws, err := ApplyEdits("alpha   \nbeta\t\ngamma\n", []Edit{{OldText: "alpha\nbeta", NewText: "ALPHA\nBETA"}}, false)
	if err != nil || ws.MatchMode != "whitespace" || ws.Content != "ALPHA\nBETA\ngamma\n" {
		t.Fatalf("whitespace fallback: err=%v res=%+v", err, ws)
	}
}

func TestApplyEditsLineRangesAndInsertAfterHeading(t *testing.T) {
	orig := "a\nb\nc\nd\ne\n"

	// Line-range requires expected_sha256.
	if _, err := ApplyEdits(orig, []Edit{{StartLine: 2, EndLine: 3, NewText: "B\nC"}}, false); err == nil {
		t.Fatalf("expected error without expected_sha256")
	}

	// Multiple non-overlapping line ranges apply accurately against original line numbers.
	res, err := ApplyEdits(orig, []Edit{
		{StartLine: 1, EndLine: 1, NewText: "A1\nA2"},
		{StartLine: 4, EndLine: 5, NewText: "DE"},
	}, true)
	if err != nil {
		t.Fatalf("line-range edits failed: %v", err)
	}
	if res.Content != "A1\nA2\nb\nc\nDE\n" {
		t.Fatalf("unexpected line-range content: %q", res.Content)
	}

	// Overlapping line ranges rejected.
	if _, err := ApplyEdits(orig, []Edit{
		{StartLine: 1, EndLine: 3, NewText: "x"},
		{StartLine: 3, EndLine: 4, NewText: "y"},
	}, true); err == nil {
		t.Fatalf("expected overlap error")
	}

	// Insert after heading respects section boundary.
	md := "# Doc\n\n## Tasks\n- one\n\n## Notes\nhello\n"
	ins, err := ApplyEdits(md, []Edit{
		{Insert: "after_heading", Heading: "Tasks", NewText: "- two"},
	}, false)
	if err != nil {
		t.Fatalf("insert after_heading failed: %v", err)
	}
	want := "# Doc\n\n## Tasks\n- one\n\n- two\n\n## Notes\nhello\n"
	if ins.Content != want {
		t.Fatalf("got:\n%q\nwant:\n%q", ins.Content, want)
	}

	diff := UnifiedDiff("/doc.md", md, ins.Content, 2)
	if !strings.Contains(diff, "+- two") || !strings.Contains(diff, "--- a/doc.md") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}
}
