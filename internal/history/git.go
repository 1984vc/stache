package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/1984vc/1984-stache/internal/fslock"
	"github.com/1984vc/1984-stache/internal/store"
)

var (
	ErrDisabled = errors.New("git history is disabled or git binary is unavailable")
	ErrBadSHA   = errors.New("invalid commit sha")
	shaRe       = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
)

const defaultGitIgnore = `# Stache runtime SQLite databases and temp files (never commit)
.stache/app.db
.stache/app.db-*
**/.stache/state.db
**/.stache/state.db-*
**/.stache-tmp-*
.stache-tmp-*
*.sqlite-journal
*.sqlite-wal
*.sqlite-shm
*.db-journal
*.db-wal
*.db-shm
`

type Entry struct {
	SHA       string `json:"sha"`
	ShortSHA  string `json:"shortSha"`
	Timestamp string `json:"timestamp"`
	Message   string `json:"message"`
}

type Manager struct {
	root    string
	gitPath string
	enabled bool
	mu      sync.Mutex
}

func Open(root string) (*Manager, error) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return &Manager{root: root, enabled: false}, nil
	}
	m := &Manager{root: root, gitPath: gitPath, enabled: true}
	if err := m.ensureRepo(context.Background()); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Enabled() bool { return m != nil && m.enabled }

func (m *Manager) ensureRepo(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := os.Stat(filepath.Join(m.root, ".git")); errors.Is(err, os.ErrNotExist) {
		if _, err := m.runGit(ctx, "init", "-q"); err != nil {
			return fmt.Errorf("git init: %w", err)
		}
	}
	_, _ = m.runGit(ctx, "config", "user.name", "stache")
	_, _ = m.runGit(ctx, "config", "user.email", "stache@localhost")

	ignorePath := filepath.Join(m.root, ".gitignore")
	if err := ensureGitIgnore(ignorePath); err != nil {
		return err
	}
	return nil
}

// ensureGitIgnore creates .gitignore when missing and appends any new default
// ignore patterns to existing repositories (for example SQLite journal files).
func ensureGitIgnore(ignorePath string) error {
	raw, err := os.ReadFile(ignorePath)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(ignorePath, []byte(defaultGitIgnore), 0o644); err != nil {
			return fmt.Errorf("write .gitignore: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read .gitignore: %w", err)
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var add []string
	for _, line := range strings.Split(strings.TrimSpace(defaultGitIgnore), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || have[line] {
			continue
		}
		add = append(add, line)
	}
	if len(add) == 0 {
		return nil
	}
	content := string(raw)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += strings.Join(add, "\n") + "\n"
	if err := os.WriteFile(ignorePath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("update .gitignore: %w", err)
	}
	return nil
}

func (m *Manager) runGit(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, m.gitPath, append([]string{"-C", m.root}, args...)...)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(errBuf.String()))
	}
	return out.Bytes(), nil
}

// Commit stages all non-ignored filesystem changes and creates a commit if dirty.
func (m *Manager) Commit(ctx context.Context, message string) (string, bool, error) {
	if !m.Enabled() {
		return "", false, ErrDisabled
	}
	if strings.TrimSpace(message) == "" {
		message = "snapshot"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	unlock := fslock.Lock(m.root)
	defer unlock()

	if _, err := m.runGit(ctx, "add", "-A"); err != nil {
		return "", false, err
	}
	status, err := m.runGit(ctx, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	if len(bytes.TrimSpace(status)) == 0 {
		return "", false, nil
	}
	if _, err := m.runGit(ctx, "commit", "-q", "-m", message); err != nil {
		return "", false, err
	}
	shaOut, err := m.runGit(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", true, err
	}
	return strings.TrimSpace(string(shaOut)), true, nil
}

// StartAutoCommit runs periodic snapshots until ctx is cancelled, then performs
// one final snapshot on shutdown.
func (m *Manager) StartAutoCommit(ctx context.Context, interval time.Duration) {
	if !m.Enabled() || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_, _, _ = m.Commit(shutCtx, "auto: shutdown snapshot")
				cancel()
				return
			case <-ticker.C:
				_, _, _ = m.Commit(ctx, "auto: snapshot")
			}
		}
	}()
}

