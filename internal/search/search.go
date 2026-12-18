package search

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/store"
)

type GrepOptions struct {
	Pattern       string
	BasePath      string
	Include       string
	CaseSensitive bool
	Literal       bool
	Limit         int
	Context       int
	FilesOnly     bool
}

type GrepMatch struct {
	Path   string   `json:"path"`
	Line   int      `json:"line,omitempty"`
	Text   string   `json:"text,omitempty"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

type GlobEntry struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	UpdatedAt string `json:"updatedAt"`
}

type GlobOptions struct {
	BasePath string
	Pattern  string
	Limit    int
	Sort     string // "" or "mtime" (default: mtime descending); "name" for alphabetical
}

func Glob(st *store.Store, basePath, pattern string, limit int) ([]string, error) {
	entries, _, err := GlobWithOptions(st, GlobOptions{
		BasePath: basePath,
		Pattern:  pattern,
		Limit:    limit,
		Sort:     "name",
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Path
	}
	return out, nil
}

func GlobWithOptions(st *store.Store, opts GlobOptions) ([]GlobEntry, bool, error) {
	limit := opts.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	baseRel, err := store.CleanPath(opts.BasePath, true)
	if err != nil {
		return nil, false, err
	}
	startDir := st.Root()
	if baseRel != "" {
		startDir = filepath.Join(st.Root(), filepath.FromSlash(baseRel))
	}
	pattern := strings.TrimPrefix(strings.TrimSpace(opts.Pattern), "/")
	if pattern == "" {
		pattern = "**/*"
	}
	re, err := compileGlob(pattern)
	if err != nil {
		return nil, false, err
	}

	sortByName := strings.EqualFold(strings.TrimSpace(opts.Sort), "name")
	type globItem struct {
		entry GlobEntry
		mtime int64
	}
	var items []globItem
	truncated := false
	err = filepath.WalkDir(startDir, func(abs string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if isBlockedName(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		relFromBase, err := filepath.Rel(startDir, abs)
		if err != nil {
			return nil
		}
		relFromBase = filepath.ToSlash(relFromBase)
		if re.MatchString(relFromBase) {
			fullRel := relFromBase
			if baseRel != "" {
				fullRel = baseRel + "/" + relFromBase
			}
			if _, err := store.CleanPath(fullRel, false); err != nil {
				return nil
			}
			if sortByName && len(items) >= limit {
				truncated = true
				return fs.SkipAll
			}
			var (
				size      int64
				mtime     int64
				updatedAt string
			)
			if info, infoErr := d.Info(); infoErr == nil {
				size = info.Size()
				mtime = info.ModTime().UnixNano()
				updatedAt = info.ModTime().UTC().Format(time.RFC3339)
			}
			items = append(items, globItem{
				entry: GlobEntry{
					Path:      "/" + fullRel,
					Size:      size,
					UpdatedAt: updatedAt,
				},
				mtime: mtime,
			})
		}
		return nil
	})
	if err != nil && err != fs.SkipAll {
		return nil, false, err
	}
	if sortByName {
		sort.Slice(items, func(i, j int) bool { return items[i].entry.Path < items[j].entry.Path })
	} else {
		sort.Slice(items, func(i, j int) bool {
			if items[i].mtime != items[j].mtime {
				return items[i].mtime > items[j].mtime
			}
			return items[i].entry.Path < items[j].entry.Path
		})
		if len(items) > limit {
			items = items[:limit]
			truncated = true
		}
	}
	out := make([]GlobEntry, len(items))
	for i, it := range items {
		out[i] = it.entry
	}
	return out, truncated, nil
}

func Grep(ctx context.Context, st *store.Store, opts GrepOptions) ([]GrepMatch, bool, error) {
	if opts.Limit <= 0 || opts.Limit > 500 {
		opts.Limit = 100
	}
	if opts.Context < 0 {
		opts.Context = 0
	}
	if opts.Context > 5 {
		opts.Context = 5
	}
	baseRel, err := store.CleanPath(opts.BasePath, true)
	if err != nil {
		return nil, false, err
	}
	startDir := st.Root()
	if baseRel != "" {
		startDir = filepath.Join(st.Root(), filepath.FromSlash(baseRel))
	}
	if _, err := os.Stat(startDir); err != nil {
		if os.IsNotExist(err) {
			return nil, false, store.ErrNotFound
		}
		return nil, false, err
	}

	var (
		matches   []GrepMatch
		truncated bool
	)
	if rgPath, err := exec.LookPath("rg"); err == nil {
		matches, truncated, err = grepWithRG(ctx, rgPath, st.Root(), startDir, opts)
	} else {
		matches, truncated, err = grepFallback(ctx, st.Root(), startDir, opts)
	}
	if err != nil {
		return nil, false, err
	}
	if opts.Context > 0 && !opts.FilesOnly && len(matches) > 0 {
		attachContext(st.Root(), matches, opts.Context)
	}
	return matches, truncated, nil
}

func attachContext(root string, matches []GrepMatch, ctxLines int) {
	cache := map[string][]string{}
	for i := range matches {
		m := &matches[i]
		if m.Line <= 0 {
			continue
		}
		lines, ok := cache[m.Path]
		if !ok {
			rel := strings.TrimPrefix(m.Path, "/")
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err == nil {
				lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			}
			cache[m.Path] = lines
		}
		if len(lines) == 0 {
			continue
		}
		idx := m.Line - 1
		if idx < 0 || idx >= len(lines) {
			continue
		}
		start := idx - ctxLines
		if start < 0 {
			start = 0
		}
		if start < idx {
			before := make([]string, 0, idx-start)
			for k := start; k < idx; k++ {
				before = append(before, clipLine(lines[k]))
			}
			m.Before = before
		}
		end := idx + ctxLines
		if end >= len(lines) {
			end = len(lines) - 1
		}
		if end > idx {
			after := make([]string, 0, end-idx)
			for k := idx + 1; k <= end; k++ {
				after = append(after, clipLine(lines[k]))
			}
			m.After = after
		}
	}
}

func clipLine(line string) string {
	line = strings.TrimRight(line, "\r")
	if len(line) > 400 {
		return line[:400] + "..."
	}
	return line
}

func isBlockedName(name string) bool {
	switch name {
	case ".stache", ".git", ".gitignore", ".env", ".dev.vars", ".npmrc":
		return true
	}
	return strings.HasPrefix(name, ".stache-tmp-")
}

func validIncludePattern(include string) bool {
	trimmed := strings.TrimSpace(include)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, "\\\x00") {
		return false
	}
	lower := strings.ToLower(trimmed)
	return !strings.Contains(lower, ".stache") && !strings.Contains(lower, ".git") && !strings.Contains(lower, "..")
}

func grepWithRG(ctx context.Context, rgPath, root, startDir string, opts GrepOptions) ([]GrepMatch, bool, error) {
	args := []string{
		"--json",
		"--no-config",
		"--hidden",
		"--no-ignore",
	}
	if opts.Include != "" && validIncludePattern(opts.Include) {
		args = append(args, "--glob", opts.Include)
	}
	// Negative globs must come after the user include so exclusions always win.
	args = append(args,
		"--glob", "!.git",
		"--glob", "!.git/**",
		"--glob", "!.stache",
		"--glob", "!.stache/**",
		"--glob", "!.gitignore",
		"--glob", "!**/.env",
		"--glob", "!**/.dev.vars",
		"--glob", "!**/.npmrc",
	)
	if !opts.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if opts.Literal {
		args = append(args, "--fixed-strings")
	}
	args = append(args, "--", opts.Pattern, startDir)

	cmd := exec.CommandContext(ctx, rgPath, args...)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		// rg exits 1 when there are zero matches (not an error).
		if !(os.IsNotExist(err) || (isExitCode(err, 1, &exitErr))) {
			return grepFallback(ctx, root, startDir, opts)
		}
	}

	var matches []GrepMatch
	truncated := false
	seenFiles := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for sc.Scan() {
		var msg struct {
			Type string `json:"type"`
			Data struct {
				Path struct {
					Text string `json:"text"`
				} `json:"path"`
				Lines struct {
					Text string `json:"text"`
				} `json:"lines"`
				LineNumber int `json:"line_number"`
			} `json:"data"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.Type != "match" {
			continue
		}
		rel, err := filepath.Rel(root, msg.Data.Path.Text)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "..") {
			continue
		}
		if _, err := store.CleanPath(rel, false); err != nil {
			continue
		}
		fullPath := "/" + rel
		if opts.FilesOnly {
			if seenFiles[fullPath] {
				continue
			}
			seenFiles[fullPath] = true
			if len(matches) >= opts.Limit {
				truncated = true
				break
			}
			matches = append(matches, GrepMatch{Path: fullPath})
			continue
		}
		if len(matches) >= opts.Limit {
			truncated = true
			break
		}
		text := clipLine(strings.TrimRight(msg.Data.Lines.Text, "\r\n"))
		matches = append(matches, GrepMatch{
			Path: fullPath,
			Line: msg.Data.LineNumber,
			Text: text,
		})
	}
	return matches, truncated, nil
}

