package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/store"
)

const maxSyncBytes = 100 << 20 // 100 MiB JSON sync payload (base64 fields included)

type syncChangeRequest struct {
	Op       string `json:"op"`
	Path     string `json:"path"`
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	SHA256   string `json:"sha256"`
}

type syncRequest struct {
	Bucket           string              `json:"bucket"`
	Path             string              `json:"path"`
	ExpectedRevision string              `json:"expected_revision"`
	Message          string              `json:"message"`
	Changes          []syncChangeRequest `json:"changes"`
}

func cleanSyncBase(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "/"
	}
	return store.CleanPath(raw, true)
}

func pathWithinSyncBase(base, rel string) bool {
	if base == "" {
		return rel != ""
	}
	return strings.HasPrefix(rel, base+"/")
}

func (s *Server) handleFSTree(w http.ResponseWriter, r *http.Request) {
	base, err := cleanSyncBase(r.URL.Query().Get("path"))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), base, true)
	if !ok {
		return
	}
	st, err := b.Store.Stat(rel)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if st.Type != "dir" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":   "not_a_directory",
			"message": "Sync trees require a directory path; use /api/fs/file for individual files.",
		})
		return
	}
	files, rev, err := b.Store.Tree(rel)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":   b.Slug,
		"path":     apiPath(rel),
		"revision": rev,
		"files":    files,
	})
}

func (s *Server) handleFSSync(w http.ResponseWriter, r *http.Request) {
	var body syncRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxSyncBytes})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	base, err := cleanSyncBase(body.Path)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	b, id, relBase, _, ok := s.requirePathWrite(w, r, body.Bucket, base, true)
	if !ok {
		return
	}
	if st, err := b.Store.Stat(relBase); err == nil {
		if st.Type != "dir" {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "not_a_directory",
				"message": "Sync root must be a directory path; use PUT /api/fs/file for individual files.",
			})
			return
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		writeStoreError(w, err)
		return
	}

	ops := make([]store.SyncChange, 0, len(body.Changes))
	for i, ch := range body.Changes {
		rel, err := store.CleanPath(ch.Path, false)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "bad_request",
				"message": fmt.Sprintf("change %d: invalid path: %v", i, err),
			})
			return
		}
		if !pathWithinSyncBase(relBase, rel) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":   "forbidden",
				"message": fmt.Sprintf("change /%s is outside sync root /%s", rel, relBase),
			})
			return
		}
		op := strings.ToLower(strings.TrimSpace(ch.Op))
		switch op {
		case "put":
			data := []byte(ch.Content)
			switch strings.ToLower(strings.TrimSpace(ch.Encoding)) {
			case "", "utf8", "utf-8", "text":
			case "base64":
				decoded, decErr := base64.StdEncoding.DecodeString(ch.Content)
				if decErr != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{
						"error":   "bad_request",
						"message": fmt.Sprintf("change %d: invalid base64 content: %v", i, decErr),
					})
					return
				}
				data = decoded
			default:
				writeJSON(w, http.StatusBadRequest, map[string]string{
					"error":   "bad_request",
					"message": fmt.Sprintf("change %d: unsupported encoding %q", i, ch.Encoding),
				})
				return
			}
			if len(data) > maxUploadBytes {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "too_large", "maxBytes": maxUploadBytes})
				return
			}
			if strings.TrimSpace(ch.SHA256) != "" {
				sum := sha256.Sum256(data)
				actual := hex.EncodeToString(sum[:])
				if !strings.EqualFold(strings.TrimSpace(ch.SHA256), actual) {
					writeJSON(w, http.StatusBadRequest, map[string]string{
						"error":   "checksum_mismatch",
						"message": fmt.Sprintf("change %d: content sha256 %s does not match declared %s", i, actual, ch.SHA256),
					})
					return
				}
			}
			ops = append(ops, store.SyncChange{Kind: "put", Path: rel, Data: data})
		case "delete":
			ops = append(ops, store.SyncChange{Kind: "delete", Path: rel})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error":   "bad_request",
				"message": fmt.Sprintf("change %d: unknown op %q (use put or delete)", i, ch.Op),
			})
			return
		}
	}

	result, err := b.Store.ApplySync(relBase, strings.TrimSpace(body.ExpectedRevision), ops)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	for _, st := range result.Writes {
		s.publishWatch(b.Slug, strings.TrimPrefix(st.Path, "/"), "write", st.SHA256, actorFromIdentity(id))
	}
	for _, rel := range result.Deletes {
		s.publishWatch(b.Slug, rel, "delete", "", actorFromIdentity(id))
	}

	files := result.Entries
	if files == nil {
		files = []store.TreeEntry{}
	}
	resp := map[string]any{
		"bucket":   b.Slug,
		"path":     apiPath(relBase),
		"revision": result.Revision,
		"files":    files,
		"applied": map[string]int{
			"written": len(result.Writes),
			"deleted": len(result.Deletes),
		},
	}

	committed := false
	commitSHA := ""
	historyWarning := ""
	if len(ops) > 0 && b.History != nil && b.History.Enabled() && !isScopedToken(id) && (id == nil || id.Via != "view") && s.isBucketAdmin(b, id) {
		message := strings.TrimSpace(body.Message)
		if message == "" {
			message = "sync: update " + apiPath(relBase)
		}
		sha, didCommit, commitErr := b.History.Commit(r.Context(), message)
		if commitErr != nil {
			historyWarning = commitErr.Error()
		} else {
			committed = didCommit
			commitSHA = sha
		}
	}
	resp["committed"] = committed
	if commitSHA != "" {
		resp["commit"] = commitSHA
	}
	if historyWarning != "" {
		resp["history_error"] = historyWarning
	}
	writeJSON(w, http.StatusOK, resp)
}
