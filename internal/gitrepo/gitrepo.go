package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/store"
)

var (
	ErrDisabled        = errors.New("git binary is unavailable")
	ErrNotRepo         = errors.New("not a git repository")
	ErrBadRef          = errors.New("invalid git branch or ref")
	ErrNotFound        = errors.New("path not found in git tree")
	ErrTooLarge        = errors.New("file exceeds maximum size")
	ErrNotRegular      = errors.New("not a regular file")
	ErrRequestTooLarge = errors.New("git request body exceeds maximum size")
)

// MaxHTTPBodyBytes caps spooled Smart HTTP request bodies (pushes and fetches).
const MaxHTTPBodyBytes int64 = 256 << 20 // 256 MiB

const runtimeExcludeHeader = "# stache runtime files"

var runtimeExcludePatterns = []string{
	".stache/state.db",
	".stache/state.db-*",
	"**/.stache/state.db",
	"**/.stache/state.db-*",
	"**/.stache-tmp-*",
	".stache-tmp-*",
	"*.sqlite-journal",
	"*.sqlite-wal",
	"*.sqlite-shm",
	"*.db-journal",
	"*.db-wal",
	"*.db-shm",
}

// runtimeExcludePathspecs mirrors runtimeExcludePatterns for git add/status so
// runtime files stay excluded even if a tracked .gitignore negates them.
var runtimeExcludePathspecs = []string{
	":(exclude,glob).stache/state.db",
	":(exclude,glob).stache/state.db-*",
	":(exclude,glob)**/.stache/state.db",
	":(exclude,glob)**/.stache/state.db-*",
	":(exclude,glob)**/.stache-tmp-*",
	":(exclude,glob).stache-tmp-*",
	":(exclude,glob)*.sqlite-journal",
	":(exclude,glob)*.sqlite-wal",
	":(exclude,glob)*.sqlite-shm",
	":(exclude,glob)*.db-journal",
	":(exclude,glob)*.db-wal",
	":(exclude,glob)*.db-shm",
}

func gitStatusPorcelain(ctx context.Context, repoDir string) (string, error) {
	args := append([]string{"status", "--porcelain", "--", "."}, runtimeExcludePathspecs...)
	return runGit(ctx, repoDir, nil, args...)
}

func gitAddAllExceptRuntime(ctx context.Context, repoDir string) error {
	args := append([]string{"add", "-A", "--", "."}, runtimeExcludePathspecs...)
	_, err := runGit(ctx, repoDir, nil, args...)
	return err
}

// InitOptions controls optional repository initialization behavior.
type InitOptions struct {
	// InitialCommit nil commits pre-existing files when HEAD is unborn,
	// true always creates an initial commit (even empty), and false leaves
	// HEAD unborn even when files exist.
	InitialCommit *bool
}

// InitResult reports what Init created.
type InitResult struct {
	InitialCommitCreated bool
}

