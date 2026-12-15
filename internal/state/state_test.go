package state

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestStateCRUDAndCAS(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), ".stache", "state.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	doc, err := s.Get(ctx)
	if err != nil {
		t.Fatalf("Get empty: %v", err)
	}
	if doc.Version != 0 || doc.Value != nil {
		t.Fatalf("unexpected initial doc: %+v", doc)
	}

	v0 := 0
	doc, err = s.Put(ctx, `{"count":1,"nested":{"a":1,"b":2}}`, "alice@example.com", &v0)
	if err != nil {
		t.Fatalf("Put v1: %v", err)
	}
	if doc.Version != 1 {
		t.Fatalf("expected version 1, got %d", doc.Version)
	}

	// Stale ifMatch must fail with ErrConflict.
	if _, err := s.Put(ctx, `{"count":2}`, "bob@example.com", &v0); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// Merge patch updates nested key and deletes null key.
	v1 := 1
	doc, err = s.Patch(ctx, `{"nested":{"b":null,"c":3}}`, "bob@example.com", &v1)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if doc.Version != 2 {
		t.Fatalf("expected version 2, got %d", doc.Version)
	}
	m, ok := doc.Value.(map[string]any)
	if !ok {
		t.Fatalf("expected map value, got %T", doc.Value)
	}
	nested, _ := m["nested"].(map[string]any)
	if _, hasB := nested["b"]; hasB || nested["a"] != float64(1) || nested["c"] != float64(3) {
		t.Fatalf("unexpected merged nested map: %+v", nested)
	}

	doc, err = s.Reset(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if doc.Version != 3 || doc.Value != nil {
		t.Fatalf("unexpected reset doc: %+v", doc)
	}
}

func TestCommentsAndCacheEviction(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "team", "q4", ".stache", "state.db")

	cache := NewCache()
	defer cache.CloseAll()

	s, err := cache.Get(dbPath)
	if err != nil {
		t.Fatalf("cache.Get: %v", err)
	}
	if s2, err := cache.Get(dbPath); err != nil || s2 != s {
		t.Fatalf("expected cached store instance, got %v %v", s2, err)
	}

	c, err := s.AddComment(ctx, Comment{
		ID:          "c1",
		File:        "report.md",
		Anchor:      "heading-1",
		Body:        "Looks good",
		AuthorEmail: "alice@example.com",
		AuthorName:  "Alice",
	})
	if err != nil || c.CreatedAt == "" {
		t.Fatalf("AddComment: %+v, %v", c, err)
	}

	resolved, err := s.SetCommentResolved(ctx, "c1", true, "bob@example.com")
	if err != nil || resolved.ResolvedAt == nil || *resolved.ResolvedBy != "bob@example.com" {
		t.Fatalf("SetCommentResolved(true): %+v, %v", resolved, err)
	}

	unresolved, err := s.SetCommentResolved(ctx, "c1", false, "bob@example.com")
	if err != nil || unresolved.ResolvedAt != nil || unresolved.ResolvedBy != nil {
		t.Fatalf("SetCommentResolved(false): %+v, %v", unresolved, err)
	}

	cache.ClosePrefix(filepath.Join(dir, "team"))
	s3, err := cache.Get(dbPath)
	if err != nil {
		t.Fatalf("cache.Get after ClosePrefix: %v", err)
	}
	if s3 == s {
		t.Fatalf("expected new store handle after ClosePrefix")
	}
}
