// Package state stores per-stache Durable-Object-equivalent data in one
// SQLite database inside the shared directory's .stache directory.
package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Document struct {
	Value     any     `json:"value"`
	Version   int     `json:"version"`
	UpdatedAt *string `json:"updatedAt"`
	UpdatedBy *string `json:"updatedBy"`
}

type Comment struct {
	ID          string  `json:"id"`
	File        string  `json:"file"`
	Anchor      string  `json:"anchor"`
	Body        string  `json:"body"`
	AuthorEmail string  `json:"authorEmail"`
	AuthorName  string  `json:"authorName"`
	CreatedAt   string  `json:"createdAt"`
	ResolvedAt  *string `json:"resolvedAt"`
	ResolvedBy  *string `json:"resolvedBy"`
}

var (
	ErrConflict = errors.New("state version conflict")
	ErrTooLarge = errors.New("state document exceeds max size")
)

type Store struct {
	db *sql.DB
	mu sync.Mutex
}

type StoreCache struct {
	mu     sync.Mutex
	stores map[string]*Store
}

func NewCache() *StoreCache {
	return &StoreCache{stores: make(map[string]*Store)}
}

func (c *StoreCache) Get(dbPath string) (*Store, error) {
	clean := filepath.Clean(dbPath)
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.stores[clean]; ok {
		return existing, nil
	}
	store, err := Open(clean)
	if err != nil {
		return nil, err
	}
	c.stores[clean] = store
	return store, nil
}

// ClosePrefix closes and evicts any cached SQLite stores located at or beneath
// absPrefix so callers can safely move or delete the directory on disk.
func (c *StoreCache) ClosePrefix(absPrefix string) {
	clean := filepath.Clean(absPrefix)
	prefix := clean + string(filepath.Separator)
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, s := range c.stores {
		if k == clean || strings.HasPrefix(k, prefix) {
			_ = s.Close()
			delete(c.stores, k)
		}
	}
}

// CloseAll closes all cached SQLite stores (for graceful shutdown).
func (c *StoreCache) CloseAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, s := range c.stores {
		_ = s.Close()
		delete(c.stores, k)
	}
}

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create state db dir: %w", err)
	}
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS docs (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  value TEXT NOT NULL,
  version INTEGER NOT NULL,
  updated_at TEXT NOT NULL,
  updated_by TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  actor TEXT NOT NULL,
  version INTEGER NOT NULL,
  action TEXT NOT NULL,
  bytes INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS comments (
  id TEXT PRIMARY KEY,
  file TEXT NOT NULL,
  anchor TEXT NOT NULL,
  body TEXT NOT NULL,
  author_email TEXT NOT NULL,
  author_name TEXT NOT NULL,
  created_at TEXT NOT NULL,
  resolved_at TEXT,
  resolved_by TEXT
);
`); err != nil {
		db.Close()
		return nil, fmt.Errorf("init state db: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }
func (s *Store) DB() *sql.DB  { return s.db }

func (s *Store) Get(ctx context.Context) (Document, error) {
	var raw, updatedAt, updatedBy string
	var version int
	err := s.db.QueryRowContext(ctx, "SELECT value, version, updated_at, updated_by FROM docs WHERE id = 1").
		Scan(&raw, &version, &updatedAt, &updatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return Document{Value: nil, Version: 0}, nil
	}
	if err != nil {
		return Document{}, err
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return Document{}, err
	}
	return Document{Value: value, Version: version, UpdatedAt: &updatedAt, UpdatedBy: &updatedBy}, nil
}

func (s *Store) Put(ctx context.Context, valueJSON string, actor string, ifMatch *int) (Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeLocked(ctx, valueJSON, actor, ifMatch, "put")
}

func (s *Store) Patch(ctx context.Context, patchJSON string, actor string, ifMatch *int) (Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var patch any
	if err := json.Unmarshal([]byte(patchJSON), &patch); err != nil {
		return Document{}, fmt.Errorf("invalid patch: %w", err)
	}
	current, err := s.Get(ctx)
	if err != nil {
		return Document{}, err
	}
	if ifMatch != nil && *ifMatch != current.Version {
		return Document{}, ErrConflict
	}
	merged := mergePatch(current.Value, patch)
	encoded, err := json.Marshal(merged)
	if err != nil {
		return Document{}, err
	}
	return s.writeLocked(ctx, string(encoded), actor, nil, "patch")
}

func (s *Store) Reset(ctx context.Context, actor string) (Document, error) {
	return s.Put(ctx, "null", actor, nil)
}

func (s *Store) writeLocked(ctx context.Context, valueJSON, actor string, ifMatch *int, action string) (Document, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback()
	var version int
	var currentJSON string
	err = tx.QueryRowContext(ctx, "SELECT version, value FROM docs WHERE id = 1").Scan(&version, &currentJSON)
	if errors.Is(err, sql.ErrNoRows) {
		version = 0
		currentJSON = "null"
	} else if err != nil {
		return Document{}, err
	}
	if ifMatch != nil && *ifMatch != version {
		return Document{}, ErrConflict
	}
	var value any
	if err := json.Unmarshal([]byte(valueJSON), &value); err != nil {
		return Document{}, fmt.Errorf("invalid state JSON: %w", err)
	}
	nextVersion := version + 1
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
INSERT INTO docs (id, version, value, updated_at, updated_by) VALUES (1, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET version=excluded.version, value=excluded.value,
  updated_at=excluded.updated_at, updated_by=excluded.updated_by`,
		nextVersion, valueJSON, now, actor); err != nil {
		return Document{}, err
	}
	trimmed, _ := json.Marshal(value)
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO audit (ts, actor, version, action, bytes) VALUES (?, ?, ?, ?, ?)",
		now, actor, nextVersion, action, len(trimmed)); err != nil {
		return Document{}, err
	}
	if err := tx.Commit(); err != nil {
		return Document{}, err
	}
	return Document{Value: value, Version: nextVersion, UpdatedAt: &now, UpdatedBy: &actor}, nil
}

