// Package textedit provides shared text reading, surgical multi-hunk editing,
// Markdown heading insertion, and unified diff helpers for MCP, HTTP, and CLI.
package textedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	DefaultReadLines    = 2000
	MaxReadLines        = 10000
	DefaultReadMaxBytes = 128 << 10
	MaxReadMaxBytes     = 512 << 10
	MaxTextEditBytes    = 10 << 20
	MaxDiffBytes        = 8 << 10
)

type Heading struct {
	Line  int    `json:"line"`
	Level int    `json:"level"`
	Text  string `json:"text"`
}

type ReadOptions struct {
	Offset      int
	Limit       int
	EndLine     int
	MaxBytes    int
	LineNumbers bool
	Outline     bool
}

type ReadResult struct {
	Binary     bool      `json:"binary,omitempty"`
	Size       int       `json:"size"`
	SHA256     string    `json:"sha256"`
	TotalLines int       `json:"totalLines"`
	Offset     int       `json:"offset"`
	EndLine    int       `json:"endLine"`
	Truncated  bool      `json:"truncated"`
	NextOffset int       `json:"nextOffset,omitempty"`
	Content    string    `json:"content"`
	Headings   []Heading `json:"headings,omitempty"`
}

// IsBinary reports whether data looks like a binary (non-UTF-8 or NUL-containing) file.
func IsBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
		// Back off up to 3 bytes so we don't split a valid UTF-8 rune at the cut.
		for i := 0; i < 3 && len(sample) > 0 && !utf8.RuneStart(sample[len(sample)-1]); i++ {
			sample = sample[:len(sample)-1]
		}
		if len(sample) > 0 {
			r, size := utf8.DecodeLastRune(sample)
			if r == utf8.RuneError && size == 1 {
				sample = sample[:len(sample)-1]
			}
		}
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ExtractHeadings parses ATX markdown headings while ignoring fenced code blocks.
func ExtractHeadings(text string) []Heading {
	lines := strings.Split(text, "\n")
	var out []Heading
	inFence := false
	fenceChar := byte(0)
	fenceLen := 0
	for i, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimLeft(line, " \t")
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			ch := trimmed[0]
			n := 0
			for n < len(trimmed) && trimmed[n] == ch {
				n++
			}
			if n >= 3 {
				if !inFence {
					inFence = true
					fenceChar = ch
					fenceLen = n
				} else if ch == fenceChar && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					inFence = false
				}
				continue
			}
		}
		if inFence {
			continue
		}
		if len(trimmed) > 0 && trimmed[0] == '#' {
			level := 0
			for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
				level++
			}
			if level > 0 && level < len(trimmed) && (trimmed[level] == ' ' || trimmed[level] == '\t') {
				title := strings.TrimSpace(trimmed[level:])
				title = strings.TrimRight(title, "# \t")
				if title != "" {
					out = append(out, Heading{Line: i + 1, Level: level, Text: title})
				}
			}
		}
	}
	return out
}