type BranchInfo struct {
	Name      string `json:"name"`
	SHA       string `json:"sha"`
	Current   bool   `json:"current"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type RepoInfo struct {
	HeadBranch string       `json:"headBranch"`
	HeadSHA    string       `json:"headSha"`
	Dirty      bool         `json:"dirty"`
	Branches   []BranchInfo `json:"branches"`
}

type TreeEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Type  string `json:"type"` // "file" or "dir"
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

func Available() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func gitBin() (string, error) {
	p, err := exec.LookPath("git")
	if err != nil {
		return "", ErrDisabled
	}
	return p, nil
}

// IsRepoDir reports whether dir contains a .git directory or file.
func IsRepoDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

// FindRepo walks upward from rel toward the bucket root (inclusive) and returns
// the nearest directory containing .git.
func FindRepo(bucketRoot, rel string) (string, bool) {
	return findRepo(bucketRoot, rel, true)
}

// FindSubRepo walks upward from rel toward (but excluding) the bucket root,
// returning the nearest subfolder Git repository.
func FindSubRepo(bucketRoot, rel string) (string, bool) {
	return findRepo(bucketRoot, rel, false)
}

func findRepo(bucketRoot, rel string, includeRoot bool) (string, bool) {
	clean, err := store.CleanPath(rel, true)
	if err != nil {
		return "", false
	}
	cur := clean
	for {
		if cur == "" && !includeRoot {
			return "", false
		}
		dir := bucketRoot
		if cur != "" {
			dir = filepath.Join(bucketRoot, filepath.FromSlash(cur))
		}
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() && IsRepoDir(dir) {
			return cur, true
		}
		if cur == "" {
			return "", false
		}
		idx := strings.LastIndex(cur, "/")
		if idx < 0 {
			cur = ""
		} else {
			cur = cur[:idx]
		}
	}
}

func ValidateBranchName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 {
		return ErrBadRef
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") {
		return ErrBadRef
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") || strings.Contains(name, "\\") {
		return ErrBadRef
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '~' || r == '^' || r == ':' || r == '?' || r == '*' || r == '[' {
			return ErrBadRef
		}
	}
	return nil
}

// Init initializes a Git repository inside bucketRoot/rel (rel must be a subfolder)
// and configures it for HTTPS smart push with updateInstead.
func Init(ctx context.Context, bucketRoot, rel, defaultBranch string, opts *InitOptions) (InitResult, error) {
	var result InitResult
	clean, err := store.CleanPath(rel, false)
	if err != nil {
		return result, err
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if err := ValidateBranchName(defaultBranch); err != nil {
		return result, err
	}
	dir := filepath.Join(bucketRoot, filepath.FromSlash(clean))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return result, err
	}
	if !IsRepoDir(dir) {
		if _, err := runGit(ctx, dir, nil, "init", "-q", "-b", defaultBranch); err != nil {
			// Fallback for older git without -b
			if _, err2 := runGit(ctx, dir, nil, "init", "-q"); err2 != nil {
				return result, fmt.Errorf("git init: %w", err)
			}
			_, _ = runGit(ctx, dir, nil, "symbolic-ref", "HEAD", "refs/heads/"+defaultBranch)
		}
	}
	if err := EnsureHTTPConfig(ctx, dir); err != nil {
		return result, err
	}
	// If HEAD is unborn, optionally create an initial commit. Default behavior
	// commits pre-existing files; empty folders stay unborn.
	if _, err := runGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		wantCommit := true
		forceEmpty := false
		if opts != nil && opts.InitialCommit != nil {
			wantCommit = *opts.InitialCommit
			forceEmpty = *opts.InitialCommit
		}
		if wantCommit {
			status, err := gitStatusPorcelain(ctx, dir)
			if err == nil && strings.TrimSpace(status) != "" {
				if err := gitAddAllExceptRuntime(ctx, dir); err == nil {
					if _, err := runGit(ctx, dir, nil, "commit", "-q", "-m", "Initial commit"); err == nil {
						result.InitialCommitCreated = true
					}
				}
			} else if err == nil && forceEmpty {
				if _, err := runGit(ctx, dir, nil, "commit", "-q", "--allow-empty", "-m", "Initial commit"); err == nil {
					result.InitialCommitCreated = true
				}
			}
		}
	}
	return result, nil
}

// EnsureRuntimeExcludes writes Stache runtime ignore patterns into the
// repo-local .git/info/exclude file idempotently so a pushed .gitignore cannot
// accidentally track runtime SQLite/temp files.
func EnsureRuntimeExcludes(ctx context.Context, repoDir string) error {
	if !IsRepoDir(repoDir) {
		return ErrNotRepo
	}
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	gitDir := strings.TrimSpace(out)
	if gitDir == "" {
		return ErrNotRepo
	}
	excludePath := filepath.Join(gitDir, "info", "exclude")
	existing, err := os.ReadFile(excludePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(existing), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, p := range runtimeExcludePatterns {
		if !have[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	var b strings.Builder
	if len(existing) > 0 {
		b.Write(existing)
		if !strings.HasSuffix(string(existing), "\n") {
			b.WriteByte('\n')
		}
	}
	if !have[runtimeExcludeHeader] {
		b.WriteString(runtimeExcludeHeader + "\n")
	}
	for _, p := range missing {
		b.WriteString(p + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(excludePath, []byte(b.String()), 0o644)
}

// EnsureHTTPConfig configures a Git repo so HTTPS smart push updates the
// checked-out working tree cleanly when pushing to the current branch.
func EnsureHTTPConfig(ctx context.Context, repoDir string) error {
	if !IsRepoDir(repoDir) {
		return ErrNotRepo
	}
	configs := [][2]string{
		{"receive.denyCurrentBranch", "updateInstead"},
		{"http.receivepack", "true"},
		{"http.uploadpack", "true"},
		{"user.name", "stache"},
		{"user.email", "stache@localhost"},
	}
	for _, kv := range configs {
		if _, err := runGit(ctx, repoDir, nil, "config", kv[0], kv[1]); err != nil {
			return fmt.Errorf("git config %s: %w", kv[0], err)
		}
	}
	return EnsureRuntimeExcludes(ctx, repoDir)
}

// CommitDirty stages and commits any uncommitted changes in repoDir.
// Returns (true, nil) if a commit was created.
func CommitDirty(ctx context.Context, repoDir, authorName, authorEmail, message string) (bool, error) {
	if !IsRepoDir(repoDir) {
		return false, ErrNotRepo
	}
	if err := EnsureRuntimeExcludes(ctx, repoDir); err != nil {
		return false, err
	}
	out, err := gitStatusPorcelain(ctx, repoDir)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(out) == "" {
		return false, nil
	}
	if err := gitAddAllExceptRuntime(ctx, repoDir); err != nil {
		return false, err
	}
	if strings.TrimSpace(message) == "" {
		message = "stache: web/api edits"
	}
	if strings.TrimSpace(authorName) == "" {
		authorName = "stache"
	}
	if strings.TrimSpace(authorEmail) == "" {
		authorEmail = "stache@localhost"
	}
	env := []string{
		"GIT_AUTHOR_NAME=" + authorName,
		"GIT_AUTHOR_EMAIL=" + authorEmail,
		"GIT_COMMITTER_NAME=" + authorName,
		"GIT_COMMITTER_EMAIL=" + authorEmail,
	}
	if _, err := runGit(ctx, repoDir, env, "commit", "-q", "-m", message); err != nil {
		if strings.Contains(err.Error(), "nothing to commit") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Info returns the current branch, HEAD sha, dirty flag, and local branches.
func Info(ctx context.Context, repoDir string) (RepoInfo, error) {
	if !IsRepoDir(repoDir) {
		return RepoInfo{}, ErrNotRepo
	}
	var info RepoInfo
	if b, err := runGit(ctx, repoDir, nil, "symbolic-ref", "--short", "HEAD"); err == nil {
		info.HeadBranch = strings.TrimSpace(b)
	}
	if sha, err := runGit(ctx, repoDir, nil, "rev-parse", "--short", "HEAD"); err == nil {
		info.HeadSHA = strings.TrimSpace(sha)
	}
	if st, err := gitStatusPorcelain(ctx, repoDir); err == nil {
		info.Dirty = strings.TrimSpace(st) != ""
	}
	out, err := runGit(ctx, repoDir, nil,
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname:short)\t%(objectname:short)\t%(committerdate:unix)",
		"refs/heads",
	)
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) < 2 {
				continue
			}
			bi := BranchInfo{
				Name:    parts[0],
				SHA:     parts[1],
				Current: parts[0] == info.HeadBranch,
			}
			if len(parts) == 3 {
				if sec, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64); err == nil {
					bi.UpdatedAt = time.Unix(sec, 0).UTC().Format(time.RFC3339)
				}
			}
			info.Branches = append(info.Branches, bi)
		}
	}
	if info.Branches == nil {
		info.Branches = []BranchInfo{}
	}
	return info, nil
}

func isBlockedName(name string) bool {
	return name == ".git" || name == ".stache" || name == ".gitignore" || name == ".env" || name == ".dev.vars" || name == ".npmrc" || strings.HasPrefix(name, ".stache-tmp-")
}

// ListTree lists directory entries at subPath inside branch (refs/heads/<branch>).
// bucketPrefix is the repo's bucket-relative path (e.g. "robot-arm-sim/code") used
// to build full bucket-relative paths in the returned entries.
func ListTree(ctx context.Context, repoDir, branch, subPath, bucketPrefix string) ([]TreeEntry, error) {
	if !IsRepoDir(repoDir) {
		return nil, ErrNotRepo
	}
	if err := ValidateBranchName(branch); err != nil {
		return nil, err
	}
	cleanSub, err := store.CleanPath(subPath, true)
	if err != nil {
		return nil, err
	}
	ref := "refs/heads/" + branch
	if _, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return nil, ErrBadRef
	}
	treeSpec := ref + "^{tree}"
	if cleanSub != "" {
		treeSpec = ref + ":" + cleanSub
	}
	if typ, err := runGit(ctx, repoDir, nil, "cat-file", "-t", treeSpec); err != nil || strings.TrimSpace(typ) != "tree" {
		return nil, ErrNotFound
	}
	out, err := runGitRaw(ctx, repoDir, nil, "ls-tree", "-z", "-l", treeSpec)
	if err != nil {
		return nil, err
	}
	var entries []TreeEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx < 0 {
			continue
		}
		meta := strings.Fields(string(rec[:tabIdx]))
		name := string(rec[tabIdx+1:])
		if len(meta) < 4 || name == "" || isBlockedName(name) {
			continue
		}
		mode, objType, sizeStr := meta[0], meta[1], meta[3]
		// Skip symlinks (120000) and submodules/gitlinks (160000).
		if mode == "120000" || mode == "160000" {
			continue
		}
		isDir := objType == "tree"
		if !isDir && objType != "blob" {
			continue
		}
		var size int64
		if !isDir && sizeStr != "-" {
			size, _ = strconv.ParseInt(sizeStr, 10, 64)
		}
		relInRepo := name
		if cleanSub != "" {
			relInRepo = cleanSub + "/" + name
		}
		fullPath := relInRepo
		if bucketPrefix != "" {
			fullPath = bucketPrefix + "/" + relInRepo
		}
		typ := "file"
		if isDir {
			typ = "dir"
		}
		entries = append(entries, TreeEntry{
			Name:  name,
			Path:  "/" + fullPath,
			Type:  typ,
			IsDir: isDir,
			Size:  size,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	if entries == nil {
		entries = []TreeEntry{}
	}
	return entries, nil
}

// ReadFile reads a regular file blob at subPath on refs/heads/<branch>.
func ReadFile(ctx context.Context, repoDir, branch, subPath string, maxBytes int64) ([]byte, error) {
	if !IsRepoDir(repoDir) {
		return nil, ErrNotRepo
	}
	if err := ValidateBranchName(branch); err != nil {
		return nil, err
	}
	cleanSub, err := store.CleanPath(subPath, false)
	if err != nil {
		return nil, err
	}
	ref := "refs/heads/" + branch
	if _, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return nil, ErrBadRef
	}
	out, err := runGitRaw(ctx, repoDir, nil, "ls-tree", "-z", "-l", ref, "--", cleanSub)
	if err != nil {
		return nil, err
	}
	recs := bytes.Split(out, []byte{0})
	if len(recs) == 0 || len(recs[0]) == 0 {
		return nil, ErrNotFound
	}
	tabIdx := bytes.IndexByte(recs[0], '\t')
	if tabIdx < 0 {
		return nil, ErrNotFound
	}
	meta := strings.Fields(string(recs[0][:tabIdx]))
	if len(meta) < 4 {
		return nil, ErrNotFound
	}
	mode, objType, objSHA, sizeStr := meta[0], meta[1], meta[2], meta[3]
	if mode == "120000" || objType != "blob" {
		return nil, ErrNotRegular
	}
	size, _ := strconv.ParseInt(sizeStr, 10, 64)
	if maxBytes > 0 && size > maxBytes {
		return nil, ErrTooLarge
	}
	return runGitRaw(ctx, repoDir, nil, "cat-file", "blob", objSHA)
}

// ValidateGitSubPath checks that subPath is a safe Git Smart HTTP endpoint path
// (e.g. /info/refs, /git-upload-pack, /git-receive-pack, /HEAD, /objects/...).
func ValidateGitSubPath(subPath string) (string, bool) {
	if !strings.HasPrefix(subPath, "/") {
		return "", false
	}
	cleaned := path.Clean(subPath)
	if cleaned != subPath && cleaned+"/" != subPath {
		return "", false
	}
	if strings.Contains(subPath, "..") || strings.ContainsRune(subPath, 0) {
		return "", false
	}
	switch {
	case subPath == "/info/refs",
		subPath == "/git-upload-pack",
		subPath == "/git-receive-pack",
		subPath == "/HEAD",
		strings.HasPrefix(subPath, "/objects/"):
		return subPath, true
	default:
		return "", false
	}
}

// ServeHTTPBackend serves a Git Smart HTTP request for repoDir via `git http-backend`.
func ServeHTTPBackend(w http.ResponseWriter, r *http.Request, repoDir, gitSubPath, remoteUser string) error {
	bin, err := gitBin()
	if err != nil {
		return err
	}
	if !IsRepoDir(repoDir) {
		return ErrNotRepo
	}
	if _, ok := ValidateGitSubPath(gitSubPath); !ok {
		return ErrNotFound
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return err
	}
	projectRoot := filepath.Dir(absRepo)
	pathInfo := "/" + filepath.Base(absRepo) + gitSubPath

	env := []string{
		"GIT_PROJECT_ROOT=" + projectRoot,
		"GIT_HTTP_EXPORT_ALL=1",
		"PATH_INFO=" + pathInfo,
	}
	if remoteUser != "" {
		env = append(env, "REMOTE_USER="+remoteUser)
	}
	// Preserve Git protocol v2 header if present.
	if proto := r.Header.Get("Git-Protocol"); proto != "" {
		env = append(env, "HTTP_GIT_PROTOCOL="+proto)
	}

	if r.Method == http.MethodPost && r.ContentLength > MaxHTTPBodyBytes {
		return ErrRequestTooLarge
	}
	if r.Method == http.MethodPost && (len(r.TransferEncoding) > 0 || r.ContentLength < 0) {
		spooled, cleanup, err := spoolRequestBody(r, MaxHTTPBodyBytes)
		if err != nil {
			return err
		}
		defer cleanup()
		r = spooled
	}

	h := &cgi.Handler{
		Path: bin,
		Args: []string{"http-backend"},
		Dir:  absRepo,
		Env:  env,
	}
	h.ServeHTTP(w, r)
	return nil
}

func spoolRequestBody(r *http.Request, limit int64) (*http.Request, func(), error) {
	f, err := os.CreateTemp("", "stache-git-body-*")
	if err != nil {
		return nil, nil, err
	}
	_ = f.Chmod(0o600)
	name := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(name)
	}
	var src io.Reader = r.Body
	if src == nil {
		src = strings.NewReader("")
	}
	n, err := io.Copy(f, io.LimitReader(src, limit+1))
	if err != nil {
		cleanup()
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || n > limit {
			return nil, nil, ErrRequestTooLarge
		}
		return nil, nil, err
	}
	if n > limit {
		cleanup()
		return nil, nil, ErrRequestTooLarge
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, err
	}
	r2 := r.Clone(r.Context())
	r2.Body = f
	r2.ContentLength = n
	r2.TransferEncoding = nil
	r2.Header.Del("Transfer-Encoding")
	return r2, cleanup, nil
}

func runGit(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	b, err := runGitRaw(ctx, dir, extraEnv, args...)
	return string(b), err
}

func runGitRaw(ctx context.Context, dir string, extraEnv []string, args ...string) ([]byte, error) {
	bin, err := gitBin()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}
