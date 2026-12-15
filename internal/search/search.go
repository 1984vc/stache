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

	"github.com/1984vc/1984-stache/internal/store"
)

type GrepOptions struct {
	Pattern       string
	BasePath      string
	Include       string
	CaseSensitive bool
	Literal       bool
	Limit         int
}

type GrepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func Glob(st *store.Store, basePath, pattern string, limit int) ([]string, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	baseRel, err := store.CleanPath(basePath, true)
	if err != nil {
		return nil, err
	}
	startDir := st.Root()
	if baseRel != "" {
		startDir = filepath.Join(st.Root(), filepath.FromSlash(baseRel))
	}
	pattern = strings.TrimPrefix(strings.TrimSpace(pattern), "/")
	if pattern == "" {
		pattern = "**/*"
	}
	re, err := compileGlob(pattern)
	if err != nil {
		return nil, err
	}

	var matches []string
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
			matches = append(matches, "/"+fullRel)
			if len(matches) >= limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil && err != fs.SkipAll {
		return nil, err
	}
	sort.Strings(matches)
	return matches, nil
}

func Grep(ctx context.Context, st *store.Store, opts GrepOptions) ([]GrepMatch, bool, error) {
	if opts.Limit <= 0 || opts.Limit > 500 {
		opts.Limit = 100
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

	if rgPath, err := exec.LookPath("rg"); err == nil {
		return grepWithRG(ctx, rgPath, st.Root(), startDir, opts)
	}
	return grepFallback(ctx, st.Root(), startDir, opts)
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
		if len(matches) >= opts.Limit {
			truncated = true
			break
		}
		text := strings.TrimRight(msg.Data.Lines.Text, "\r\n")
		if len(text) > 400 {
			text = text[:400] + "..."
		}
		matches = append(matches, GrepMatch{
			Path: "/" + rel,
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
				if len(line) > 400 {
					line = line[:400] + "..."
				}
				matches = append(matches, GrepMatch{
					Path: "/" + rel,
					Line: lineNo,
					Text: line,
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
