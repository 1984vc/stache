package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func watchPathMatches(watchedRel, eventAPIPath string) bool {
	watched := strings.Trim(strings.TrimSpace(watchedRel), "/")
	if watched == "" {
		return true
	}
	ev := strings.Trim(strings.TrimSpace(eventAPIPath), "/")
	if ev == "" {
		return true
	}
	return ev == watched || strings.HasPrefix(ev, watched+"/") || strings.HasPrefix(watched, ev+"/")
}

func (s *Server) handleFSWatch(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	b, id, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), raw, true)
	if !ok {
		return
	}
	if s.watchHub == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "watch_unavailable"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming_unsupported"})
		return
	}
	ch, cancel := s.watchHub.Subscribe(b.Slug)
	defer cancel()

	hdr := w.Header()
	hdr.Set("Content-Type", "text/event-stream; charset=utf-8")
	hdr.Set("Cache-Control", "no-cache, no-transform")
	hdr.Set("Connection", "keep-alive")
	hdr.Set("X-Accel-Buffering", "no")
	hdr.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !watchPathMatches(rel, ev.Path) {
				continue
			}
			if id == nil {
				ev.Actor = ""
			}
			raw, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "id: %d\nevent: change\ndata: %s\n\n", ev.ID, raw)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}
