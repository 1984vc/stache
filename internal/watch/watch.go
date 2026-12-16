// Package watch provides a lightweight in-process pub/sub hub for filesystem
// and SQLite change events, used by the SSE /api/fs/watch endpoint.
package watch

import (
	"sync"
	"time"
)

type Event struct {
	ID        uint64 `json:"id"`
	Bucket    string `json:"bucket"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	SHA256    string `json:"sha256,omitempty"`
	UpdatedAt string `json:"updatedAt"`
	Actor     string `json:"actor,omitempty"`
}

type subscriber struct {
	bucket string
	ch     chan Event
}

type Hub struct {
	mu      sync.Mutex
	subs    map[uint64]*subscriber
	nextSub uint64
	nextID  uint64
	closed  bool
}

func NewHub() *Hub {
	return &Hub{subs: map[uint64]*subscriber{}}
}

// Subscribe registers a subscriber for one bucket. Slow subscribers drop the
// oldest buffered event rather than blocking publishers. The returned cancel
// function is idempotent.
func (h *Hub) Subscribe(bucket string) (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan Event, 64)
	if h.closed {
		close(ch)
		return ch, func() {}
	}
	h.nextSub++
	id := h.nextSub
	h.subs[id] = &subscriber{bucket: bucket, ch: ch}
	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		sub, ok := h.subs[id]
		if !ok {
			return
		}
		delete(h.subs, id)
		close(sub.ch)
	}
	return ch, cancel
}

// Publish emits an event to all subscribers for ev.Bucket.
func (h *Hub) Publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.nextID++
	ev.ID = h.nextID
	if ev.UpdatedAt == "" {
		ev.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	for _, sub := range h.subs {
		if sub.bucket != ev.Bucket {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Drop the oldest queued event to make room for the latest one.
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
}

// Close closes all subscriber channels and future publishes become no-ops.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for id, sub := range h.subs {
		close(sub.ch)
		delete(h.subs, id)
	}
}
