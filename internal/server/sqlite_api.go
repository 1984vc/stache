package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/1984vc/1984-stache/internal/history"
	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/store"
)

func writeSQLiteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrInvalidPath), errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrBadRequest),
		errors.Is(err, store.ErrExists), errors.Is(err, store.ErrConflict), errors.Is(err, store.ErrNotEmpty), errors.Is(err, store.ErrNestedShare):
		writeStoreError(w, err)
	case errors.Is(err, history.ErrBadSHA):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": err.Error()})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sqlite_error", "message": err.Error()})
	}
}

func sqliteActor(id *Identity) sqlitefs.Actor {
	if id == nil {
		return sqlitefs.Actor{}
	}
	return sqlitefs.Actor{Email: id.Email, Name: id.Name, Via: id.Via}
}

func (s *Server) handleSQLiteQuery(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket  string `json:"bucket"`
		Path    string `json:"path"`
		SQL     string `json:"sql"`
		Params  []any  `json:"params"`
		MaxRows int    `json:"max_rows"`
		SHA     string `json:"sha"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	if strings.TrimSpace(body.SHA) != "" {
		b, _, ok := s.requireBucketAdminManagement(w, r, body.Bucket)
		if !ok {
			return
		}
		if b.History == nil || !b.History.Enabled() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
			return
		}
		rel, err := store.CleanPath(body.Path, false)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		data, found, err := b.History.ShowOptional(r.Context(), body.SHA, rel)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		if !found {
			writeStoreError(w, store.ErrNotFound)
			return
		}
		res, err := sqlitefs.QueryBytes(r.Context(), data, body.SQL, body.Params, body.MaxRows)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		res.Path = apiPath(rel)
		writeJSON(w, http.StatusOK, res)
		return
	}
	b, id, rel, _, ok := s.requirePathRead(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	ctx := sqlitefs.WithActor(r.Context(), sqliteActor(id))
	res, err := sqlitefs.Query(ctx, b.Store, rel, body.SQL, body.Params, body.MaxRows)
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
		ForeignKeys    *bool   `json:"foreign_keys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	ctx := sqlitefs.WithActor(r.Context(), sqliteActor(id))
	res, err := sqlitefs.ExecWithOptions(ctx, b.Store, rel, body.SQL, body.Params, body.Create, body.ExpectedSHA256, sqlitefs.ExecOptions{ForeignKeys: body.ForeignKeys})
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	s.publishWatch(b.Slug, rel, "sqlite_exec", res.SHA256, actorFromIdentity(id))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSQLiteBatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket         string               `json:"bucket"`
		Path           string               `json:"path"`
		Statements     []sqlitefs.Statement `json:"statements"`
		Create         bool                 `json:"create"`
		ExpectedSHA256 *string              `json:"expected_sha256"`
		ForeignKeys    *bool                `json:"foreign_keys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, id, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	ctx := sqlitefs.WithActor(r.Context(), sqliteActor(id))
	res, err := sqlitefs.Batch(ctx, b.Store, rel, body.Statements, body.Create, body.ExpectedSHA256, sqlitefs.ExecOptions{ForeignKeys: body.ForeignKeys})
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	s.publishWatch(b.Slug, rel, "sqlite_batch", res.SHA256, actorFromIdentity(id))
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSQLiteDiff(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket        string   `json:"bucket"`
		Path          string   `json:"path"`
		FromSHA       string   `json:"from_sha"`
		ToSHA         string   `json:"to_sha"`
		Tables        []string `json:"tables"`
		MaxChanges    int      `json:"max_changes"`
		IncludeSchema *bool    `json:"include_schema"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request", "message": "invalid json"})
		return
	}
	b, _, ok := s.requireBucketAdminManagement(w, r, body.Bucket)
	if !ok {
		return
	}
	if b.History == nil || !b.History.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
		return
	}
	rel, err := store.CleanPath(body.Path, false)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var before, after []byte
	var fromLabel, toLabel string
	ctx := r.Context()
	if strings.TrimSpace(body.ToSHA) == "" {
		data, err := b.Store.ReadFileAdmin(rel)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		after = data
		if strings.TrimSpace(body.FromSHA) != "" {
			sha, err := b.History.ResolveCommit(ctx, body.FromSHA)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			fromLabel = sha
			old, found, err := b.History.ShowOptional(ctx, sha, rel)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			if found {
				before = old
			}
		} else {
			sha, err := b.History.LatestCommitForPath(ctx, rel)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			if sha != "" {
				fromLabel = sha
				old, found, err := b.History.ShowOptional(ctx, sha, rel)
				if err != nil {
					writeSQLiteError(w, err)
					return
				}
				if found {
					before = old
				}
			}
		}
	} else {
		toCommit, err := b.History.ResolveCommit(ctx, body.ToSHA)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		toLabel = toCommit
		data, found, err := b.History.ShowOptional(ctx, toCommit, rel)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		if !found {
			writeStoreError(w, store.ErrNotFound)
			return
		}
		after = data
		if strings.TrimSpace(body.FromSHA) != "" {
			fromCommit, err := b.History.ResolveCommit(ctx, body.FromSHA)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			fromLabel = fromCommit
			old, found, err := b.History.ShowOptional(ctx, fromCommit, rel)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			if found {
				before = old
			}
		} else {
			parent, has, err := b.History.ParentCommit(ctx, toCommit)
			if err != nil {
				writeSQLiteError(w, err)
				return
			}
			if has {
				fromLabel = parent
				old, found, err := b.History.ShowOptional(ctx, parent, rel)
				if err != nil {
					writeSQLiteError(w, err)
					return
				}
				if found {
					before = old
				}
			}
		}
	}
	res, err := sqlitefs.DiffBytes(ctx, before, after, sqlitefs.DiffOptions{
		Tables:        body.Tables,
		MaxChanges:    body.MaxChanges,
		IncludeSchema: body.IncludeSchema,
	})
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	res.Path = apiPath(rel)
	res.FromSHA = fromLabel
	res.ToSHA = toLabel
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSQLiteSchema(w http.ResponseWriter, r *http.Request) {
	bucket := bucketFromQuery(r)
	rawPath := r.URL.Query().Get("path")
	sha := strings.TrimSpace(r.URL.Query().Get("sha"))
	if sha != "" {
		b, _, ok := s.requireBucketAdminManagement(w, r, bucket)
		if !ok {
			return
		}
		if b.History == nil || !b.History.Enabled() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_disabled"})
			return
		}
		rel, err := store.CleanPath(rawPath, false)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		data, found, err := b.History.ShowOptional(r.Context(), sha, rel)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		if !found {
			writeStoreError(w, store.ErrNotFound)
			return
		}
		res, err := sqlitefs.SchemaBytes(r.Context(), data)
		if err != nil {
			writeSQLiteError(w, err)
			return
		}
		res.Path = apiPath(rel)
		writeJSON(w, http.StatusOK, res)
		return
	}
	b, id, rel, _, ok := s.requirePathRead(w, r, bucket, rawPath, false)
	if !ok {
		return
	}
	ctx := sqlitefs.WithActor(r.Context(), sqliteActor(id))
	res, err := sqlitefs.Schema(ctx, b.Store, rel)
	if err != nil {
		writeSQLiteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
