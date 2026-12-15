package collab

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/Deln0r/ygo"
	"github.com/Deln0r/ygo/protocol"
	"github.com/gorilla/websocket"
)

func TestCollabRejectsForeignKeyOrigin(t *testing.T) {
	cache := state.NewCache()
	defer cache.CloseAll()
	mgr := NewManager(cache, "https://stache.example.com")

	req := httptest.NewRequest(http.MethodGet, "https://stache.example.com/api/stashes/docs/collab", nil)
	req.Header.Set("Origin", "https://staches.example.com")
	if mgr.upgrader.CheckOrigin(req) {
		t.Fatalf("foreign origin should be rejected")
	}
	req.Header.Set("Origin", "https://stache.example.com")
	if !mgr.upgrader.CheckOrigin(req) {
		t.Fatalf("matching origin should be allowed")
	}
}

func TestCollabSeedSyncAndFlush(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	_, _ = st.WriteFile("docs/note.md", []byte("---\ntitle: Doc\n---\nHello world\n"), "")
	slug := "docs"
	sh, _, err := st.ShareDirectory("docs", store.ShareInput{Slug: &slug}, "alice@1984.vc")
	if err != nil {
		t.Fatalf("ShareDirectory: %v", err)
	}

	cache := state.NewCache()
	defer cache.CloseAll()
	mgr := NewManager(cache, "https://stache.example.com")
	defer mgr.Close()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mgr.ServeWS(w, r, st, &sh, "note.md", r.URL.Query().Get("email"), "User")
	}))
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "?email=alice@1984.vc"
	c1, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()

	// 1. c1 receives hello with canSeed=true and frontmatter stripped.
	var hello map[string]any
	if err := c1.ReadJSON(&hello); err != nil {
		t.Fatalf("read hello: %v", err)
	}
	if hello["type"] != "hello" || hello["canSeed"] != true || hello["markdown"] != "Hello world\n" {
		t.Fatalf("unexpected hello: %+v", hello)
	}

	// 2. c1 seeds a Yjs doc and sends seed control message.
	d1 := ygo.NewDoc()
	txn := d1.WriteTxn()
	ygo.TextIn(txn, "default").Insert(txn, 0, "Hello world")
	txn.Commit()
	seedB64 := base64.StdEncoding.EncodeToString(ygo.EncodeStateAsUpdate(d1))
	if err := c1.WriteJSON(map[string]any{
		"type":      "seed",
		"update":    seedB64,
		"sourceSha": hello["sourceSha"],
	}); err != nil {
		t.Fatalf("write seed: %v", err)
	}

	var seeded map[string]any
	if err := c1.ReadJSON(&seeded); err != nil || seeded["type"] != "seeded" {
		t.Fatalf("expected seeded ack, got %+v %v", seeded, err)
	}

	// 3. Second peer connects and syncs the seeded doc via y-protocols binary frames.
	c2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"?email=bob@1984.vc", nil)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()

	var hello2 map[string]any
	if err := c2.ReadJSON(&hello2); err != nil || hello2["seeded"] != true {
		t.Fatalf("expected seeded=true for c2, got %+v %v", hello2, err)
	}

	d2 := ygo.NewDoc()
	// Read server's sync step 1 and send c2's sync step 1.
	_, serverStep1, err := c2.ReadMessage()
	if err != nil {
		t.Fatalf("c2 read step1: %v", err)
	}
	_ = serverStep1
	if err := c2.WriteMessage(websocket.BinaryMessage, protocol.EncodeSyncMessage(protocol.StartSync(d2))); err != nil {
		t.Fatalf("c2 write step1: %v", err)
	}
	_, serverStep2, err := c2.ReadMessage()
	if err != nil {
		t.Fatalf("c2 read step2: %v", err)
	}
	m, _, err := protocol.Read(serverStep2)
	if err != nil {
		t.Fatalf("protocol.Read: %v", err)
	}
	if _, err := protocol.HandleSync(d2, m.Sync, "server"); err != nil {
		t.Fatalf("HandleSync: %v", err)
	}
	if got := ygo.NewText(d2, "default").String(); got != "Hello world" {
		t.Fatalf("c2 synced text = %q, want %q", got, "Hello world")
	}

	// 4. c1 sends markdown snapshot + flush -> file on disk preserves frontmatter!
	_ = c1.WriteJSON(map[string]any{"type": "snapshot", "markdown": "Updated body\n", "digest": "d1"})
	_ = c1.WriteJSON(map[string]any{"type": "flush"})

	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	var saved map[string]any
	if err := c1.ReadJSON(&saved); err != nil || saved["type"] != "saved" {
		t.Fatalf("expected saved ack, got %+v %v", saved, err)
	}
	disk, _ := st.ReadFile("docs/note.md")
	if string(disk) != "---\ntitle: Doc\n---\nUpdated body\n" {
		t.Fatalf("disk content = %q", string(disk))
	}
}
