package collab

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/Deln0r/ygo"
	"github.com/Deln0r/ygo/protocol"
	"github.com/gorilla/websocket"
)

const (
	compactThreshold = 50
	flushDebounce    = 2 * time.Second
)

var peerColors = []string{"#7c7bf7", "#4ade80", "#fbbf24", "#f472b6", "#38bdf8", "#a78bfa", "#fb923c"}

type User struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Color string `json:"color"`
}

type Manager struct {
	stateCache  *state.StoreCache
	upgrader    websocket.Upgrader
	allowedHost string

	mu    sync.Mutex
	rooms map[string]*room
}

func NewManager(stateCache *state.StoreCache, allowedOrigin string) *Manager {
	m := &Manager{
		stateCache: stateCache,
		rooms:      map[string]*room{},
	}
	m.upgrader = websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin == "" {
				return true
			}
			return allowedOrigin != "" && strings.EqualFold(origin, allowedOrigin)
		},
	}
	return m
}

func (m *Manager) Close() {
	m.mu.Lock()
	rooms := make([]*room, 0, len(m.rooms))
	for _, r := range m.rooms {
		rooms = append(rooms, r)
	}
	m.rooms = map[string]*room{}
	m.mu.Unlock()

	for _, r := range rooms {
		r.closeAndFlush()
	}
}

// NotifyPath alerts any active collaborative editor room for (storeRoot, fullRel)
// that the file on disk was modified externally (via HTTP API, MCP, or sync).
func (m *Manager) NotifyPath(storeRoot, fullRel string) {
	if m == nil || storeRoot == "" || fullRel == "" {
		return
	}
	fullRel = strings.TrimPrefix(fullRel, "/")
	m.mu.Lock()
	var targets []*room
	for _, rm := range m.rooms {
		if rm.st != nil && rm.st.Root() == storeRoot && rm.fullRel == fullRel {
			targets = append(targets, rm)
		}
	}
	m.mu.Unlock()
	for _, rm := range targets {
		rm.checkExternalChange()
	}
}