func (m *Manager) Log(ctx context.Context, rawPath string, limit int) ([]Entry, error) {
	if !m.Enabled() {
		return nil, ErrDisabled
	}
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	rel, err := store.CleanPath(rawPath, true)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	args := []string{"log", "-n", strconv.Itoa(limit), "--format=%H\x1f%aI\x1f%s"}
	if rel != "" {
		args = append(args, "--", rel)
	}
	out, err := m.runGit(ctx, args...)
	if err != nil {
		// Empty repo with no commits yet is not an error.
		if strings.Contains(err.Error(), "does not have any commits") {
			return []Entry{}, nil
		}
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	entries := make([]Entry, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 3)
		if len(parts) != 3 {
			continue
		}
		short := parts[0]
		if len(short) > 8 {
			short = short[:8]
		}
		entries = append(entries, Entry{
			SHA:       parts[0],
			ShortSHA:  short,
			Timestamp: parts[1],
			Message:   parts[2],
		})
	}
	return entries, nil
}

func (m *Manager) Show(ctx context.Context, sha, rawPath string) ([]byte, error) {
	if !m.Enabled() {
		return nil, ErrDisabled
	}
	if !shaRe.MatchString(sha) {
		return nil, ErrBadSHA
	}
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runGit(ctx, "show", sha+":"+rel)
}

// ResolveCommit resolves a commit-ish (HEAD or a hex SHA) to a full commit SHA.
func (m *Manager) ResolveCommit(ctx context.Context, rev string) (string, error) {
	if !m.Enabled() {
		return "", ErrDisabled
	}
	rev = strings.TrimSpace(rev)
	if rev == "" {
		rev = "HEAD"
	}
	if rev != "HEAD" && !shaRe.MatchString(rev) {
		return "", ErrBadSHA
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out, err := m.runGit(ctx, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ParentCommit returns the first parent of sha, or ok=false for a root commit.
func (m *Manager) ParentCommit(ctx context.Context, sha string) (string, bool, error) {
	if !m.Enabled() {
		return "", false, ErrDisabled
	}
	if !shaRe.MatchString(sha) {
		return "", false, ErrBadSHA
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out, err := m.runGit(ctx, "rev-list", "--parents", "-n", "1", sha)
	if err != nil {
		return "", false, err
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return "", false, nil
	}
	return fields[1], true, nil
}

// LatestCommitForPath returns the most recent commit that touched rawPath.
func (m *Manager) LatestCommitForPath(ctx context.Context, rawPath string) (string, error) {
	if !m.Enabled() {
		return "", ErrDisabled
	}
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out, err := m.runGit(ctx, "log", "-n", "1", "--format=%H", "--", rel)
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ShowOptional returns the file bytes at sha, or ok=false when the path did
// not exist in that commit.
func (m *Manager) ShowOptional(ctx context.Context, sha, rawPath string) ([]byte, bool, error) {
	if !m.Enabled() {
		return nil, false, ErrDisabled
	}
	if !shaRe.MatchString(sha) {
		return nil, false, ErrBadSHA
	}
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.runGit(ctx, "cat-file", "-e", sha+"^{commit}"); err != nil {
		return nil, false, err
	}
	if _, err := m.runGit(ctx, "cat-file", "-e", sha+":"+rel); err != nil {
		return nil, false, nil
	}
	data, err := m.runGit(ctx, "show", sha+":"+rel)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func (m *Manager) Restore(ctx context.Context, sha, rawPath string) (string, error) {
	if !m.Enabled() {
		return "", ErrDisabled
	}
	if !shaRe.MatchString(sha) {
		return "", ErrBadSHA
	}
	rel, err := store.CleanPath(rawPath, false)
	if err != nil {
		return "", err
	}
	// Snapshot current state before restoring so nothing is ever lost.
	_, _, _ = m.Commit(ctx, "auto: pre-restore snapshot")

	m.mu.Lock()
	unlock := fslock.Lock(m.root)
	if _, err := m.runGit(ctx, "checkout", sha, "--", rel); err != nil {
		unlock()
		m.mu.Unlock()
		return "", err
	}
	unlock()
	m.mu.Unlock()

	short := sha
	if len(short) > 8 {
		short = short[:8]
	}
	newSHA, _, err := m.Commit(ctx, fmt.Sprintf("restore /%s to %s", rel, short))
	return newSHA, err
}
