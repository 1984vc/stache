package store

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	metaDirName   = ".stache"
	shareFile     = "share.json"
	sharesDirName = "shares"
	stateDBName   = "state.db"
)

var (
	ErrInvalidPath   = errors.New("invalid path")
	ErrNotFound      = errors.New("not found")
	ErrExists        = errors.New("already exists")
	ErrNotEmpty      = errors.New("directory is not empty")
	ErrNestedShare   = errors.New("shares cannot be nested")
	ErrBadRequest    = errors.New("bad request")
	ErrCaseCollision = errors.New("case_collision")
)

type CaseCollisionError struct {
	Requested string
	Existing  string
}

func (e *CaseCollisionError) Error() string {
	return fmt.Sprintf("path %q conflicts with existing %q (differs only in letter case); use %q instead", e.Requested, e.Existing, e.Existing)
}

func (e *CaseCollisionError) Unwrap() error { return ErrCaseCollision }

var slugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,62}[a-z0-9])?$`)

type Access struct {
	Public  bool     `json:"public"`
	Members bool     `json:"members"`
	Emails  []string `json:"emails"`
	Roles   []string `json:"roles"`
	Write   bool     `json:"write,omitempty"`
}

type StateConfig struct {
	Enabled  bool    `json:"enabled"`
	MaxBytes int     `json:"maxBytes"`
	Write    *Access `json:"write"`
}

type CSP struct {
	Mode         string   `json:"mode"`
	ScriptHashes []string `json:"scriptHashes"`
	Connect      []string `json:"connect"`
	Images       []string `json:"images"`
}

type Share struct {
	SchemaVersion int    `json:"schemaVersion"`
	Slug          string `json:"slug"`
	Token         string `json:"token,omitempty"`
	Path          string `json:"-"`
	Anchor        string `json:"-"`
	Anchored      bool   `json:"-"`
	storageRel    string
	File          string      `json:"file,omitempty"`
	Title         string      `json:"title"`
	Description   string      `json:"description"`
	Kind          string      `json:"kind"`
	Entry         string      `json:"entry"`
	EntryMode     string      `json:"entryMode"`
	Tags          []string    `json:"tags"`
	Access        Access      `json:"access"`
	State         StateConfig `json:"state"`
	CSP           CSP         `json:"csp"`
	CreatedAt     string      `json:"createdAt"`
	UpdatedAt     string      `json:"updatedAt"`
}

// IsFile reports whether this share is scoped to a single file rather than a
// directory subtree.
func (sh *Share) IsFile() bool { return sh != nil && sh.File != "" }

func isBase36Token(s string) bool {
	if len(s) != shareSlugSuffixLen {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'z')) {
			return false
		}
	}
	return true
}

// TokenValue returns the share's public URL token (12-char base36). Older
// share files without an explicit token fall back to the 12-char suffix of
// their auto-generated slug, then to the slug itself for custom slugs.
func (sh *Share) TokenValue() string {
	if sh == nil {
		return ""
	}
	if t := strings.TrimSpace(sh.Token); t != "" {
		return t
	}
	slug := strings.TrimSpace(sh.Slug)
	if i := strings.LastIndexByte(slug, '-'); i > 0 {
		suffix := slug[i+1:]
		if isBase36Token(suffix) {
			return suffix
		}
	}
	return slug
}

func (sh *Share) anchorPath() string {
	if sh == nil {
		return ""
	}
	if sh.Anchored {
		return sh.Anchor
	}
	if sh.File != "" {
		return parentPath(sh.Path)
	}
	return sh.Path
}

type ShareInput struct {
	Slug        *string      `json:"slug"`
	File        *string      `json:"file"`
	New         bool         `json:"new,omitempty"`
	Exact       bool         `json:"exact"`
	Title       *string      `json:"title"`
	Description *string      `json:"description"`
	Entry       *string      `json:"entry"`
	EntryMode   *string      `json:"entryMode"`
	Kind        *string      `json:"kind"`
	Tags        *[]string    `json:"tags"`
	Access      *Access      `json:"access"`
	Public      *bool        `json:"public"`
	State       *StateConfig `json:"state"`
	CSP         *CSP         `json:"csp"`
}

type Entry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Type        string `json:"type"`
	Size        int64  `json:"size,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	ModTime     string `json:"updatedAt,omitempty"`
	Share       string `json:"share,omitempty"`
}