// ReadWindow returns a bounded, optionally line-numbered slice of a text file.
func ReadWindow(data []byte, opts ReadOptions) ReadResult {
	sha := sha256Hex(data)
	if IsBinary(data) {
		return ReadResult{
			Binary: true,
			Size:   len(data),
			SHA256: sha,
		}
	}

	text := string(data)
	var headings []Heading
	if opts.Outline {
		headings = ExtractHeadings(text)
	}

	lines := strings.Split(text, "\n")
	total := len(lines)
	if len(data) == 0 {
		total = 0
	}

	offset := opts.Offset
	if offset < 1 {
		offset = 1
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultReadLines
	}
	if limit > MaxReadLines {
		limit = MaxReadLines
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultReadMaxBytes
	}
	if maxBytes > MaxReadMaxBytes {
		maxBytes = MaxReadMaxBytes
	}

	if total == 0 || offset > total {
		return ReadResult{
			Size:       len(data),
			SHA256:     sha,
			TotalLines: total,
			Offset:     offset,
			EndLine:    total,
			Truncated:  false,
			Content:    "",
			Headings:   headings,
		}
	}

	startIdx := offset - 1
	endIdx := startIdx + limit
	if opts.EndLine > 0 {
		if opts.EndLine < offset {
			endIdx = startIdx
		} else if opts.EndLine < endIdx {
			endIdx = opts.EndLine
		}
	}
	if endIdx > total {
		endIdx = total
	}

	var b strings.Builder
	writtenLines := 0
	truncatedByBytes := false
	for idx := startIdx; idx < endIdx; idx++ {
		lineText := strings.TrimRight(lines[idx], "\r")
		var piece string
		if opts.LineNumbers {
			piece = strconv.Itoa(idx+1) + ": " + lineText
		} else {
			piece = lines[idx]
		}
		sep := 0
		if writtenLines > 0 {
			sep = 1
		}
		if writtenLines > 0 && b.Len()+sep+len(piece) > maxBytes {
			truncatedByBytes = true
			break
		}
		if writtenLines == 0 && len(piece) > maxBytes {
			// Still emit a clipped first line so callers make forward progress.
			piece = clipUTF8(piece, maxBytes) + "... (line truncated)"
			truncatedByBytes = true
		}
		if writtenLines > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(piece)
		writtenLines++
		if truncatedByBytes {
			break
		}
	}

	actualEnd := startIdx + writtenLines
	truncated := actualEnd < total
	nextOffset := 0
	if truncated {
		nextOffset = actualEnd + 1
	}

	return ReadResult{
		Size:       len(data),
		SHA256:     sha,
		TotalLines: total,
		Offset:     offset,
		EndLine:    actualEnd,
		Truncated:  truncated,
		NextOffset: nextOffset,
		Content:    b.String(),
		Headings:   headings,
	}
}

func clipUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

