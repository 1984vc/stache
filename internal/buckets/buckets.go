// Package buckets manages independent top-level filesystems ("buckets").
// Each bucket lives in its own directory under the data root with its own
// .stache/bucket.json metadata, git repository, shares and SQLite state.
package buckets

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/1984vc/1984-stache/internal/history"
	"github.com/1984vc/1984-stache/internal/store"
)

const (
	metaDirName   = ".stache"
	bucketFile    = "bucket.json"
	metaSchemaVer = 1
)

type Admins struct {
	Emails []string `json:"emails"`
	Roles  []string `json:"roles"`
}

type Meta struct {
	SchemaVersion int    `json:"schemaVersion"`
	Slug          string `json:"slug"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Admins        Admins `json:"admins"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

type Bucket struct {
	Meta
	Path    string           `json:"-"`
	Store   *store.Store     `json:"-"`
	History *history.Manager `json:"-"`
}

type CreateInput struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Admins      *Admins `json:"admins"`
}

type UpdateInput struct {
	Title       *string `json:"title"`
	Description *string `json:"description"`
	Admins      *Admins `json:"admins"`
}

const refreshInterval = time.Second

type Manager struct {
	root          string
	enableHistory bool

	mu          sync.RWMutex
	refreshMu   sync.Mutex
	lastRefresh time.Time
	buckets     map[string]*Bucket
	evictHook   func(absPrefix string)
}

func New(root string, enableHistory bool) (*Manager, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	m := &Manager{
		root:          abs,
		enableHistory: enableHistory,
		buckets:       map[string]*Bucket{},
	}
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Root() string { return m.root }

func (m *Manager) SetEvictHook(fn func(absPrefix string)) {
	m.mu.Lock()
	m.evictHook = fn
	for _, b := range m.buckets {
		b.Store.SetEvictHook(fn)
	}
	m.mu.Unlock()
}

// Refresh rescans the data root for bucket metadata directories.
func (m *Manager) Refresh() error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()
	return m.refresh()
}

// refreshIfStale avoids rescanning the data root on every request while still
// discovering externally-created/edited buckets within refreshInterval.
func (m *Manager) refreshIfStale() error {
	m.mu.RLock()
	fresh := !m.lastRefresh.IsZero() && time.Since(m.lastRefresh) < refreshInterval
	m.mu.RUnlock()
	if fresh {
		return nil
	}
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()
	m.mu.RLock()
	fresh = !m.lastRefresh.IsZero() && time.Since(m.lastRefresh) < refreshInterval
	m.mu.RUnlock()
	if fresh {
		return nil
	}
	return m.refresh()
}

func (m *Manager) refresh() error {
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := map[string]*Bucket{}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		dir := filepath.Join(m.root, name)
		metaPath := filepath.Join(dir, metaDirName, bucketFile)
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var meta Meta
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		if meta.SchemaVersion != metaSchemaVer || meta.Slug != name || store.ValidateSlug(meta.Slug) != nil {
			continue
		}
		meta.Admins = normalizeAdmins(meta.Admins)
		if existing := m.buckets[meta.Slug]; existing != nil && existing.Path == dir {
			existing.Meta = meta
			next[meta.Slug] = existing
			continue
		}
		st, err := store.New(dir)
		if err != nil {
			continue
		}
		if m.evictHook != nil {
			st.SetEvictHook(m.evictHook)
		}
		b := &Bucket{Meta: meta, Path: dir, Store: st}
		if m.enableHistory {
			if h, err := history.Open(dir); err == nil && h.Enabled() {
				b.History = h
			}
		}
		next[meta.Slug] = b
	}
	// Keep already-loaded buckets whose metadata is temporarily unreadable? No: fail closed.
	m.buckets = next
	m.lastRefresh = time.Now()
	return nil
}

func normalizeAdmins(in Admins) Admins {
	out := Admins{Emails: []string{}, Roles: []string{}}
	for _, e := range in.Emails {
		if v := strings.ToLower(strings.TrimSpace(e)); v != "" {
			out.Emails = append(out.Emails, v)
		}
	}
	for _, r := range in.Roles {
		if v := strings.ToLower(strings.TrimSpace(r)); v != "" {
			out.Roles = append(out.Roles, v)
		}
	}
	return out
}

func (m *Manager) List() []*Bucket {
	_ = m.refreshIfStale()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Bucket, 0, len(m.buckets))
	for _, b := range m.buckets {
		cp := *b
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

func (m *Manager) Get(slug string) *Bucket {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return nil
	}
	_ = m.refreshIfStale()
	m.mu.RLock()
	defer m.mu.RUnlock()
	b := m.buckets[slug]
	if b == nil {
		return nil
	}
	cp := *b
	return &cp
}