func isExitCode(err error, code int, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return ee.ExitCode() == code
	}
	return false
}

func grepFallback(ctx context.Context, root, startDir string, opts GrepOptions) ([]GrepMatch, bool, error) {
	pat := opts.Pattern
	if opts.Literal {
		pat = regexp.QuoteMeta(pat)
	}
	if !opts.CaseSensitive {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, false, err
	}

	var matches []GrepMatch
	truncated := false
	err = filepath.WalkDir(startDir, func(abs string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if isBlockedName(name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if opts.Include != "" {
			if !validIncludePattern(opts.Include) {
				return nil
			}
			if ok, _ := path.Match(opts.Include, name); !ok {
				return nil
			}
		}
		info, err := d.Info()
		if err != nil || info.Size() > 2<<20 {
			return nil
		}
		data, err := os.ReadFile(abs)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if _, err := store.CleanPath(rel, false); err != nil {
			return nil
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := sc.Text()
			if re.MatchString(line) {
				if len(matches) >= opts.Limit {
					truncated = true
					return fs.SkipAll
				}
				if opts.FilesOnly {
					matches = append(matches, GrepMatch{Path: "/" + rel})
					return nil
				}
				matches = append(matches, GrepMatch{
					Path: "/" + rel,
					Line: lineNo,
					Text: clipLine(line),
				})
			}
		}
		return nil
	})
	if err != nil && err != fs.SkipAll {
		return nil, false, err
	}
	return matches, truncated, nil
}

func compileGlob(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(pattern[i])
		default:
			b.WriteByte(pattern[i])
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