func (s *Store) ListComments(ctx context.Context) ([]Comment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, file, anchor, body, author_email, author_name, created_at, resolved_at, resolved_by FROM comments ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Comment
	for rows.Next() {
		var c Comment
		var resolvedAt, resolvedBy sql.NullString
		if err := rows.Scan(&c.ID, &c.File, &c.Anchor, &c.Body, &c.AuthorEmail, &c.AuthorName, &c.CreatedAt, &resolvedAt, &resolvedBy); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			c.ResolvedAt = &resolvedAt.String
		}
		if resolvedBy.Valid {
			c.ResolvedBy = &resolvedBy.String
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) AddComment(ctx context.Context, c Comment) (Comment, error) {
	if c.CreatedAt == "" {
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO comments (id, file, anchor, body, author_email, author_name, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.File, c.Anchor, c.Body, c.AuthorEmail, c.AuthorName, c.CreatedAt)
	return c, err
}

func (s *Store) SetCommentResolved(ctx context.Context, id string, resolved bool, actor string) (Comment, error) {
	var resolvedAt, resolvedBy any
	if resolved {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		resolvedAt, resolvedBy = now, actor
	}
	res, err := s.db.ExecContext(ctx, "UPDATE comments SET resolved_at = ?, resolved_by = ? WHERE id = ?", resolvedAt, resolvedBy, id)
	if err != nil {
		return Comment{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Comment{}, sql.ErrNoRows
	}
	all, err := s.ListComments(ctx)
	if err != nil {
		return Comment{}, err
	}
	for _, c := range all {
		if c.ID == id {
			return c, nil
		}
	}
	return Comment{}, sql.ErrNoRows
}

func mergePatch(target, patch any) any {
	patchObj, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	base := map[string]any{}
	if existing, ok := target.(map[string]any); ok {
		for k, v := range existing {
			base[k] = v
		}
	}
	for k, v := range patchObj {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = mergePatch(base[k], v)
		}
	}
	return base
}
