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

	"github.com/1984vc/1984-stache/internal/filehash"
)

var ErrConflict = errors.New("conflict")

type ConflictError struct {
	Path     string
	Expected string
	Actual   string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("conflict on /%s: expected sha256 %q, actual %q", e.Path, e.Expected, e.Actual)
}

func (e *ConflictError) Unwrap() error { return ErrConflict }

func fileSHA256(abs string) (string, bool, error) {
	return filehash.FileSHA256(abs)
}

// WriteFileCAS writes a single file with optional optimistic concurrency checks.
// If createOnly is true, the write fails with ErrConflict if the file already exists.
// If expectedSHA is non-nil, the write fails with ErrConflict if the current file's
// SHA-256 does not match *expectedSHA (use "" to assert non-existence).
func (s *Store) WriteFileCAS(rel string, data []byte, contentType string, expectedSHA *string, createOnly bool) (Stat, error) {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return Stat{}, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.IsDir(rel) {
		return Stat{}, ErrExists
	}
	if _, err := s.resolveSafe(rel); err != nil {
		return Stat{}, err
	}
	if createOnly || expectedSHA != nil {
		actual, exists, err := fileSHA256(s.absPath(rel))
		if err != nil {
			return Stat{}, err
		}
		if createOnly && exists {
			return Stat{}, &ConflictError{Path: rel, Expected: "", Actual: actual}
		}
		if expectedSHA != nil && actual != *expectedSHA {
			return Stat{}, &ConflictError{Path: rel, Expected: *expectedSHA, Actual: actual}
		}
	}
	if parent := parentPath(rel); parent != "" {
		if err := s.MkdirAll(parent); err != nil {
			return Stat{}, err
		}
	}
	if err := atomicWrite(s.absPath(rel), data, 0o644); err != nil {
		return Stat{}, err
	}
	return s.Stat(rel)
}

// Tx stages multi-file reads, writes, mkdirs, and deletes in memory and commits
// them with optimistic concurrency control (validating every read or asserted
// file's SHA-256 before touching disk).
type Tx struct {
	store   *Store
	readSet map[string]string // rel -> sha256 at first observation ("" = did not exist)
	writes  map[string][]byte
	deletes map[string]bool
	mkdirs  map[string]bool
}

func (s *Store) BeginTx() *Tx {
	return &Tx{
		store:   s,
		readSet: map[string]string{},
		writes:  map[string][]byte{},
		deletes: map[string]bool{},
		mkdirs:  map[string]bool{},
	}
}

func (tx *Tx) ExpectSHA256(rel, expected string) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	tx.readSet[rel] = expected
	return nil
}

func (tx *Tx) ReadFile(rel string) ([]byte, error) {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return nil, err
	}
	if tx.deletes[rel] {
		return nil, ErrNotFound
	}
	if data, ok := tx.writes[rel]; ok {
		cp := make([]byte, len(data))
		copy(cp, data)
		return cp, nil
	}
	if _, err := tx.store.resolveSafe(rel); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(tx.store.absPath(rel))
	if errors.Is(err, os.ErrNotExist) {
		if _, seen := tx.readSet[rel]; !seen {
			tx.readSet[rel] = ""
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, seen := tx.readSet[rel]; !seen {
		sum := sha256.Sum256(data)
		tx.readSet[rel] = hex.EncodeToString(sum[:])
	}
	return data, nil
}

func (tx *Tx) WriteFile(rel string, data []byte) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	delete(tx.deletes, rel)
	cp := make([]byte, len(data))
	copy(cp, data)
	tx.writes[rel] = cp
	return nil
}

func (tx *Tx) MkdirAll(rel string) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	tx.mkdirs[rel] = true
	return nil
}

func (tx *Tx) Delete(rel string) error {
	rel, err := CleanPath(rel, false)
	if err != nil {
		return err
	}
	if _, seen := tx.readSet[rel]; !seen {
		if actual, exists, err := fileSHA256(tx.store.absPath(rel)); err == nil && exists {
			tx.readSet[rel] = actual
		}
	}
	delete(tx.writes, rel)
	tx.deletes[rel] = true
	return nil
}

// Commit validates the entire readSet under the store lock and, if nothing
// conflicted, applies all staged mkdirs, writes, and deletes.
func (tx *Tx) Commit() ([]Stat, error) {
	tx.store.opMu.Lock()
	defer tx.store.opMu.Unlock()

	// 1. Validate all observed/expected files still match disk.
	readPaths := make([]string, 0, len(tx.readSet))
	for rel := range tx.readSet {
		readPaths = append(readPaths, rel)
	}
	sort.Strings(readPaths)
	for _, rel := range readPaths {
		want := tx.readSet[rel]
		if _, err := tx.store.resolveSafe(rel); err != nil {
			return nil, err
		}
		actual, _, err := fileSHA256(tx.store.absPath(rel))
		if err != nil {
			return nil, err
		}
		if actual != want {
			return nil, &ConflictError{Path: rel, Expected: want, Actual: actual}
		}
	}

	// 2. Validate write targets aren't existing directories or symlinks.
	writePaths := make([]string, 0, len(tx.writes))
	for rel := range tx.writes {
		if tx.store.IsDir(rel) && !tx.deletes[rel] {
			return nil, fmt.Errorf("%w: /%s is a directory", ErrExists, rel)
		}
		if _, err := tx.store.resolveSafe(rel); err != nil {
			return nil, err
		}
		writePaths = append(writePaths, rel)
	}
	sort.Strings(writePaths)

	// 3. Apply mkdirs.
	mkdirPaths := make([]string, 0, len(tx.mkdirs))
	for rel := range tx.mkdirs {
		mkdirPaths = append(mkdirPaths, rel)
	}
	sort.Strings(mkdirPaths)
	for _, rel := range mkdirPaths {
		if err := tx.store.MkdirAll(rel); err != nil {
			return nil, err
		}
	}

	// 4. Apply atomic writes.
	stats := make([]Stat, 0, len(writePaths))
	for _, rel := range writePaths {
		if parent := parentPath(rel); parent != "" {
			if err := tx.store.MkdirAll(parent); err != nil {
				return nil, err
			}
		}
		if err := atomicWrite(tx.store.absPath(rel), tx.writes[rel], 0o644); err != nil {
			return nil, err
		}
		st, err := tx.store.Stat(rel)
		if err != nil {
			return nil, err
		}
		stats = append(stats, st)
	}

	// 5. Apply deletes.
	if len(tx.deletes) > 0 {
		delPaths := make([]string, 0, len(tx.deletes))
		for rel := range tx.deletes {
			delPaths = append(delPaths, rel)
		}
		sort.Strings(delPaths)
		refreshShares := false
		for _, rel := range delPaths {
			if strings.HasPrefix(rel, metaDirName) {
				continue
			}
			abs := tx.store.absPath(rel)
			if info, err := os.Lstat(abs); err == nil && info.IsDir() {
				refreshShares = true
			} else if sh := tx.store.ShareAtPath(rel); sh != nil && sh.IsFile() {
				metaFile := filepath.Join(tx.store.shareMetadataDir(sh.anchorPath()), shareFile)
				if err := os.Remove(metaFile); err == nil || errors.Is(err, os.ErrNotExist) {
					refreshShares = true
				}
			}
			tx.store.evict(abs)
			if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if refreshShares {
			_ = tx.store.RefreshShares()
		}
	}

	return stats, nil
}
