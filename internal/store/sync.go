package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TreeEntry describes a single visible file under a bucket directory.
// Paths are bucket-relative API paths with a leading slash.
type TreeEntry struct {
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"contentType,omitempty"`
	ModTime     string `json:"updatedAt,omitempty"`
}

// TreeRevision computes a deterministic revision hash for a sorted file list.
func TreeRevision(entries []TreeEntry) string {
	h := sha256.New()
	for _, e := range entries {
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%s\n", e.Path, e.Size, e.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Tree returns all visible files under rel recursively along with a
// deterministic tree revision. Hidden metadata, git internals, symlinks,
// .gitignore, and paths rejected by CleanPath (for example .env) are skipped.
func (s *Store) Tree(rel string) ([]TreeEntry, string, error) {
	rel, err := CleanPath(rel, true)
	if err != nil {
		return nil, "", err
	}
	return s.treeUnlocked(rel)
}

func (s *Store) treeUnlocked(rel string) ([]TreeEntry, string, error) {
	info, err := s.statRel(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("%w: path /%s is not a directory", ErrBadRequest, rel)
	}
	out := make([]TreeEntry, 0)
	var walk func(dirRel string) error
	walk = func(dirRel string) error {
		items, err := os.ReadDir(s.absPath(dirRel))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		for _, item := range items {
			name := item.Name()
			if name == metaDirName || name == ".git" || name == ".gitignore" || strings.HasPrefix(name, ".stache-tmp-") {
				continue
			}
			if item.Type()&os.ModeSymlink != 0 {
				continue
			}
			childRel := name
			if dirRel != "" {
				childRel = dirRel + "/" + name
			}
			if _, err := CleanPath(childRel, false); err != nil {
				continue
			}
			childInfo, err := item.Info()
			if err != nil {
				continue
			}
			if childInfo.IsDir() {
				if err := walk(childRel); err != nil {
					return err
				}
				continue
			}
			sha, exists, err := fileSHA256(s.absPath(childRel))
			if err != nil || !exists {
				continue
			}
			out = append(out, TreeEntry{
				Path:        "/" + childRel,
				Size:        childInfo.Size(),
				SHA256:      sha,
				ContentType: ContentTypeFor(name),
				ModTime:     childInfo.ModTime().UTC().Format(time.RFC3339Nano),
			})
		}
		return nil
	}
	if err := walk(rel); err != nil {
		return nil, "", err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, TreeRevision(out), nil
}

// SyncChange is a single file mutation in an ApplySync batch.
type SyncChange struct {
	Kind string // "put" or "delete"
	Path string
	Data []byte
}

// SyncResult reports what ApplySync changed and the resulting tree snapshot.
type SyncResult struct {
	Writes   []Stat
	Deletes  []string
	Entries  []TreeEntry
	Revision string
}

// ApplySync validates expectedRevision and applies a batch of file puts and
// deletes under the store write lock. If expectedRevision is non-empty and does
// not match the current tree revision of baseRel, it returns ConflictError
// without modifying any files.
func (s *Store) ApplySync(baseRel, expectedRevision string, changes []SyncChange) (SyncResult, error) {
	var res SyncResult
	baseRel, err := CleanPath(baseRel, true)
	if err != nil {
		return res, err
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	// 1. Check current tree revision under the lock.
	_, currentRev, err := s.treeUnlocked(baseRel)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			currentRev = TreeRevision(nil)
		} else {
			return res, err
		}
	}
	if expectedRevision != "" && currentRev != expectedRevision {
		return res, &ConflictError{Path: baseRel, Expected: expectedRevision, Actual: currentRev}
	}

	// 2. Validate changes.
	puts := map[string][]byte{}
	deletes := map[string]bool{}
	seen := map[string]bool{}
	for _, ch := range changes {
		rel, err := CleanPath(ch.Path, false)
		if err != nil {
			return res, err
		}
		if seen[rel] {
			return res, fmt.Errorf("%w: duplicate change for /%s", ErrBadRequest, rel)
		}
		seen[rel] = true
		switch ch.Kind {
		case "put":
			puts[rel] = ch.Data
		case "delete":
			deletes[rel] = true
		default:
			return res, fmt.Errorf("%w: unknown sync op %q", ErrBadRequest, ch.Kind)
		}
	}

	delPaths := make([]string, 0, len(deletes))
	for rel := range deletes {
		delPaths = append(delPaths, rel)
	}
	sort.Strings(delPaths)
	for _, rel := range delPaths {
		if _, err := s.resolveSafe(rel); err != nil {
			return res, err
		}
		info, err := os.Lstat(s.absPath(rel))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return res, err
		}
		if info.IsDir() {
			return res, fmt.Errorf("%w: /%s is a directory", ErrBadRequest, rel)
		}
	}

	putPaths := make([]string, 0, len(puts))
	for rel := range puts {
		putPaths = append(putPaths, rel)
	}
	sort.Strings(putPaths)
	if baseRel != "" {
		if err := s.checkDirPath(baseRel); err != nil {
			return res, err
		}
	}
	for _, rel := range putPaths {
		if _, err := s.resolveSafe(rel); err != nil {
			return res, err
		}
		// Reject if a parent component is a regular file (not being deleted), target is a dir,
		// or a new parent directory collides by case with an existing sibling.
		parts := strings.Split(rel, "/")
		cur := ""
		parentAbs := s.root
		parentRel := ""
		for i, part := range parts {
			if cur == "" {
				cur = part
			} else {
				cur += "/" + part
			}
			if deletes[cur] {
				break
			}
			info, err := os.Lstat(s.absPath(cur))
			if errors.Is(err, os.ErrNotExist) {
				if i < len(parts)-1 {
					if entries, readErr := os.ReadDir(parentAbs); readErr == nil {
						for _, e := range entries {
							name := e.Name()
							if name != part && strings.EqualFold(name, part) {
								existingRel := name
								if parentRel != "" {
									existingRel = parentRel + "/" + name
								}
								return res, &CaseCollisionError{
									Requested: "/" + cur,
									Existing:  "/" + existingRel,
								}
							}
						}
					}
				}
				break
			}
			if err != nil {
				return res, err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return res, ErrInvalidPath
			}
			if i < len(parts)-1 && !info.IsDir() {
				return res, fmt.Errorf("%w: /%s is a file", ErrExists, cur)
			}
			if i == len(parts)-1 && info.IsDir() {
				return res, fmt.Errorf("%w: /%s is a directory", ErrExists, cur)
			}
			parentAbs = s.absPath(cur)
			parentRel = cur
		}
	}

	// 3. Apply deletes, then puts.
	refreshShares := false
	for _, rel := range delPaths {
		abs := s.absPath(rel)
		var fileShare *Share
		if sh := s.ShareAtPath(rel); sh != nil && sh.IsFile() {
			fileShare = sh
		}
		s.evict(abs)
		if err := os.Remove(abs); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return res, err
		}
		if fileShare != nil {
			metaFile := filepath.Join(s.shareMetadataDir(fileShare.anchorPath()), shareFile)
			if err := os.Remove(metaFile); err == nil || errors.Is(err, os.ErrNotExist) {
				refreshShares = true
			} else {
				return res, err
			}
		}
		res.Deletes = append(res.Deletes, rel)
		s.pruneEmptyParents(rel, baseRel)
	}
	if refreshShares {
		_ = s.RefreshShares()
	}

	if baseRel != "" {
		if err := s.MkdirAll(baseRel); err != nil {
			return res, err
		}
	}
	for _, rel := range putPaths {
		if parent := parentPath(rel); parent != "" {
			if err := s.MkdirAll(parent); err != nil {
				return res, err
			}
		}
		if _, err := s.resolveSafe(rel); err != nil {
			return res, err
		}
		if err := atomicWrite(s.absPath(rel), puts[rel], 0o644); err != nil {
			return res, err
		}
		st, err := s.Stat(rel)
		if err != nil {
			return res, err
		}
		res.Writes = append(res.Writes, st)
	}

	entries, rev, err := s.treeUnlocked(baseRel)
	if err != nil {
		return res, err
	}
	res.Entries = entries
	res.Revision = rev
	return res, nil
}

// pruneEmptyParents removes empty directories between a deleted file and stopAt
// (never removing stopAt itself or directories containing hidden metadata).
func (s *Store) pruneEmptyParents(rel, stopAt string) {
	cur := parentPath(rel)
	for cur != "" && cur != stopAt {
		if stopAt != "" && !strings.HasPrefix(cur, stopAt+"/") {
			break
		}
		if err := os.Remove(s.absPath(cur)); err != nil {
			break
		}
		cur = parentPath(cur)
	}
}
