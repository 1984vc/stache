package filehash

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func wantSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestFileSHA256CacheInvalidation(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "file.txt")
	first := []byte("hello")
	if err := os.WriteFile(abs, first, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	sha, exists, err := FileSHA256(abs)
	if err != nil || !exists || sha != wantSHA(first) {
		t.Fatalf("first hash = %q exists=%v err=%v", sha, exists, err)
	}
	// Cache hit returns the same digest.
	if sha2, _, err := FileSHA256(abs); err != nil || sha2 != sha {
		t.Fatalf("cached hash = %q err=%v", sha2, err)
	}
	// Same-size in-place rewrite invalidates via mtime.
	second := []byte("world")
	if err := os.WriteFile(abs, second, 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	info, _ := os.Stat(abs)
	_ = os.Chtimes(abs, info.ModTime().Add(time.Second), info.ModTime().Add(time.Second))
	sha, _, err = FileSHA256(abs)
	if err != nil || sha != wantSHA(second) {
		t.Fatalf("after rewrite hash = %q want %q err=%v", sha, wantSHA(second), err)
	}

	// Atomic replacement with the same size and preserved mtime is detected by
	// file identity (new inode).
	third := []byte("HELLO")
	tmp := filepath.Join(dir, ".tmp")
	if err := os.WriteFile(tmp, third, 0o644); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	st, _ := os.Stat(abs)
	_ = os.Chtimes(tmp, st.ModTime(), st.ModTime())
	if err := os.Rename(tmp, abs); err != nil {
		t.Fatalf("rename: %v", err)
	}
	sha, _, err = FileSHA256(abs)
	if err != nil || sha != wantSHA(third) {
		t.Fatalf("after replace hash = %q want %q err=%v", sha, wantSHA(third), err)
	}
}

func TestFileSHA256MissingAndInvalidate(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "missing.txt")
	if sha, exists, err := FileSHA256(abs); err != nil || exists || sha != "" {
		t.Fatalf("missing = (%q, %v, %v)", sha, exists, err)
	}
	abs = filepath.Join(t.TempDir(), "x.txt")
	_ = os.WriteFile(abs, []byte("same"), 0o644)
	sha, _, _ := FileSHA256(abs)
	Invalidate(abs)
	info, _ := os.Stat(abs)
	_ = os.Chtimes(abs, info.ModTime(), info.ModTime())
	if sha2, _, err := FileSHA256(abs); err != nil || sha2 != sha {
		t.Fatalf("after invalidate = %q err=%v", sha2, err)
	}
}