func (m *Manager) ServeWS(w http.ResponseWriter, r *http.Request, st *store.Store, sh *store.Share, relSub string, email, name string) {
	cleanSub, err := store.CleanPath(relSub, false)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	fullRel := cleanSub
	if sh.IsFile() {
		cleanSub = sh.File
		fullRel = sh.Path
	} else if sh.Path != "" {
		fullRel = sh.Path + "/" + cleanSub
	}
	if !st.Exists(fullRel) || st.IsDir(fullRel) {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	conn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	rm, err := m.getOrLoadRoom(st, sh, cleanSub, fullRel)
	if err != nil {
		_ = conn.WriteJSON(map[string]any{"type": "error", "message": err.Error()})
		_ = conn.Close()
		return
	}

	if name == "" {
		name = email
	}
	user := User{
		Email: email,
		Name:  name,
		Color: colorForEmail(email),
	}
	c := &client{
		room: rm,
		conn: conn,
		user: user,
		send: make(chan outMsg, 64),
	}

	rm.join(c)
	go c.writeLoop()
	c.readLoop()
	rm.leave(c)
}

func (m *Manager) getOrLoadRoom(st *store.Store, sh *store.Share, relSub, fullRel string) (*room, error) {
	// Key rooms by file path, not share slug, so overlapping shares that grant
	// write access to the same Markdown file share one Yjs document.
	key := st.Root() + ":" + fullRel
	m.mu.Lock()
	if existing, ok := m.rooms[key]; ok {
		m.mu.Unlock()
		existing.checkExternalChange()
		return existing, nil
	}
	m.mu.Unlock()

	stStore, err := m.stateCache.Get(st.StateDBPath(sh))
	if err != nil {
		return nil, err
	}
	if err := ensureCollabSchema(stStore.DB()); err != nil {
		return nil, err
	}

	raw, err := st.ReadFile(fullRel)
	if err != nil {
		return nil, err
	}
	front, body := splitFrontmatter(string(raw))
	srcSha := sha256Hex(raw)

	doc := ygo.NewDoc()
	seeded := false
	updateCount := 0

	var savedState []byte
	var savedSha, savedFront string
	var savedSeeded int
	err = stStore.DB().QueryRow(
		"SELECT state, source_sha256, frontmatter, seeded FROM collab WHERE path = ?", relSub,
	).Scan(&savedState, &savedSha, &savedFront, &savedSeeded)
	if err == nil && savedSeeded != 0 && savedSha == srcSha {
		if len(savedState) > 0 {
			_ = ygo.ApplyUpdate(doc, savedState)
		}
		rows, qErr := stStore.DB().Query("SELECT data FROM collab_updates WHERE path = ? ORDER BY id ASC", relSub)
		if qErr == nil {
			for rows.Next() {
				var upd []byte
				if rows.Scan(&upd) == nil && len(upd) > 0 {
					_ = ygo.ApplyUpdate(doc, upd)
					updateCount++
				}
			}
			rows.Close()
		}
		seeded = true
		if savedFront != "" {
			front = savedFront
		}
	}

	rm := &room{
		mgr:         m,
		st:          st,
		slug:        sh.Slug,
		relSub:      relSub,
		fullRel:     fullRel,
		db:          stStore.DB(),
		doc:         doc,
		seeded:      seeded,
		sourceSha:   srcSha,
		frontmatter: front,
		markdown:    body,
		updateCount: updateCount,
		clients:     map[*client]bool{},
	}

	m.mu.Lock()
	if existing, ok := m.rooms[key]; ok {
		m.mu.Unlock()
		return existing, nil
	}
	m.rooms[key] = rm
	m.mu.Unlock()
	return rm, nil
}

func ensureCollabSchema(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS collab (
  path TEXT PRIMARY KEY,
  state BLOB,
  source_sha256 TEXT NOT NULL,
  frontmatter TEXT NOT NULL,
  seeded INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS collab_updates (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  path TEXT NOT NULL,
  data BLOB NOT NULL,
  actor TEXT NOT NULL,
  ts TEXT NOT NULL
);
`)
	return err
}

type outMsg struct {
	msgType int
	data    []byte
}

type client struct {
	room *room
	conn *websocket.Conn
	user User
	send chan outMsg
}

func (c *client) sendBinary(data []byte) {
	select {
	case c.send <- outMsg{msgType: websocket.BinaryMessage, data: data}:
	default:
	}
}

func (c *client) sendJSON(v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.send <- outMsg{msgType: websocket.TextMessage, data: raw}:
	default:
	}
}

func (c *client) writeLoop() {
	for msg := range c.send {
		_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := c.conn.WriteMessage(msg.msgType, msg.data); err != nil {
			break
		}
	}
	_ = c.conn.Close()
}

func (c *client) readLoop() {
	defer c.conn.Close()
	for {
		msgType, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType == websocket.BinaryMessage {
			c.room.handleBinary(c, data)
		} else if msgType == websocket.TextMessage {
			c.room.handleControl(c, data)
		}
	}
}

type room struct {
	mgr         *Manager
	st          *store.Store
	slug        string
	relSub      string
	fullRel     string
	db          *sql.DB
	mu          sync.Mutex
	doc         *ygo.Doc
	seeded      bool
	seeder      *client
	sourceSha   string
	frontmatter string
	markdown    string
	pendingMD   *string
	lastDigest  string
	flushTimer  *time.Timer
	updateCount int
	clients     map[*client]bool
}

func (rm *room) join(c *client) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.clients[c] = true

	canSeed := false
	var mdPtr, fmPtr *string
	if !rm.seeded && rm.seeder == nil {
		rm.seeder = c
		canSeed = true
		md := rm.markdown
		fm := rm.frontmatter
		mdPtr = &md
		fmPtr = &fm
	}

	c.sendJSON(map[string]any{
		"type":        "hello",
		"stash":       rm.slug,
		"path":        rm.relSub,
		"sourceSha":   rm.sourceSha,
		"seeded":      rm.seeded,
		"canSeed":     canSeed,
		"markdown":    mdPtr,
		"frontmatter": fmPtr,
		"user":        c.user,
	})
	if rm.seeded {
		c.sendBinary(protocol.EncodeSyncMessage(protocol.StartSync(rm.doc)))
	}
}

func (rm *room) leave(c *client) {
	rm.mu.Lock()
	delete(rm.clients, c)
	close(c.send)

	if rm.seeder == c {
		rm.seeder = nil
		if !rm.seeded {
			for next := range rm.clients {
				rm.seeder = next
				next.sendJSON(map[string]any{
					"type":        "can_seed",
					"markdown":    rm.markdown,
					"frontmatter": rm.frontmatter,
					"sourceSha":   rm.sourceSha,
				})
				break
			}
		}
	}
	shouldFlush := len(rm.clients) == 0 && rm.pendingMD != nil
	rm.mu.Unlock()

	if shouldFlush {
		rm.flushNow()
	}
}

func (rm *room) checkExternalChange() {
	raw, err := rm.st.ReadFile(rm.fullRel)
	if err != nil {
		return
	}
	sha := sha256Hex(raw)
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if sha == rm.sourceSha {
		return
	}
	front, body := splitFrontmatter(string(raw))
	rm.sourceSha = sha
	rm.frontmatter = front
	rm.markdown = body
	rm.doc = ygo.NewDoc()
	rm.seeded = false
	rm.seeder = nil
	rm.pendingMD = nil
	rm.updateCount = 0
	_, _ = rm.db.Exec("DELETE FROM collab WHERE path = ?", rm.relSub)
	_, _ = rm.db.Exec("DELETE FROM collab_updates WHERE path = ?", rm.relSub)
	for peer := range rm.clients {
		peer.sendJSON(map[string]any{"type": "external_update", "sourceSha": sha})
	}
}

func (rm *room) handleBinary(sender *client, data []byte) {
	msg, _, err := protocol.Read(data)
	if err != nil {
		return
	}
	switch msg.Type {
	case protocol.MessageSync:
		rm.mu.Lock()
		reply, err := protocol.HandleSync(rm.doc, msg.Sync, sender)
		if err != nil && !errors.Is(err, protocol.ErrApply) {
			rm.mu.Unlock()
			return
		}
		if reply != nil {
			sender.sendBinary(protocol.EncodeSyncMessage(reply))
		}
		if (msg.Sync.Type == protocol.SyncUpdate || msg.Sync.Type == protocol.SyncStep2) && len(msg.Sync.Payload) > 0 {
			rm.persistUpdateLocked(msg.Sync.Payload, sender.user.Email)
			broadcast := protocol.EncodeSyncMessage(protocol.EncodeUpdate(msg.Sync.Payload))
			for peer := range rm.clients {
				if peer != sender {
					peer.sendBinary(broadcast)
				}
			}
		}
		rm.mu.Unlock()
	case protocol.MessageAwareness:
		rm.mu.Lock()
		for peer := range rm.clients {
			if peer != sender {
				peer.sendBinary(data)
			}
		}
		rm.mu.Unlock()
	}
}

func (rm *room) handleControl(sender *client, raw []byte) {
	var env struct {
		Type      string `json:"type"`
		Update    string `json:"update"`
		SourceSha string `json:"sourceSha"`
		Markdown  string `json:"markdown"`
		Digest    string `json:"digest"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	switch env.Type {
	case "seed":
		rm.mu.Lock()
		if rm.seeded || rm.seeder != sender || env.SourceSha != rm.sourceSha {
			rm.mu.Unlock()
			return
		}
		upd, err := base64.StdEncoding.DecodeString(env.Update)
		if err != nil || len(upd) == 0 {
			rm.mu.Unlock()
			sender.sendJSON(map[string]any{"type": "error", "message": "invalid seed payload"})
			return
		}
		if err := ygo.ApplyUpdate(rm.doc, upd); err != nil {
			rm.mu.Unlock()
			sender.sendJSON(map[string]any{"type": "error", "message": fmt.Sprintf("seed apply failed: %v", err)})
			return
		}
		rm.seeded = true
		rm.seeder = nil
		rm.compactLocked()
		fullUpd := protocol.EncodeSyncMessage(protocol.EncodeUpdate(ygo.EncodeStateAsUpdate(rm.doc)))
		for peer := range rm.clients {
			peer.sendJSON(map[string]any{"type": "seeded"})
			if peer != sender {
				peer.sendBinary(fullUpd)
			}
		}
		rm.mu.Unlock()

	case "snapshot":
		rm.mu.Lock()
		if env.Digest != "" && env.Digest == rm.lastDigest {
			rm.mu.Unlock()
			return
		}
		md := env.Markdown
		rm.pendingMD = &md
		rm.lastDigest = env.Digest
		if rm.flushTimer != nil {
			rm.flushTimer.Stop()
		}
		rm.flushTimer = time.AfterFunc(flushDebounce, rm.flushNow)
		rm.mu.Unlock()

	case "flush":
		rm.flushNow()
	}
}

func (rm *room) flushNow() {
	rm.mu.Lock()
	if rm.flushTimer != nil {
		rm.flushTimer.Stop()
		rm.flushTimer = nil
	}
	if rm.pendingMD == nil {
		rm.mu.Unlock()
		return
	}
	md := *rm.pendingMD
	rm.pendingMD = nil
	content := rm.frontmatter + md
	rm.mu.Unlock()

	st, err := rm.st.WriteFile(rm.fullRel, []byte(content), "text/markdown; charset=utf-8")
	if err != nil {
		return
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rm.mu.Lock()
	rm.sourceSha = st.SHA256
	rm.markdown = md
	_, _ = rm.db.Exec(
		"UPDATE collab SET source_sha256 = ?, updated_at = ? WHERE path = ?",
		st.SHA256, now, rm.relSub,
	)
	for peer := range rm.clients {
		peer.sendJSON(map[string]any{
			"type":    "saved",
			"buildId": st.SHA256[:12],
			"at":      now,
		})
	}
	rm.mu.Unlock()
}

func (rm *room) closeAndFlush() {
	rm.flushNow()
	rm.mu.Lock()
	for c := range rm.clients {
		_ = c.conn.Close()
	}
	rm.mu.Unlock()
}

func (rm *room) persistUpdateLocked(upd []byte, actor string) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = rm.db.Exec(
		"INSERT INTO collab_updates (path, data, actor, ts) VALUES (?, ?, ?, ?)",
		rm.relSub, upd, actor, now,
	)
	rm.updateCount++
	if rm.updateCount >= compactThreshold {
		rm.compactLocked()
	}
}

func (rm *room) compactLocked() {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	stateBytes := ygo.EncodeStateAsUpdate(rm.doc)
	tx, err := rm.db.BeginTx(context.Background(), nil)
	if err != nil {
		return
	}
	_, err = tx.Exec(`
INSERT INTO collab (path, state, source_sha256, frontmatter, seeded, updated_at)
VALUES (?, ?, ?, ?, 1, ?)
ON CONFLICT(path) DO UPDATE SET state=excluded.state, source_sha256=excluded.source_sha256,
  frontmatter=excluded.frontmatter, seeded=1, updated_at=excluded.updated_at`,
		rm.relSub, stateBytes, rm.sourceSha, rm.frontmatter, now)
	if err == nil {
		_, err = tx.Exec("DELETE FROM collab_updates WHERE path = ?", rm.relSub)
	}
	if err == nil {
		_ = tx.Commit()
		rm.updateCount = 0
	} else {
		_ = tx.Rollback()
	}
}

func splitFrontmatter(src string) (frontmatter, body string) {
	if !strings.HasPrefix(src, "---\n") && !strings.HasPrefix(src, "---\r\n") {
		return "", src
	}
	rest := src[4:]
	if strings.HasPrefix(src, "---\r\n") {
		rest = src[5:]
	}
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", src
	}
	end := idx + 4
	if strings.HasPrefix(src, "---\r\n") {
		end += 5
	} else {
		end += 4
	}
	if end < len(src) && src[end] == '\r' {
		end++
	}
	if end < len(src) && src[end] == '\n' {
		end++
	}
	return src[:end], src[end:]
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func colorForEmail(email string) string {
	var h int
	for _, r := range email {
		h = (h*31 + int(r)) & 0x7fffffff
	}
	return peerColors[h%len(peerColors)]
}
