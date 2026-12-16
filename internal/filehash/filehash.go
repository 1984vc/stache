// Package filehash computes SHA-256 digests of bucket files with a small
// stat-keyed in-memory cache. The filesystem remains the source of truth: every
// lookup stats the path and only reuses a digest while the file identity
// (inode/device on Unix), size, and modification time are unchanged.
package filehash

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

const maxCachedEntries = 4096

type cacheEntry struct {
	info os.FileInfo
	sha  string
}

var (
	mu    sync.RWMutex
	cache = make(map[string]cacheEntry)
)

// FileSHA256 returns the lowercase hex SHA-256 of abs and whether the file
// exists. A missing file returns ("", false, nil).
func FileSHA256(abs string) (string, bool, error) {
	info, err := os.Stat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.IsDir() {
		return "", true, fmt.Errorf("hash %s: path is a directory", abs)
	}
	if sha, ok := lookup(abs, info); ok {
		return sha, true, nil
	}
	f, err := os.Open(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false, err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	// Only cache when the file did not change while we were reading it.
	if after, err := os.Stat(abs); err == nil && sameIdentity(info, after) {
		store(abs, after, sha)
	}
	return sha, true, nil
}

// Invalidate drops any cached digest for abs.
func Invalidate(abs string) {
	mu.Lock()
	delete(cache, abs)
	mu.Unlock()
}

func lookup(abs string, info os.FileInfo) (string, bool) {
	mu.RLock()
	entry, ok := cache[abs]
	mu.RUnlock()
	if !ok {
		return "", false
	}
	if !sameIdentity(entry.info, info) {
		return "", false
	}
	return entry.sha, true
}

func store(abs string, info os.FileInfo, sha string) {
	mu.Lock()
	if len(cache) >= maxCachedEntries {
		cache = make(map[string]cacheEntry)
	}
	cache[abs] = cacheEntry{info: info, sha: sha}
	mu.Unlock()
}

func sameIdentity(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return false
	}
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}
