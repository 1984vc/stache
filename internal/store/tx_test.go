package store

import (
	"errors"
	"testing"
)

func TestWriteFileCAS(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	st, err := s.WriteFileCAS("notes.txt", []byte("v1"), "", nil, true)
	if err != nil {
		t.Fatalf("createOnly first write: %v", err)
	}

	// Second createOnly write must fail with ErrConflict.
	if _, err := s.WriteFileCAS("notes.txt", []byte("v2"), "", nil, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on createOnly, got %v", err)
	}

	// Matching expectedSHA succeeds.
	want := st.SHA256
	st2, err := s.WriteFileCAS("notes.txt", []byte("v2"), "", &want, false)
	if err != nil {
		t.Fatalf("matching CAS write: %v", err)
	}
	if st2.SHA256 == st.SHA256 {
		t.Fatalf("expected sha256 to change")
	}

	// Stale expectedSHA fails with ErrConflict.
	if _, err := s.WriteFileCAS("notes.txt", []byte("v3"), "", &want, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on stale sha, got %v", err)
	}
}

func TestTxCommitAndConflictRollback(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := s.WriteFile("a.txt", []byte("alpha"), ""); err != nil {
		t.Fatalf("WriteFile a: %v", err)
	}
	if _, err := s.WriteFile("b.txt", []byte("beta"), ""); err != nil {
		t.Fatalf("WriteFile b: %v", err)
	}

	// Tx1 reads a.txt and stages updates to a.txt and b.txt.
	tx1 := s.BeginTx()
	gotA, err := tx1.ReadFile("a.txt")
	if err != nil || string(gotA) != "alpha" {
		t.Fatalf("tx1.ReadFile(a): %q %v", gotA, err)
	}
	if err := tx1.WriteFile("a.txt", []byte("alpha-tx1")); err != nil {
		t.Fatalf("tx1.WriteFile(a): %v", err)
	}
	if err := tx1.WriteFile("b.txt", []byte("beta-tx1")); err != nil {
		t.Fatalf("tx1.WriteFile(b): %v", err)
	}
	// Tx1 sees its own staged write before commit.
	stagedA, err := tx1.ReadFile("a.txt")
	if err != nil || string(stagedA) != "alpha-tx1" {
		t.Fatalf("tx1 read-your-writes: %q %v", stagedA, err)
	}

	// Concurrent external write modifies a.txt before tx1 commits.
	if _, err := s.WriteFile("a.txt", []byte("alpha-concurrent"), ""); err != nil {
		t.Fatalf("concurrent write: %v", err)
	}

	// Tx1 commit must fail with ErrConflict and leave b.txt untouched!
	if _, err := tx1.Commit(); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on tx1.Commit, got %v", err)
	}
	diskB, _ := s.ReadFile("b.txt")
	if string(diskB) != "beta" {
		t.Fatalf("b.txt should be untouched after conflict, got %q", diskB)
	}

	// Fresh tx2 reads latest a.txt and commits both files cleanly.
	tx2 := s.BeginTx()
	if _, err := tx2.ReadFile("a.txt"); err != nil {
		t.Fatalf("tx2.ReadFile(a): %v", err)
	}
	_ = tx2.WriteFile("a.txt", []byte("alpha-tx2"))
	_ = tx2.WriteFile("c.txt", []byte("gamma-tx2"))
	_ = tx2.Delete("b.txt")
	stats, err := tx2.Commit()
	if err != nil {
		t.Fatalf("tx2.Commit: %v", err)
	}
	if len(stats) != 2 {
		t.Fatalf("expected 2 written stats, got %d", len(stats))
	}
	if s.Exists("b.txt") {
		t.Fatalf("b.txt should be deleted")
	}
	diskC, _ := s.ReadFile("c.txt")
	if string(diskC) != "gamma-tx2" {
		t.Fatalf("c.txt = %q", diskC)
	}
}