func (m *Manager) Create(input CreateInput, actorEmail string) (*Bucket, error) {
	slug := strings.ToLower(strings.TrimSpace(input.Slug))
	if slug == "" && strings.TrimSpace(input.Title) != "" {
		slug = store.Slugify(input.Title)
	}
	if err := store.ValidateSlug(slug); err != nil {
		return nil, fmt.Errorf("%w: %v", store.ErrBadRequest, err)
	}
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.buckets[slug]; exists {
		return nil, fmt.Errorf("%w: bucket %q already exists", store.ErrExists, slug)
	}
	dir := filepath.Join(m.root, slug)
	if _, err := os.Stat(dir); err == nil {
		return nil, fmt.Errorf("%w: directory %q already exists", store.ErrExists, slug)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	admins := Admins{Emails: []string{}, Roles: []string{}}
	if input.Admins != nil {
		admins = normalizeAdmins(*input.Admins)
	}
	if len(admins.Emails) == 0 && len(admins.Roles) == 0 && strings.TrimSpace(actorEmail) != "" {
		admins.Emails = []string{strings.ToLower(strings.TrimSpace(actorEmail))}
	}
	if len(admins.Emails) == 0 && len(admins.Roles) == 0 {
		return nil, fmt.Errorf("%w: at least one bucket admin is required", store.ErrBadRequest)
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = slug
	}
	meta := Meta{
		SchemaVersion: metaSchemaVer,
		Slug:          slug,
		Title:         title,
		Description:   strings.TrimSpace(input.Description),
		Admins:        admins,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := os.MkdirAll(filepath.Join(dir, metaDirName), 0o755); err != nil {
		return nil, err
	}
	if err := writeMeta(dir, meta); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	st, err := store.New(dir)
	if err != nil {
		return nil, err
	}
	if m.evictHook != nil {
		st.SetEvictHook(m.evictHook)
	}
	b := &Bucket{Meta: meta, Path: dir, Store: st}
	if m.enableHistory {
		if h, err := history.Open(dir); err == nil && h.Enabled() {
			b.History = h
		}
	}
	m.buckets[slug] = b
	cp := *b
	return &cp, nil
}

func (m *Manager) Update(slug string, input UpdateInput) (*Bucket, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if err := m.Refresh(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.buckets[slug]
	if b == nil {
		return nil, store.ErrNotFound
	}
	if input.Title != nil {
		if v := strings.TrimSpace(*input.Title); v != "" {
			b.Title = v
		}
	}
	if input.Description != nil {
		b.Description = strings.TrimSpace(*input.Description)
	}
	if input.Admins != nil {
		admins := normalizeAdmins(*input.Admins)
		if len(admins.Emails) == 0 && len(admins.Roles) == 0 {
			return nil, fmt.Errorf("%w: at least one bucket admin is required", store.ErrBadRequest)
		}
		b.Admins = admins
	}
	b.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := writeMeta(b.Path, b.Meta); err != nil {
		return nil, err
	}
	cp := *b
	return &cp, nil
}

// Delete permanently removes a bucket and its entire directory on disk.
func (m *Manager) Delete(slug string) error {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if err := store.ValidateSlug(slug); err != nil {
		return fmt.Errorf("%w: %v", store.ErrBadRequest, err)
	}
	if err := m.Refresh(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.buckets[slug]
	if b == nil {
		return store.ErrNotFound
	}
	if m.evictHook != nil {
		m.evictHook(b.Path)
	}
	if err := os.RemoveAll(b.Path); err != nil {
		return err
	}
	delete(m.buckets, slug)
	return nil
}

func writeMeta(dir string, meta Meta) error {
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	target := filepath.Join(dir, metaDirName, bucketFile)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// IsAdmin reports whether the identity is an admin of this bucket. Empty admin
// rules deny access.
func (b *Bucket) IsAdmin(email string, roles []string) bool {
	if b == nil {
		return false
	}
	em := strings.ToLower(strings.TrimSpace(email))
	if em != "" {
		for _, pat := range b.Admins.Emails {
			if matchGlob(strings.ToLower(strings.TrimSpace(pat)), em) {
				return true
			}
		}
	}
	if len(roles) > 0 && len(b.Admins.Roles) > 0 {
		set := make(map[string]bool, len(roles))
		for _, r := range roles {
			set[strings.ToLower(strings.TrimSpace(r))] = true
		}
		for _, want := range b.Admins.Roles {
			if set[strings.ToLower(strings.TrimSpace(want))] {
				return true
			}
		}
	}
	return false
}

func matchGlob(pattern, value string) bool {
	if pattern == value {
		return true
	}
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

// AdminBuckets returns buckets the identity administers.
func (m *Manager) AdminBuckets(email string, roles []string) []*Bucket {
	all := m.List()
	out := make([]*Bucket, 0, len(all))
	for _, b := range all {
		if b.IsAdmin(email, roles) {
			out = append(out, b)
		}
	}
	return out
}

// StartAutoCommit periodically commits every bucket's git repository and
// performs a final snapshot when ctx is cancelled.
func (m *Manager) StartAutoCommit(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				m.CommitAll(shutCtx, "auto: shutdown snapshot")
				cancel()
				return
			case <-ticker.C:
				m.CommitAll(ctx, "auto: snapshot")
			}
		}
	}()
}

func (m *Manager) CommitAll(ctx context.Context, message string) {
	for _, b := range m.List() {
		if b.History == nil || !b.History.Enabled() {
			continue
		}
		_, _, _ = b.History.Commit(ctx, message)
	}
}

// FindShare resolves a share slug across all buckets. Slugs are globally unique
// across buckets.
func (m *Manager) FindShare(slug string) (*Bucket, *store.Share) {
	for _, b := range m.List() {
		if sh := b.Store.ResolveShare(slug); sh != nil {
			return b, sh
		}
	}
	return nil, nil
}

// FindShareByToken resolves a public share by its unguessable URL token across
// all buckets. Only shares with Access.Public == true are returned.
func (m *Manager) FindShareByToken(token string) (*Bucket, *store.Share) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, nil
	}
	for _, b := range m.List() {
		for _, sh := range b.Store.Shares() {
			if sh == nil || !sh.Access.Public {
				continue
			}
			cand := strings.TrimSpace(sh.TokenValue())
			if cand != "" && subtle.ConstantTimeCompare([]byte(token), []byte(cand)) == 1 {
				return b, sh
			}
		}
	}
	return nil, nil
}

// SlugInUse reports whether a share slug exists in any bucket.
func (m *Manager) SlugInUse(slug string) bool {
	for _, b := range m.List() {
		if b.Store.ResolveShare(slug) != nil {
			return true
		}
	}
	return false
}
