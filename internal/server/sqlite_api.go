package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
)

func writeSQLiteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidPath), errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrBadRequest),
		errors.Is(err, store.ErrExists), errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotEmpty), errors.Is(err, store.ErrNestedShare):
		writeStoreError(w, err)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sqlite_error", "message": err.Error()})
	}
}

func (s *Server) handleSQLiteQuery(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket  string `json:"bucket"`
		Path    string `json:"path"`
		SQL     string `json:"sql"`
		Params  []any  `json:"params"`
		MaxRows int    `json:"max_rows"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	res, err := sqlitefs.Query(r.Context(), b.Store, rel, body.SQL, body.Params, body.MaxRows)
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSQLiteExec(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket         string  `json:"bucket"`
		Path           string  `json:"path"`
		SQL            string  `json:"sql"`
		Params         []any   `json:"params"`
		Create         bool    `json:"create"`
		ExpectedSHA256 *string `json:"expected_sha256"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, _, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	res, err := sqlitefs.Exec(r.Context(), b.Store, rel, body.SQL, body.Params, body.Create, body.ExpectedSHA256)
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