type Edit struct {
	OldText    string `json:"old_text,omitempty"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
	StartLine  int    `json:"start_line,omitempty"`
	EndLine    int    `json:"end_line,omitempty"`
	Insert     string `json:"insert,omitempty"`  // "top", "bottom", "after_heading"
	Heading    string `json:"heading,omitempty"` // used with insert="after_heading"
}

type ApplyResult struct {
	Content      string
	Applied      int
	Replacements int
	MatchMode    string // "exact", "crlf", "typographic", "whitespace", "line_range", "insert"
	TotalLines   int
}

type EditError struct {
	Code    string
	Message string
	Hint    string
	Lines   []int
}

func (e *EditError) Error() string {
	if e.Hint != "" {
		return e.Message + " (" + e.Hint + ")"
	}
	return e.Message
}

var linePrefixRe = regexp.MustCompile(`(?m)^\s*\d+:\s`)

// ApplyEdits applies one or more surgical edits atomically to original text.
// If any edit uses start_line/end_line, hasExpectedSHA must be true.
func ApplyEdits(original string, edits []Edit, hasExpectedSHA bool) (ApplyResult, error) {
	if len(edits) == 0 {
		return ApplyResult{}, &EditError{Code: "bad_request", Message: "at least one edit is required"}
	}

	hasLineRange := false
	hasNonLineRange := false
	for i, ed := range edits {
		modes := 0
		if ed.OldText != "" {
			modes++
		}
		if ed.StartLine != 0 || ed.EndLine != 0 {
			modes++
			hasLineRange = true
		}
		if strings.TrimSpace(ed.Insert) != "" {
			modes++
		}
		if modes == 0 {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: fmt.Sprintf("edit %d must specify old_text, start_line/end_line, or insert", i+1),
			}
		}
		if modes > 1 {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: fmt.Sprintf("edit %d must specify only one of old_text, start_line/end_line, or insert", i+1),
			}
		}
		if ed.StartLine == 0 && ed.EndLine == 0 {
			hasNonLineRange = true
		}
	}

	if hasLineRange {
		if !hasExpectedSHA {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: "expected_sha256 is required when using start_line/end_line edits",
				Hint:    "call read_file first and pass its sha256 as expected_sha256",
			}
		}
		if hasNonLineRange {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: "cannot mix start_line/end_line edits with old_text or insert edits in the same batch",
			}
		}
		return applyLineRangeEdits(original, edits)
	}

	cur := original
	totalRepl := 0
	modes := map[string]bool{}
	for i, ed := range edits {
		if strings.TrimSpace(ed.Insert) != "" {
			next, err := applyInsert(cur, ed)
			if err != nil {
				return ApplyResult{}, err
			}
			cur = next
			totalRepl++
			modes["insert"] = true
			continue
		}
		next, count, mode, err := applyTextEdit(cur, ed, i+1)
		if err != nil {
			return ApplyResult{}, err
		}
		cur = next
		totalRepl += count
		modes[mode] = true
	}

	mode := pickMatchMode(modes)
	return ApplyResult{
		Content:      cur,
		Applied:      len(edits),
		Replacements: totalRepl,
		MatchMode:    mode,
		TotalLines:   countLines(cur),
	}, nil
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func pickMatchMode(modes map[string]bool) string {
	// Report the loosest mode used so callers know if fallback matching ran.
	for _, m := range []string{"whitespace", "typographic", "crlf", "insert", "exact"} {
		if modes[m] {
			return m
		}
	}
	return "exact"
}

func detectLineEnding(s string) string {
	crlf := strings.Count(s, "\r\n")
	lf := strings.Count(s, "\n") - crlf
	if crlf > 0 && crlf >= lf {
		return "\r\n"
	}
	return "\n"
}

func convertLineEnding(s, eol string) string {
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	if eol == "\r\n" {
		return strings.ReplaceAll(norm, "\n", "\r\n")
	}
	return norm
}

func applyLineRangeEdits(original string, edits []Edit) (ApplyResult, error) {
	eol := detectLineEnding(original)
	hasTrailingNL := strings.HasSuffix(original, "\n")
	norm := strings.ReplaceAll(original, "\r\n", "\n")
	var lines []string
	if norm == "" {
		lines = []string{}
	} else {
		body := norm
		if hasTrailingNL {
			body = strings.TrimSuffix(norm, "\n")
		}
		lines = strings.Split(body, "\n")
	}
	total := len(lines)

	type span struct {
		start   int
		end     int
		newText string
	}
	spans := make([]span, 0, len(edits))
	for i, ed := range edits {
		s := ed.StartLine
		e := ed.EndLine
		if e == 0 {
			e = s
		}
		if s < 1 || e < s || e > total {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: fmt.Sprintf("edit %d line range %d..%d out of bounds (file has %d lines)", i+1, s, e, total),
			}
		}
		spans = append(spans, span{start: s, end: e, newText: ed.NewText})
	}

	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end < spans[j].end
		}
		return spans[i].start < spans[j].start
	})
	for i := 1; i < len(spans); i++ {
		if spans[i].start <= spans[i-1].end {
			return ApplyResult{}, &EditError{
				Code:    "bad_request",
				Message: fmt.Sprintf("overlapping line ranges %d..%d and %d..%d", spans[i-1].start, spans[i-1].end, spans[i].start, spans[i].end),
			}
		}
	}

	// Apply bottom-to-top so earlier line numbers never shift.
	for i := len(spans) - 1; i >= 0; i-- {
		sp := spans[i]
		repNorm := strings.ReplaceAll(sp.newText, "\r\n", "\n")
		var repLines []string
		if repNorm != "" {
			repNorm = strings.TrimSuffix(repNorm, "\n")
			repLines = strings.Split(repNorm, "\n")
		}
		next := make([]string, 0, len(lines)-(sp.end-sp.start+1)+len(repLines))
		next = append(next, lines[:sp.start-1]...)
		next = append(next, repLines...)
		next = append(next, lines[sp.end:]...)
		lines = next
	}

	out := strings.Join(lines, "\n")
	if len(lines) > 0 && hasTrailingNL {
		out += "\n"
	}
	if eol == "\r\n" {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return ApplyResult{
		Content:      out,
		Applied:      len(spans),
		Replacements: len(spans),
		MatchMode:    "line_range",
		TotalLines:   countLines(out),
	}, nil
}

func applyInsert(original string, ed Edit) (string, error) {
	pos := strings.ToLower(strings.TrimSpace(ed.Insert))
	eol := detectLineEnding(original)
	piece := convertLineEnding(ed.NewText, eol)

	switch pos {
	case "top":
		if original == "" {
			return piece, nil
		}
		if !strings.HasSuffix(piece, "\n") {
			piece += eol
		}
		return piece + original, nil

	case "bottom":
		if original == "" {
			return piece, nil
		}
		if !strings.HasSuffix(original, "\n") {
			return original + eol + piece, nil
		}
		return original + piece, nil

	case "after_heading":
		target := strings.TrimSpace(ed.Heading)
		target = strings.TrimLeft(target, "#")
		target = strings.TrimSpace(strings.ToLower(target))
		if target == "" {
			return "", &EditError{Code: "bad_request", Message: "heading is required when insert is after_heading"}
		}
		headings := ExtractHeadings(original)
		matchIdx := -1
		for i, h := range headings {
			if strings.ToLower(h.Text) == target {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			for i, h := range headings {
				hl := strings.ToLower(h.Text)
				if strings.Contains(hl, target) || strings.Contains(target, hl) {
					matchIdx = i
					break
				}
			}
		}
		if matchIdx < 0 {
			return "", &EditError{
				Code:    "not_found",
				Message: fmt.Sprintf("heading %q not found", ed.Heading),
			}
		}
		match := headings[matchIdx]
		insertBeforeLine := 0
		for i := matchIdx + 1; i < len(headings); i++ {
			if headings[i].Level <= match.Level {
				insertBeforeLine = headings[i].Line
				break
			}
		}

		norm := strings.ReplaceAll(original, "\r\n", "\n")
		lines := strings.Split(norm, "\n")
		pieceNorm := strings.Trim(strings.ReplaceAll(ed.NewText, "\r\n", "\n"), "\n")

		var out string
		if insertBeforeLine == 0 {
			// Insert at end of document.
			base := strings.TrimRight(norm, "\n")
			if base == "" {
				out = pieceNorm + "\n"
			} else {
				out = base + "\n\n" + pieceNorm + "\n"
			}
		} else {
			// Insert right before the next heading of equal or higher level,
			// preserving clean blank-line separation.
			before := strings.TrimRight(strings.Join(lines[:insertBeforeLine-1], "\n"), "\n")
			after := strings.Join(lines[insertBeforeLine-1:], "\n")
			out = before + "\n\n" + pieceNorm + "\n\n" + after
		}
		return convertLineEnding(out, eol), nil

	default:
		return "", &EditError{
			Code:    "bad_request",
			Message: fmt.Sprintf("unknown insert position %q (expected top, bottom, or after_heading)", ed.Insert),
		}
	}
}

func applyTextEdit(text string, ed Edit, index int) (string, int, string, error) {
	if ed.OldText == ed.NewText {
		return "", 0, "", &EditError{
			Code:    "bad_request",
			Message: fmt.Sprintf("edit %d: old_text and new_text must differ", index),
		}
	}

	// 1. Exact match (honoring raw bytes, including CRLF-only changes).
	if exactOffsets := findAllOffsets(text, ed.OldText); len(exactOffsets) > 0 {
		if len(exactOffsets) > 1 && !ed.ReplaceAll {
			return "", 0, "", ambiguousError(text, exactOffsets, index)
		}
		if ed.ReplaceAll {
			return strings.ReplaceAll(text, ed.OldText, ed.NewText), len(exactOffsets), "exact", nil
		}
		return strings.Replace(text, ed.OldText, ed.NewText, 1), 1, "exact", nil
	}

	// If the edit differs only in \r, don't silently normalize line endings.
	if strings.ReplaceAll(ed.OldText, "\r", "") == strings.ReplaceAll(ed.NewText, "\r", "") {
		return "", 0, "", notFoundError(text, ed.OldText, index)
	}

	eol := detectLineEnding(text)
	normText := strings.ReplaceAll(text, "\r\n", "\n")
	normOld := strings.ReplaceAll(ed.OldText, "\r\n", "\n")
	normNew := strings.ReplaceAll(ed.NewText, "\r\n", "\n")

	// 2. CRLF/LF-normalized match.
	if normOld != ed.OldText || normText != text {
		if offsets := findAllOffsets(normText, normOld); len(offsets) > 0 {
			if len(offsets) > 1 && !ed.ReplaceAll {
				return "", 0, "", ambiguousError(normText, offsets, index)
			}
			var updated string
			if ed.ReplaceAll {
				updated = strings.ReplaceAll(normText, normOld, normNew)
			} else {
				updated = strings.Replace(normText, normOld, normNew, 1)
			}
			return convertLineEnding(updated, eol), len(offsets), "crlf", nil
		}
	}

	// 3. Typographic quotes/dashes/spaces normalized match.
	if spans := findTypographicSpans(normText, normOld); len(spans) > 0 {
		if len(spans) > 1 && !ed.ReplaceAll {
			starts := make([]int, len(spans))
			for i, sp := range spans {
				starts[i] = sp[0]
			}
			return "", 0, "", ambiguousError(normText, starts, index)
		}
		updated := replaceSpans(normText, spans, normNew)
		return convertLineEnding(updated, eol), len(spans), "typographic", nil
	}

	// 4. Trailing-whitespace-per-line ignored match.
	if spans := findTrimmedLineSpans(normText, normOld); len(spans) > 0 {
		if len(spans) > 1 && !ed.ReplaceAll {
			starts := make([]int, len(spans))
			for i, sp := range spans {
				starts[i] = sp[0]
			}
			return "", 0, "", ambiguousError(normText, starts, index)
		}
		updated := replaceSpans(normText, spans, normNew)
		return convertLineEnding(updated, eol), len(spans), "whitespace", nil
	}

	return "", 0, "", notFoundError(normText, normOld, index)
}

func findAllOffsets(s, sub string) []int {
	if sub == "" {
		return nil
	}
	var out []int
	pos := 0
	for {
		i := strings.Index(s[pos:], sub)
		if i < 0 {
			break
		}
		out = append(out, pos+i)
		pos += i + len(sub)
	}
	return out
}

func lineOfOffset(s string, off int) int {
	if off < 0 {
		off = 0
	}
	if off > len(s) {
		off = len(s)
	}
	return strings.Count(s[:off], "\n") + 1
}

func ambiguousError(text string, offsets []int, index int) *EditError {
	lines := make([]int, 0, len(offsets))
	for _, off := range offsets {
		lines = append(lines, lineOfOffset(text, off))
	}
	shown := lines
	more := ""
	if len(shown) > 10 {
		shown = shown[:10]
		more = ", ..."
	}
	parts := make([]string, len(shown))
	for i, ln := range shown {
		parts[i] = strconv.Itoa(ln)
	}
	return &EditError{
		Code:    "ambiguous",
		Message: fmt.Sprintf("edit %d: old_text matched %d times (lines %s%s)", index, len(offsets), strings.Join(parts, ", "), more),
		Hint:    "include more surrounding context or set replace_all=true",
		Lines:   lines,
	}
}

func notFoundError(text, oldText string, index int) *EditError {
	var hints []string
	if linePrefixRe.MatchString(oldText) {
		hints = append(hints, "old_text looks like it includes '<line>: ' prefixes from read_file — omit those prefixes")
	}
	if ln, snippet := bestMatchHint(text, oldText); ln > 0 {
		hints = append(hints, fmt.Sprintf("closest match near line %d: %q", ln, snippet))
	}
	return &EditError{
		Code:    "not_found",
		Message: fmt.Sprintf("edit %d: old_text not found in file", index),
		Hint:    strings.Join(hints, "; "),
	}
}

func bestMatchHint(text, oldText string) (int, string) {
	oldLines := strings.Split(oldText, "\n")
	needle := ""
	for _, l := range oldLines {
		if t := strings.TrimSpace(l); len(t) > len(needle) {
			needle = t
		}
	}
	if len(needle) < 4 {
		return 0, ""
	}
	needleTokens := tokenize(needle)
	if len(needleTokens) == 0 {
		return 0, ""
	}
	lines := strings.Split(text, "\n")
	bestScore := 0.0
	bestLine := 0
	bestText := ""
	needleLower := strings.ToLower(needle)
	for i, l := range lines {
		lt := strings.TrimSpace(l)
		if lt == "" {
			continue
		}
		score := tokenOverlap(needleTokens, tokenize(lt))
		if strings.Contains(strings.ToLower(lt), needleLower) {
			score += 0.5
		}
		if score > bestScore {
			bestScore = score
			bestLine = i + 1
			bestText = lt
		}
	}
	if bestScore < 0.35 || bestLine == 0 {
		return 0, ""
	}
	if len(bestText) > 120 {
		bestText = clipUTF8(bestText, 120) + "..."
	}
	return bestLine, bestText
}

func tokenize(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, `.,;:!?()[]{}"'`+"`")
		if len(w) >= 2 {
			out[w] = struct{}{}
		}
	}
	return out
}

func tokenOverlap(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	for k := range a {
		if _, ok := b[k]; ok {
			shared++
		}
	}
	denom := len(a)
	if len(b) > denom {
		denom = len(b)
	}
	return float64(shared) / float64(denom)
}

func foldRune(r rune) rune {
	switch r {
	case '\u2018', '\u2019', '\u201A', '\u201B':
		return '\''
	case '\u201C', '\u201D', '\u201E', '\u201F':
		return '"'
	case '\u2010', '\u2011', '\u2012', '\u2013', '\u2014', '\u2015', '\u2212':
		return '-'
	case '\u00A0', '\u2002', '\u2003', '\u2009', '\u202F':
		return ' '
	default:
		return r
	}
}

func foldStringWithOffsets(s string) (string, []int) {
	var b strings.Builder
	b.Grow(len(s))
	offsets := make([]int, 0, len(s)+1)
	for idx, r := range s {
		fr := foldRune(r)
		start := b.Len()
		b.WriteRune(fr)
		for k := start; k < b.Len(); k++ {
			offsets = append(offsets, idx)
		}
	}
	offsets = append(offsets, len(s))
	return b.String(), offsets
}

func findTypographicSpans(text, oldText string) [][2]int {
	foldedText, offsets := foldStringWithOffsets(text)
	foldedOld, _ := foldStringWithOffsets(oldText)
	if foldedOld == "" || (foldedText == text && foldedOld == oldText) {
		return nil
	}
	hits := findAllOffsets(foldedText, foldedOld)
	if len(hits) == 0 {
		return nil
	}
	spans := make([][2]int, 0, len(hits))
	for _, h := range hits {
		start := offsets[h]
		end := offsets[h+len(foldedOld)]
		spans = append(spans, [2]int{start, end})
	}
	return spans
}

func findTrimmedLineSpans(text, oldText string) [][2]int {
	oldLines := strings.Split(oldText, "\n")
	normOld := make([]string, len(oldLines))
	for i, l := range oldLines {
		normOld[i] = strings.TrimRight(l, " \t")
	}

	rawLines := strings.Split(text, "\n")
	if len(normOld) == 0 || len(normOld) > len(rawLines) {
		return nil
	}
	lineStarts := make([]int, len(rawLines))
	lineEnds := make([]int, len(rawLines))
	pos := 0
	for i, l := range rawLines {
		lineStarts[i] = pos
		lineEnds[i] = pos + len(l)
		pos += len(l) + 1
	}

	var spans [][2]int
	for i := 0; i <= len(rawLines)-len(normOld); {
		matched := true
		for j := 0; j < len(normOld); j++ {
			if strings.TrimRight(rawLines[i+j], " \t") != normOld[j] {
				matched = false
				break
			}
		}
		if matched {
			spans = append(spans, [2]int{lineStarts[i], lineEnds[i+len(normOld)-1]})
			i += len(normOld)
		} else {
			i++
		}
	}
	return spans
}

func replaceSpans(s string, spans [][2]int, replacement string) string {
	var b strings.Builder
	prev := 0
	for _, sp := range spans {
		b.WriteString(s[prev:sp[0]])
		b.WriteString(replacement)
		prev = sp[1]
	}
	b.WriteString(s[prev:])
	return b.String()
}

// UnifiedDiff builds a compact unified diff between before and after.
func UnifiedDiff(filePath, before, after string, context int) string {
	if before == after {
		return ""
	}
	if context < 0 {
		context = 3
	}
	a := splitLinesNoCR(before)
	b := splitLinesNoCR(after)

	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	aEnd := len(a)
	bEnd := len(b)
	for aEnd > prefix && bEnd > prefix && a[aEnd-1] == b[bEnd-1] {
		aEnd--
		bEnd--
	}

	aMid := a[prefix:aEnd]
	bMid := b[prefix:bEnd]

	type diffOp struct {
		kind byte // ' ', '-', '+'
		line string
	}
	var ops []diffOp

	// Keep LCS bounded so huge rewrites stay fast.
	if len(aMid)*len(bMid) <= 360000 {
		m, n := len(aMid), len(bMid)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if aMid[i] == bMid[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if aMid[i] == bMid[j] {
				ops = append(ops, diffOp{' ', aMid[i]})
				i++
				j++
			} else if dp[i+1][j] >= dp[i][j+1] {
				ops = append(ops, diffOp{'-', aMid[i]})
				i++
			} else {
				ops = append(ops, diffOp{'+', bMid[j]})
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, diffOp{'-', aMid[i]})
		}
		for ; j < n; j++ {
			ops = append(ops, diffOp{'+', bMid[j]})
		}
	} else {
		for _, l := range aMid {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range bMid {
			ops = append(ops, diffOp{'+', l})
		}
	}

	ctxBeforeStart := prefix - context
	if ctxBeforeStart < 0 {
		ctxBeforeStart = 0
	}
	ctxAfterEnd := aEnd + context
	if ctxAfterEnd > len(a) {
		ctxAfterEnd = len(a)
	}

	allOps := make([]diffOp, 0, (prefix-ctxBeforeStart)+len(ops)+(ctxAfterEnd-aEnd))
	for i := ctxBeforeStart; i < prefix; i++ {
		allOps = append(allOps, diffOp{' ', a[i]})
	}
	allOps = append(allOps, ops...)
	for i := aEnd; i < ctxAfterEnd; i++ {
		allOps = append(allOps, diffOp{' ', a[i]})
	}

	// Collapse large unchanged runs inside allOps into separate unified hunks.
	type hunk struct {
		startOp int
		endOp   int
		aStart  int
		bStart  int
	}
	var hunks []hunk
	aLine := ctxBeforeStart + 1
	bLine := ctxBeforeStart + 1
	aLinesAt := make([]int, len(allOps)+1)
	bLinesAt := make([]int, len(allOps)+1)
	for i, op := range allOps {
		aLinesAt[i] = aLine
		bLinesAt[i] = bLine
		if op.kind == ' ' || op.kind == '-' {
			aLine++
		}
		if op.kind == ' ' || op.kind == '+' {
			bLine++
		}
	}
	aLinesAt[len(allOps)] = aLine
	bLinesAt[len(allOps)] = bLine

	i := 0
	for i < len(allOps) {
		if allOps[i].kind == ' ' {
			i++
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(allOps) {
			if allOps[end].kind != ' ' {
				end++
				continue
			}
			// Check if another change appears within 2*context unchanged lines.
			run := 0
			for end+run < len(allOps) && allOps[end+run].kind == ' ' {
				run++
			}
			if end+run < len(allOps) && run <= 2*context {
				end += run
				continue
			}
			tail := context
			if run < tail {
				tail = run
			}
			end += tail
			break
		}
		hunks = append(hunks, hunk{
			startOp: start,
			endOp:   end,
			aStart:  aLinesAt[start],
			bStart:  bLinesAt[start],
		})
		i = end
	}

	var out strings.Builder
	out.WriteString("--- a")
	out.WriteString(filePath)
	out.WriteString("\n+++ b")
	out.WriteString(filePath)
	out.WriteByte('\n')
	for _, h := range hunks {
		aCount := aLinesAt[h.endOp] - h.aStart
		bCount := bLinesAt[h.endOp] - h.bStart
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", h.aStart, aCount, h.bStart, bCount)
		for k := h.startOp; k < h.endOp; k++ {
			out.WriteByte(allOps[k].kind)
			out.WriteString(allOps[k].line)
			out.WriteByte('\n')
			if out.Len() > MaxDiffBytes {
				return clipUTF8(out.String(), MaxDiffBytes) + "\n... (diff truncated)"
			}
		}
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func splitLinesNoCR(s string) []string {
	if s == "" {
		return nil
	}
	norm := strings.ReplaceAll(s, "\r\n", "\n")
	norm = strings.TrimSuffix(norm, "\n")
	return strings.Split(norm, "\n")
}

// IsEditError reports whether err is a structured EditError.
func IsEditError(err error) (*EditError, bool) {
	var ee *EditError
	if errors.As(err, &ee) {
		return ee, true
	}
	return nil, false
}