type Stat struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Type        string `json:"type"`
	Size        int64  `json:"size,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	ModTime     string `json:"updatedAt,omitempty"`
	Share       string `json:"share,omitempty"`
}

type Store struct {
	root      string
	opMu      sync.Mutex
	mu        sync.RWMutex
	bySlug    map[string]*Share
	byPath    map[string][]*Share
	evictHook func(absPrefix string)
}

func (s *Store) SetEvictHook(fn func(absPrefix string)) {
	s.mu.Lock()
	s.evictHook = fn
	s.mu.Unlock()
}

func (s *Store) evict(absPrefix string) {
	s.mu.RLock()
	fn := s.evictHook
	s.mu.RUnlock()
	if fn != nil {
		fn(absPrefix)
	}
}

func New(root string) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		root:   abs,
		bySlug: map[string]*Share{},
		byPath: map[string][]*Share{},
	}
	if err := s.RefreshShares(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Root() string { return s.root }

// AbsPath resolves a store-relative path to an absolute filesystem path after
// validating it and rejecting symlinks.
func (s *Store) AbsPath(rel string) (string, error) {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return "", err
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return "", err
	}
	return s.absPath(rel), nil
}

// CleanPath validates and normalizes a slash-separated path relative to the
// filesystem root. The empty string is the root.
func CleanPath(raw string, allowRoot bool) (string, error) {
	return cleanPath(raw, allowRoot, false)
}

// CleanPathMeta validates a path for admin-only metadata access. It is identical
// to CleanPath except that '.stache' metadata directories are allowed.
func CleanPathMeta(raw string, allowRoot bool) (string, error) {
	return cleanPath(raw, allowRoot, true)
}

func cleanPath(raw string, allowRoot, allowMeta bool) (string, error) {
	value := strings.TrimSpace(raw)
	value = strings.TrimPrefix(value, "/")
	value = strings.TrimSuffix(value, "/")
	if value == "" {
		if allowRoot {
			return "", nil
		}
		return "", ErrInvalidPath
	}
	parts := strings.Split(value, "/")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", ErrInvalidPath
		}
		if (!allowMeta && part == metaDirName) || part == ".env" || part == ".dev.vars" || part == ".npmrc" || part == ".git" {
			return "", ErrInvalidPath
		}
		if len(part) > 128 || strings.ContainsAny(part, "\\\x00\r\n") {
			return "", ErrInvalidPath
		}
		clean = append(clean, part)
	}
	out := strings.Join(clean, "/")
	if len(out) > 900 {
		return "", ErrInvalidPath
	}
	return out, nil
}

func (s *Store) absPath(rel string) string {
	if rel == "" {
		return s.root
	}
	return filepath.Join(s.root, filepath.FromSlash(rel))
}

// resolveSafe rejects symlinks anywhere along the existing path.
func (s *Store) resolveSafe(rel string) (string, error) {
	if rel == "" {
		return s.root, nil
	}
	current := s.root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return s.absPath(rel), nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", ErrInvalidPath
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("%w: /%s is a file", ErrExists, strings.Join(parts[:i+1], "/"))
		}
	}
	return current, nil
}

func (s *Store) statRel(rel string) (fs.FileInfo, error) {
	if rel == "" {
		return os.Stat(s.root)
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return nil, err
	}
	return os.Lstat(s.absPath(rel))
}

func (s *Store) Exists(rel string) bool {
	_, err := s.statRel(rel)
	return err == nil
}

func (s *Store) IsDir(rel string) bool {
	info, err := s.statRel(rel)
	return err == nil && info.IsDir()
}

func (s *Store) List(rel string) ([]Entry, error) {
	return s.list(rel, false)
}

// ListAdmin lists a directory for admins. Unlike List, it exposes the hidden
// '.stache' metadata directory so admins can inspect share settings and access.
func (s *Store) ListAdmin(rel string) ([]Entry, error) {
	return s.list(rel, true)
}

func (s *Store) list(rel string, allowMeta bool) ([]Entry, error) {
	rel, err := cleanPath(rel, true, allowMeta)
	if err != nil {
		return nil, err
	}
	dirPath, err := s.resolveSafe(rel)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(dirPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		name := item.Name()
		if name == ".git" || name == ".gitignore" || strings.HasPrefix(name, ".stache-tmp-") {
			continue
		}
		if name == metaDirName && !allowMeta {
			continue
		}
		if item.Type()&os.ModeSymlink != 0 {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		info, err := item.Info()
		if err != nil {
			continue
		}
		entry := Entry{
			Name:    name,
			Path:    childRel,
			ModTime: info.ModTime().UTC().Format(time.RFC3339Nano),
		}
		if info.IsDir() {
			entry.Type = "dir"
		} else {
			entry.Type = "file"
			entry.Size = info.Size()
			entry.ContentType = ContentTypeFor(name)
		}
		if share := s.ShareAtPath(childRel); share != nil {
			entry.Share = share.Slug
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Type != entries[j].Type {
			return entries[i].Type == "dir"
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

func (s *Store) Stat(rel string) (Stat, error) {
	return s.stat(rel, false)
}

// StatAdmin inspects a path for admins, including '.stache' metadata files.
func (s *Store) StatAdmin(rel string) (Stat, error) {
	return s.stat(rel, true)
}

func (s *Store) stat(rel string, allowMeta bool) (Stat, error) {
	rel, err := cleanPath(rel, true, allowMeta)
	if err != nil {
		return Stat{}, err
	}
	info, err := s.statRel(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Stat{}, ErrNotFound
		}
		return Stat{}, err
	}
	name := filepath.Base(rel)
	if rel == "" {
		name = "/"
	}
	out := Stat{
		Name:    name,
		Path:    "/" + rel,
		ModTime: info.ModTime().UTC().Format(time.RFC3339Nano),
	}
	if share := s.ShareAtPath(rel); share != nil {
		out.Share = share.Slug
	}
	if info.IsDir() {
		out.Type = "dir"
		return out, nil
	}
	out.Type = "file"
	out.Size = info.Size()
	out.ContentType = ContentTypeFor(info.Name())
	if sha, exists, err := fileSHA256(s.absPath(rel)); err == nil && exists {
		out.SHA256 = sha
	}
	return out, nil
}

func (s *Store) checkDirPath(rel string) error {
	if rel == "" {
		return nil
	}
	parts := strings.Split(rel, "/")
	curAbs := s.root
	curRel := ""
	for _, part := range parts {
		nextRel := part
		if curRel != "" {
			nextRel = curRel + "/" + part
		}
		nextAbs := filepath.Join(curAbs, part)
		info, err := os.Lstat(nextAbs)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return ErrInvalidPath
			}
			if !info.IsDir() {
				return fmt.Errorf("%w: /%s is a file", ErrExists, nextRel)
			}
			curAbs = nextAbs
			curRel = nextRel
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		entries, readErr := os.ReadDir(curAbs)
		if readErr == nil {
			for _, e := range entries {
				name := e.Name()
				if name != part && strings.EqualFold(name, part) {
					existingRel := name
					if curRel != "" {
						existingRel = curRel + "/" + name
					}
					return &CaseCollisionError{
						Requested: "/" + nextRel,
						Existing:  "/" + existingRel,
					}
				}
			}
		}
		// Remaining components do not exist yet, so they cannot collide with disk.
		break
	}
	return nil
}

func (s *Store) MkdirAll(rel string) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return err
	}
	if err := s.checkDirPath(rel); err != nil {
		return err
	}
	return os.MkdirAll(s.absPath(rel), 0o755)
}

func (s *Store) WriteFile(rel string, data []byte, contentType string) (Stat, error) {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return Stat{}, err
	}
	if s.IsDir(rel) {
		return Stat{}, ErrExists
	}
	parent := ""
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		parent = rel[:i]
	}
	if parent != "" {
		if err := s.MkdirAll(parent); err != nil {
			return Stat{}, err
		}
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return Stat{}, err
	}
	if contentType == "" {
		contentType = ContentTypeFor(rel)
	}
	if err := atomicWrite(s.absPath(rel), data, 0o644); err != nil {
		return Stat{}, err
	}
	return s.Stat(rel)
}

func (s *Store) ReadFile(rel string) ([]byte, error) {
	return s.readFile(rel, false)
}

// ReadFileAdmin reads a file for admins, including '.stache' metadata files.
func (s *Store) ReadFileAdmin(rel string) ([]byte, error) {
	return s.readFile(rel, true)
}

func (s *Store) readFile(rel string, allowMeta bool) ([]byte, error) {
	rel, err := cleanPath(rel, false, allowMeta)
	if err != nil {
		return nil, err
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.absPath(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return data, err
}

func (s *Store) OpenFile(rel string) (*os.File, fs.FileInfo, error) {
	return s.openFile(rel, false)
}

// OpenFileAdmin opens a file for admins, including '.stache' metadata files.
func (s *Store) OpenFileAdmin(rel string) (*os.File, fs.FileInfo, error) {
	return s.openFile(rel, true)
}

func (s *Store) openFile(rel string, allowMeta bool) (*os.File, fs.FileInfo, error) {
	rel, err := cleanPath(rel, false, allowMeta)
	if err != nil {
		return nil, nil, err
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return nil, nil, err
	}
	f, err := os.Open(s.absPath(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func (s *Store) ensureParentDir(rel string) error {
	parent := parentPath(rel)
	if parent == "" {
		return nil
	}
	return s.MkdirAll(parent)
}

func (s *Store) Move(from, to string) error {
	from, err := CleanPath(from, false)
	if err != nil {
		return err
	}
	to, err = CleanPath(to, false)
	if err != nil {
		return err
	}
	if to == from {
		return nil
	}
	if strings.HasPrefix(to+"/", from+"/") {
		return ErrBadRequest
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if !s.Exists(from) {
		return fmt.Errorf("%w: source /%s", ErrNotFound, from)
	}
	if s.Exists(to) {
		return ErrExists
	}
	if _, err := s.resolveSafe(from); err != nil {
		return err
	}
	if _, err := s.resolveSafe(to); err != nil {
		return err
	}
	info, err := os.Lstat(s.absPath(from))
	if err != nil {
		return err
	}
	var fileShares []*Share
	if !info.IsDir() {
		fileShares = s.fileSharesAt(from)
	}
	if err := s.ensureParentDir(to); err != nil {
		return err
	}
	s.evict(s.absPath(from))
	if err := os.Rename(s.absPath(from), s.absPath(to)); err != nil {
		return err
	}
	if !info.IsDir() {
		if len(fileShares) == 0 {
			return nil
		}
		oldAnchor := parentPath(from)
		destAnchor := parentPath(to)
		for _, sh := range fileShares {
			updated := *sh
			updated.Path = to
			updated.Anchor = destAnchor
			updated.Anchored = true
			updated.File = relWithinPath(destAnchor, to)
			updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			oldStorageRel := s.shareStorageRel(sh)
			storageRel := oldStorageRel
			if oldAnchor != destAnchor {
				if err := s.removeShareStorage(oldAnchor, oldStorageRel); err != nil {
					return err
				}
				storageRel = s.chooseShareStorageRel(destAnchor, updated.Slug)
			}
			if err := s.writeShareAt(&updated, storageRel); err != nil {
				return err
			}
		}
		return s.RefreshShares()
	}
	return s.RefreshShares()
}

func (s *Store) Copy(from, to string, recursive bool) error {
	from, err := CleanPath(from, false)
	if err != nil {
		return err
	}
	to, err = CleanPath(to, false)
	if err != nil {
		return err
	}
	if from == to || strings.HasPrefix(to+"/", from+"/") {
		return ErrBadRequest
	}
	if !s.Exists(from) {
		return fmt.Errorf("%w: source /%s", ErrNotFound, from)
	}
	if s.Exists(to) {
		return ErrExists
	}
	if _, err := s.resolveSafe(from); err != nil {
		return err
	}
	if _, err := s.resolveSafe(to); err != nil {
		return err
	}
	info, err := os.Lstat(s.absPath(from))
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := s.ensureParentDir(to); err != nil {
			return err
		}
		return copyFile(s.absPath(from), s.absPath(to))
	}
	if !recursive {
		entries, err := s.List(from)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return ErrNotEmpty
		}
	}
	if err := s.ensureParentDir(to); err != nil {
		return err
	}
	return copyDir(s.absPath(from), s.absPath(to))
}

func (s *Store) Delete(rel string, recursive bool) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if _, err := s.resolveSafe(rel); err != nil {
		return err
	}
	info, err := os.Lstat(s.absPath(rel))
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		entries, err := os.ReadDir(s.absPath(rel))
		if err != nil {
			return err
		}
		visible := 0
		for _, e := range entries {
			if e.Name() != metaDirName {
				visible++
			}
		}
		if visible > 0 && !recursive {
			return ErrNotEmpty
		}
		s.evict(s.absPath(rel))
		if err := os.RemoveAll(s.absPath(rel)); err != nil {
			return err
		}
		// Single-file shares anchored above the deleted directory may still
		// reference files inside it; remove their metadata too.
		if err := s.removeDescendantFileShareStorage(rel); err != nil {
			return err
		}
	} else {
		if err := os.Remove(s.absPath(rel)); err != nil {
			return err
		}
	}
	if !info.IsDir() {
		if err := s.removeFileShareStorage(rel); err != nil {
			return err
		}
		return s.RefreshShares()
	}
	return s.RefreshShares()
}

func parentPath(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return ""
}

func atomicWrite(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".stache-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(to), ".stache-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, info.Mode().Perm())
	return os.Rename(tmpName, to)
}

func copyDir(from, to string) error {
	if err := os.MkdirAll(to, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == metaDirName || entry.Name() == ".git" || entry.Name() == ".gitignore" || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		src := filepath.Join(from, entry.Name())
		dst := filepath.Join(to, entry.Name())
		if entry.IsDir() {
			if err := copyDir(src, dst); err != nil {
				return err
			}
		} else {
			if err := copyFile(src, dst); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Shares
// ---------------------------------------------------------------------------

func (s *Store) RefreshShares() error {
	stores := map[string]*Share{}
	paths := map[string][]*Share{}
	err := filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			if d.Name() == metaDirName {
				rel, relErr := filepath.Rel(s.root, filepath.Dir(path))
				if relErr != nil {
					return filepath.SkipDir
				}
				rel = filepath.ToSlash(rel)
				if rel == "." {
					rel = ""
				}
				type candidate struct {
					storageRel string
					data       []byte
				}
				var candidates []candidate
				if data, readErr := os.ReadFile(filepath.Join(path, shareFile)); readErr == nil {
					candidates = append(candidates, candidate{storageRel: shareFile, data: data})
				}
				if entries, readErr := os.ReadDir(filepath.Join(path, sharesDirName)); readErr == nil {
					for _, entry := range entries {
						if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
							continue
						}
						data, fileErr := os.ReadFile(filepath.Join(path, sharesDirName, entry.Name()))
						if fileErr != nil {
							continue
						}
						candidates = append(candidates, candidate{
							storageRel: sharesDirName + "/" + entry.Name(),
							data:       data,
						})
					}
				}
				for _, cand := range candidates {
					var share Share
					if json.Unmarshal(cand.data, &share) != nil || !slugRe.MatchString(share.Slug) {
						continue
					}
					anchor := rel
					target := anchor
					valid := true
					if strings.TrimSpace(share.File) != "" {
						cleanFile, ferr := cleanPath(share.File, false, false)
						if ferr != nil {
							valid = false
						} else {
							share.File = cleanFile
							target = joinRelPath(anchor, cleanFile)
							info, statErr := os.Lstat(s.absPath(target))
							if statErr != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
								valid = false
							}
						}
					}
					if !valid {
						continue
					}
					share.Path = target
					share.Anchor = anchor
					share.Anchored = true
					share.storageRel = cand.storageRel
					if _, duplicate := stores[share.Slug]; duplicate {
						continue
					}
					copyShare := share
					stores[share.Slug] = &copyShare
					paths[target] = append(paths[target], &copyShare)
				}
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.bySlug = stores
	s.byPath = paths
	s.mu.Unlock()
	return nil
}

func joinRelPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (s *Store) Shares() []*Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Share, 0, len(s.bySlug))
	for _, share := range s.bySlug {
		copyShare := *share
		out = append(out, &copyShare)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// SharesAtPath returns every share anchored exactly at path.
func (s *Store) SharesAtPath(path string) []*Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byPath[path]
	out := make([]*Share, 0, len(list))
	for _, share := range list {
		copyShare := *share
		out = append(out, &copyShare)
	}
	return out
}

// ShareAtPath returns the first share anchored exactly at path. Multiple
// shares may coexist at one path; use SharesAtPath for authorization.
func (s *Store) ShareAtPath(path string) *Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if list := s.byPath[path]; len(list) > 0 {
		copyShare := *list[0]
		return &copyShare
	}
	return nil
}

// SharesForPath returns all shares covering rel, most specific first:
// shares exact at rel (single-file or directory), then directory shares on
// ancestor paths. File shares never cover descendants.
func (s *Store) SharesForPath(rel string) []*Share {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Share
	cur := rel
	for {
		for _, share := range s.byPath[cur] {
			if cur != rel && share.IsFile() {
				continue
			}
			copyShare := *share
			out = append(out, &copyShare)
		}
		if cur == "" {
			break
		}
		cur = parentPath(cur)
	}
	return out
}

// ShareForPath returns the most specific share covering rel, or nil when the
// path is not shared.
func (s *Store) ShareForPath(rel string) *Share {
	shares := s.SharesForPath(rel)
	if len(shares) == 0 {
		return nil
	}
	return shares[0]
}

func (s *Store) ResolveShare(pathOrSlug string) *Share {
	value := strings.TrimSpace(pathOrSlug)
	if value == "" {
		return nil
	}
	s.mu.RLock()
	if share, ok := s.bySlug[value]; ok {
		copyShare := *share
		s.mu.RUnlock()
		return &copyShare
	}
	if path, err := CleanPath(value, true); err == nil {
		if list := s.byPath[path]; len(list) > 0 {
			copyShare := *list[0]
			s.mu.RUnlock()
			return &copyShare
		}
	}
	s.mu.RUnlock()
	return nil
}

func (s *Store) StateDBPath(share *Share) string {
	return filepath.Join(s.absPath(share.anchorPath()), metaDirName, stateDBName)
}

func (s *Store) shareMetadataDir(path string) string {
	return filepath.Join(s.absPath(path), metaDirName)
}

func (s *Store) shareStorageRel(share *Share) string {
	if share != nil && strings.TrimSpace(share.storageRel) != "" {
		return share.storageRel
	}
	return shareFile
}

func (s *Store) shareStorageAbs(anchor, storageRel string) string {
	return filepath.Join(s.shareMetadataDir(anchor), filepath.FromSlash(storageRel))
}

// chooseShareStorageRel prefers the legacy .stache/share.json location when it
// is free, and otherwise places the share under .stache/shares/<slug>.json.
func (s *Store) chooseShareStorageRel(anchor, slug string) string {
	legacy := filepath.Join(s.shareMetadataDir(anchor), shareFile)
	if _, err := os.Stat(legacy); errors.Is(err, os.ErrNotExist) {
		return shareFile
	}
	return sharesDirName + "/" + slug + ".json"
}

func (s *Store) writeShareAt(share *Share, storageRel string) error {
	dir := filepath.Dir(s.shareStorageAbs(share.anchorPath(), storageRel))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(share, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := atomicWrite(s.shareStorageAbs(share.anchorPath(), storageRel), body, 0o644); err != nil {
		return err
	}
	share.storageRel = storageRel
	return nil
}

func (s *Store) removeShareStorage(anchor, storageRel string) error {
	if err := os.Remove(s.shareStorageAbs(anchor, storageRel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) fileSharesAt(rel string) []*Share {
	var out []*Share
	for _, sh := range s.SharesAtPath(rel) {
		if sh.IsFile() && sh.Path == rel {
			out = append(out, sh)
		}
	}
	return out
}

// removeFileShareStorage deletes metadata files for all single-file shares
// targeting rel. Callers hold opMu when appropriate and call RefreshShares.
func (s *Store) removeFileShareStorage(rel string) error {
	for _, sh := range s.fileSharesAt(rel) {
		if err := s.removeShareStorage(sh.anchorPath(), s.shareStorageRel(sh)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) removeDescendantFileShareStorage(rel string) error {
	prefix := rel + "/"
	for _, sh := range s.Shares() {
		if !sh.IsFile() {
			continue
		}
		if sh.Path == rel || strings.HasPrefix(sh.Path, prefix) {
			if err := s.removeShareStorage(sh.anchorPath(), s.shareStorageRel(sh)); err != nil {
				return err
			}
		}
	}
	return nil
}

func slugify(value string) string {
	value = strings.ToLower(value)
	var b strings.Builder
	lastDash := false
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-")
	}
	if out == "" {
		return "files"
	}
	return out
}

const shareSlugSuffixLen = 12

func randomBase36(n int) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	out := make([]byte, 0, n)
	buf := make([]byte, 32)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			continue
		}
		for _, b := range buf {
			if b >= 252 { // 252 = 7 * 36, avoids modulo bias
				continue
			}
			out = append(out, alphabet[int(b)%36])
			if len(out) == n {
				break
			}
		}
	}
	return string(out)
}

// AutoShareSlug returns a generated slug of the form
// <bucket>-<path>-<12-char base36 suffix>. Callers should check global
// uniqueness and retry if needed; collisions are vanishingly unlikely.
func AutoShareSlug(bucketSlug, target string) string {
	target = strings.Trim(target, "/")
	base := slugify(bucketSlug + "-" + target)
	if target == "" {
		base = slugify(strings.TrimSpace(bucketSlug) + "-root")
	}
	base = strings.Trim(base, "-")
	if base == "" {
		base = "files"
	}
	return base + "-" + randomBase36(shareSlugSuffixLen)
}

func autoShareSlugFromBase(base string) string {
	base = strings.Trim(slugify(base), "-")
	if base == "" {
		base = "files"
	}
	return base + "-" + randomBase36(shareSlugSuffixLen)
}

func overlaps(a, b string) bool {
	if a == b || a == "" || b == "" {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// ValidateSlug checks whether a bucket/share slug is syntactically valid.
func ValidateSlug(slug string) error { return validateSlug(slug) }

// Slugify converts a human label into a slug.
func Slugify(value string) string { return slugify(value) }

func validateSlug(slug string) error {
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("%w: slug must be lowercase letters, digits, dots, underscores or dashes", ErrBadRequest)
	}
	return nil
}

func applyShareInput(existing *Share, input ShareInput, actor string) *Share {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var share Share
	if existing != nil {
		share = *existing
		share.Tags = append([]string(nil), existing.Tags...)
		share.Access.Emails = append([]string(nil), existing.Access.Emails...)
		share.Access.Roles = append([]string(nil), existing.Access.Roles...)
		if existing.State.Write != nil {
			w := *existing.State.Write
			w.Emails = append([]string(nil), w.Emails...)
			w.Roles = append([]string(nil), w.Roles...)
			share.State.Write = &w
		}
		share.CSP.ScriptHashes = append([]string(nil), existing.CSP.ScriptHashes...)
		share.CSP.Connect = append([]string(nil), existing.CSP.Connect...)
		share.CSP.Images = append([]string(nil), existing.CSP.Images...)
	} else {
		share = Share{
			SchemaVersion: 1,
			Kind:          "auto",
			EntryMode:     "auto",
			Access:        Access{Members: true, Emails: []string{}, Roles: []string{}},
			State: StateConfig{
				Enabled:  true,
				MaxBytes: 256 * 1024,
				Write:    &Access{Emails: []string{actor}, Roles: []string{}},
			},
			CSP:       CSP{Mode: "artifact", ScriptHashes: []string{}, Connect: []string{}, Images: []string{}},
			CreatedAt: now,
		}
	}
	if input.Title != nil {
		share.Title = strings.TrimSpace(*input.Title)
	}
	if input.Description != nil {
		share.Description = strings.TrimSpace(*input.Description)
	}
	if input.Entry != nil {
		share.Entry = strings.TrimPrefix(*input.Entry, "/")
	}
	if input.EntryMode != nil {
		if *input.EntryMode != "auto" && *input.EntryMode != "pinned" {
			return nil
		}
		share.EntryMode = *input.EntryMode
	}
	if input.Kind != nil {
		switch *input.Kind {
		case "auto", "app", "markdown", "static", "file", "collection":
			share.Kind = *input.Kind
		default:
			return nil
		}
	}
	if input.Tags != nil {
		share.Tags = append([]string{}, (*input.Tags)...)
	}
	if input.Access != nil {
		share.Access = *input.Access
		share.Access.Emails = append([]string{}, input.Access.Emails...)
		share.Access.Roles = append([]string{}, input.Access.Roles...)
	}
	if input.Public != nil {
		share.Access.Public = *input.Public
	}
	if input.State != nil {
		share.State = *input.State
		if share.State.MaxBytes == 0 {
			share.State.MaxBytes = 256 * 1024
		}
	}
	if input.CSP != nil {
		share.CSP = *input.CSP
	}
	if strings.TrimSpace(share.Token) == "" {
		if existing != nil {
			share.Token = existing.TokenValue()
		} else {
			share.Token = randomBase36(shareSlugSuffixLen)
		}
	}
	share.UpdatedAt = now
	return &share
}

// ResolveShareTarget returns the canonical bucket-relative target path for a
// share request. When rawFile is set it is resolved relative to rawPath (which
// must be a directory); otherwise rawPath itself is the target.
func ResolveShareTarget(rawPath string, rawFile *string) (string, error) {
	base, err := CleanPath(rawPath, true)
	if err != nil {
		return "", err
	}
	if rawFile != nil && strings.TrimSpace(*rawFile) != "" {
		file, err := CleanPath(*rawFile, false)
		if err != nil {
			return "", err
		}
		return joinRelPath(base, file), nil
	}
	return base, nil
}

func relWithinPath(anchor, target string) string {
	if anchor == "" {
		return target
	}
	return strings.TrimPrefix(target, anchor+"/")
}

// SharePath creates or updates a share for a bucket path. If the path is a
// regular file (or ShareInput.File selects a file inside a directory), the
// share is scoped to that single file only; otherwise it covers the directory
// subtree. File shares store their metadata in the containing directory's
// .stache/share.json with a non-empty "file" field.
func (s *Store) SharePath(path string, input ShareInput, actor string) (Share, bool, error) {
	rawPath, err := CleanPath(path, true)
	if err != nil {
		return Share{}, false, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	var anchor, file, target string
	hasFileInput := input.File != nil && strings.TrimSpace(*input.File) != ""
	if hasFileInput {
		if !s.Exists(rawPath) {
			return Share{}, false, ErrNotFound
		}
		if !s.IsDir(rawPath) {
			return Share{}, false, fmt.Errorf("%w: file target requires a directory path", ErrBadRequest)
		}
		cleanFile, err := CleanPath(*input.File, false)
		if err != nil {
			return Share{}, false, err
		}
		anchor = rawPath
		file = cleanFile
		target = joinRelPath(anchor, file)
		if !s.Exists(target) {
			return Share{}, false, ErrNotFound
		}
		if s.IsDir(target) {
			return Share{}, false, fmt.Errorf("%w: /%s is a directory", ErrBadRequest, target)
		}
	} else if rawPath == "" || s.IsDir(rawPath) {
		anchor = rawPath
		target = rawPath
	} else if s.Exists(rawPath) {
		target = rawPath
		anchor = parentPath(rawPath)
		file = relWithinPath(anchor, target)
	} else {
		return Share{}, false, ErrNotFound
	}

	var existing *Share
	if !input.New {
		existing = s.ShareAtPath(target)
	}
	var slug string
	created := false
	if existing != nil {
		slug = existing.Slug
		if input.Slug != nil && strings.TrimSpace(*input.Slug) != "" && strings.TrimSpace(*input.Slug) != existing.Slug {
			candidate := strings.TrimSpace(*input.Slug)
			if err := validateSlug(candidate); err != nil {
				return Share{}, false, err
			}
			if s.ResolveShare(candidate) != nil {
				return Share{}, false, fmt.Errorf("%w: slug already exists", ErrExists)
			}
			slug = candidate
		}
		if hasFileInput {
			cleanExistingFile := existing.File
			if clean, err := CleanPath(*input.File, false); err == nil {
				cleanExistingFile = clean
			}
			if !existing.IsFile() || cleanExistingFile != existing.File {
				return Share{}, false, fmt.Errorf("%w: changing share target is not supported", ErrBadRequest)
			}
		}
	} else {
		created = true
		if input.Slug != nil && strings.TrimSpace(*input.Slug) != "" {
			slug = strings.TrimSpace(*input.Slug)
			if err := validateSlug(slug); err != nil {
				return Share{}, false, err
			}
			if s.ResolveShare(slug) != nil {
				return Share{}, false, fmt.Errorf("%w: slug already exists", ErrExists)
			}
		} else {
			base := slugify(filepath.Base(target))
			for i := 0; i < 10; i++ {
				candidate := autoShareSlugFromBase(base)
				if s.ResolveShare(candidate) == nil {
					slug = candidate
					break
				}
			}
			if slug == "" {
				slug = autoShareSlugFromBase(base)
			}
		}
	}
	share := applyShareInput(existing, input, actor)
	if share == nil {
		return Share{}, false, fmt.Errorf("%w: invalid share fields", ErrBadRequest)
	}
	if created {
		share.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	share.SchemaVersion = 1
	share.Slug = slug
	share.Path = target
	share.Anchor = anchor
	share.Anchored = true
	share.File = file
	if share.Title == "" {
		if base := filepath.Base(target); target != "" && base != "." {
			share.Title = base
		} else {
			share.Title = "Files"
		}
	}
	storageRel := shareFile
	if existing != nil {
		storageRel = s.shareStorageRel(existing)
		if strings.HasPrefix(storageRel, sharesDirName+"/") && share.Slug != existing.Slug {
			storageRel = sharesDirName + "/" + share.Slug + ".json"
		}
	}
	if created {
		storageRel = s.chooseShareStorageRel(anchor, share.Slug)
	}
	oldStorageRel := ""
	if existing != nil {
		oldStorageRel = s.shareStorageRel(existing)
	}
	if err := s.writeShareAt(share, storageRel); err != nil {
		return Share{}, false, err
	}
	if oldStorageRel != "" && oldStorageRel != storageRel {
		if err := s.removeShareStorage(anchor, oldStorageRel); err != nil {
			return Share{}, false, err
		}
	}
	if err := s.RefreshShares(); err != nil {
		return Share{}, false, err
	}
	return *s.ResolveShare(slug), created, nil
}

// ShareDirectory creates or updates a directory share. It is kept for callers
// that explicitly share directories; SharePath also handles single files.
func (s *Store) ShareDirectory(path string, input ShareInput, actor string) (Share, bool, error) {
	clean, err := CleanPath(path, true)
	if err != nil {
		return Share{}, false, err
	}
	if !s.IsDir(clean) {
		return Share{}, false, ErrNotFound
	}
	return s.SharePath(path, input, actor)
}

func (s *Store) UpdateShare(pathOrSlug string, input ShareInput, actor string) (Share, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	existing := s.ResolveShare(pathOrSlug)
	if existing == nil {
		return Share{}, ErrNotFound
	}
	newSlug := existing.Slug
	if input.Slug != nil && strings.TrimSpace(*input.Slug) != "" && strings.TrimSpace(*input.Slug) != existing.Slug {
		candidate := strings.TrimSpace(*input.Slug)
		if err := validateSlug(candidate); err != nil {
			return Share{}, err
		}
		if s.ResolveShare(candidate) != nil {
			return Share{}, fmt.Errorf("%w: slug already exists", ErrExists)
		}
		newSlug = candidate
	}
	if input.File != nil && strings.TrimSpace(*input.File) != "" {
		clean, err := CleanPath(*input.File, false)
		if err != nil {
			return Share{}, err
		}
		if clean != existing.File {
			return Share{}, fmt.Errorf("%w: changing share target is not supported", ErrBadRequest)
		}
	}
	share := applyShareInput(existing, input, actor)
	if share == nil {
		return Share{}, fmt.Errorf("%w: invalid share fields", ErrBadRequest)
	}
	share.Path = existing.Path
	share.Anchor = existing.Anchor
	share.Anchored = true
	share.File = existing.File
	share.Slug = newSlug
	share.SchemaVersion = 1
	oldStorageRel := s.shareStorageRel(existing)
	storageRel := oldStorageRel
	if strings.HasPrefix(storageRel, sharesDirName+"/") && newSlug != existing.Slug {
		storageRel = sharesDirName + "/" + newSlug + ".json"
	}
	if err := s.writeShareAt(share, storageRel); err != nil {
		return Share{}, err
	}
	if oldStorageRel != storageRel {
		if err := s.removeShareStorage(share.Anchor, oldStorageRel); err != nil {
			return Share{}, err
		}
	}
	if err := s.RefreshShares(); err != nil {
		return Share{}, err
	}
	return *s.ResolveShare(share.Slug), nil
}

// ExpandShare converts a single-file share into a directory share on the
// file's containing folder, keeping its slug, token, and access rules. Existing
// links keep working and now grant access to the whole folder.
func (s *Store) ExpandShare(pathOrSlug, actor string) (Share, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	existing := s.ResolveShare(pathOrSlug)
	if existing == nil {
		return Share{}, ErrNotFound
	}
	if !existing.IsFile() {
		return Share{}, fmt.Errorf("%w: share is already a directory share", ErrBadRequest)
	}
	share := *existing
	share.File = ""
	share.Path = existing.anchorPath()
	share.Anchor = existing.anchorPath()
	share.Anchored = true
	share.SchemaVersion = 1
	share.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.writeShareAt(&share, s.shareStorageRel(existing)); err != nil {
		return Share{}, err
	}
	if err := s.RefreshShares(); err != nil {
		return Share{}, err
	}
	return *s.ResolveShare(share.Slug), nil
}

func (s *Store) Unshare(pathOrSlug string) (Share, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	share := s.ResolveShare(pathOrSlug)
	if share == nil {
		return Share{}, ErrNotFound
	}
	if err := s.removeShareStorage(share.anchorPath(), s.shareStorageRel(share)); err != nil {
		return Share{}, err
	}
	if err := s.RefreshShares(); err != nil {
		return Share{}, err
	}
	return *share, nil
}

// CopyFromStore copies a file or directory from another bucket's store into
// this store. Like same-store Copy, bucket-local metadata (.stache) is not
// copied, so copied directories are not shared automatically.
func (s *Store) CopyFromStore(src *Store, from, to string, recursive bool) error {
	if src == s || src.Root() == s.Root() {
		return s.Copy(from, to, recursive)
	}
	from, err := CleanPath(from, false)
	if err != nil {
		return err
	}
	to, err = CleanPath(to, false)
	if err != nil {
		return err
	}
	if !src.Exists(from) {
		return fmt.Errorf("%w: source /%s", ErrNotFound, from)
	}
	if s.Exists(to) {
		return ErrExists
	}
	if _, err := src.resolveSafe(from); err != nil {
		return err
	}
	if _, err := s.resolveSafe(to); err != nil {
		return err
	}
	info, err := os.Lstat(src.absPath(from))
	if err != nil {
		return err
	}
	if !info.IsDir() {
		if err := s.ensureParentDir(to); err != nil {
			return err
		}
		return copyFile(src.absPath(from), s.absPath(to))
	}
	if !recursive {
		entries, err := src.List(from)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return ErrNotEmpty
		}
	}
	if err := s.ensureParentDir(to); err != nil {
		return err
	}
	if err := copyDir(src.absPath(from), s.absPath(to)); err != nil {
		return err
	}
	return s.RefreshShares()
}

// MoveFromStore moves a file or directory from another bucket's store into
// this store, preserving its .stache metadata (share binding and SQLite state)
// for directories. Both stores' share caches are refreshed.
func (s *Store) MoveFromStore(src *Store, from, to string) error {
	if src == s || src.Root() == s.Root() {
		return s.Move(from, to)
	}
	from, err := CleanPath(from, false)
	if err != nil {
		return err
	}
	to, err = CleanPath(to, false)
	if err != nil {
		return err
	}
	unlock := lockStores(src, s)
	defer unlock()
	if !src.Exists(from) {
		return fmt.Errorf("%w: source /%s", ErrNotFound, from)
	}
	if s.Exists(to) {
		return ErrExists
	}
	if _, err := src.resolveSafe(from); err != nil {
		return err
	}
	if _, err := s.resolveSafe(to); err != nil {
		return err
	}
	info, err := os.Lstat(src.absPath(from))
	if err != nil {
		return err
	}
	var fileShares []*Share
	if !info.IsDir() {
		fileShares = src.fileSharesAt(from)
	}
	if err := s.ensureParentDir(to); err != nil {
		return err
	}
	src.evict(src.absPath(from))
	s.evict(s.absPath(to))
	if err := os.Rename(src.absPath(from), s.absPath(to)); err != nil {
		return err
	}
	if !info.IsDir() {
		if len(fileShares) == 0 {
			if err := src.RefreshShares(); err != nil {
				return err
			}
			return s.RefreshShares()
		}
		oldAnchor := parentPath(from)
		destAnchor := parentPath(to)
		for _, sh := range fileShares {
			oldStorageRel := src.shareStorageRel(sh)
			if err := src.removeShareStorage(oldAnchor, oldStorageRel); err != nil {
				return err
			}
			updated := *sh
			updated.Path = to
			updated.Anchor = destAnchor
			updated.Anchored = true
			updated.File = relWithinPath(destAnchor, to)
			updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			storageRel := s.chooseShareStorageRel(destAnchor, updated.Slug)
			if err := s.writeShareAt(&updated, storageRel); err != nil {
				return err
			}
		}
		if err := src.RefreshShares(); err != nil {
			return err
		}
		return s.RefreshShares()
	}
	if err := src.RefreshShares(); err != nil {
		return err
	}
	return s.RefreshShares()
}

func lockStores(a, b *Store) func() {
	if a.Root() <= b.Root() {
		a.opMu.Lock()
		b.opMu.Lock()
		return func() {
			b.opMu.Unlock()
			a.opMu.Unlock()
		}
	}
	b.opMu.Lock()
	a.opMu.Lock()
	return func() {
		a.opMu.Unlock()
		b.opMu.Unlock()
	}
}
