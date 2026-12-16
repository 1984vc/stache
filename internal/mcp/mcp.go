package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/guides"
	"github.com/1984vc/1984-stache/internal/js"
	"github.com/1984vc/1984-stache/internal/search"
	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/1984vc/1984-stache/internal/version"
)

type Actor struct {
	Email   string
	Name    string
	Roles   []string
	Scope   string
	IsAdmin bool // instance-level admin (bucket management)
	Via     string
}

type BearerAuthenticator func(r *http.Request) *Actor

type Handler struct {
	cfg        config.Config
	buckets    *buckets.Manager
	stateCache *state.StoreCache
	authFn     BearerAuthenticator
}

func New(cfg config.Config, bm *buckets.Manager, stateCache *state.StoreCache, authFn BearerAuthenticator) *Handler {
	return &Handler{
		cfg:        cfg,
		buckets:    bm,
		stateCache: stateCache,
		authFn:     authFn,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var actor *Actor
	if h.authFn != nil {
		actor = h.authFn(r)
	}
	if actor == nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, h.cfg.PublicOrigin))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "Bearer token required for /mcp."})
		return
	}

	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	// Notifications have no ID -> 202 Accepted.
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities": map[string]any{
					"tools":     map[string]any{},
					"resources": map[string]any{},
				},
				"serverInfo":   map[string]any{"name": "stache", "version": version.Version},
				"instructions": "Stache is a set of independent filesystem buckets (for example team and mdp). Every filesystem, share, state, search, history, SQLite and JavaScript tool is scoped to one bucket; only mv/cp can cross buckets and only when the caller is an admin of both. Use list_buckets first, then pass bucket on each call. Inside a bucket, use ls/stat/read_file/write_file/edit_file/glob_files/grep_files, sqlite_query/sqlite_exec, run_js, share_directory/update_share/unshare_directory, and state/comments tools. Per-stache metadata lives in the bucket's hidden .stache/share.json (readable by bucket admins). When building an interactive HTML + SQLite app, dashboard, CRM, tracker, or viewer in Stache, call get_guide (topic: \"apps\") or read MCP resource stache://guides/apps first for the zero-build single-file architecture, auth/CSRF/CAS rules, and copy-pasteable CSS+JS starter kit.",
			},
		})
	case "ping":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "resources/list":
		all := guides.All()
		resList := make([]map[string]any, 0, len(all))
		for _, g := range all {
			resList = append(resList, map[string]any{
				"uri":         g.URI,
				"name":        g.Name,
				"description": g.Description,
				"mimeType":    g.MimeType,
			})
		}
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": resList},
		})
	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.URI) == "" {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &rpcError{Code: -32602, Message: "invalid params: uri is required"},
			})
			return
		}
		g, ok := guides.ByURI(strings.TrimSpace(params.URI))
		if !ok {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &rpcError{Code: -32002, Message: "resource not found: " + params.URI},
			})
			return
		}
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"contents": []map[string]any{{
					"uri":      g.URI,
					"mimeType": g.MimeType,
					"text":     g.Content,
				}},
			},
		})
	case "tools/list":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &rpcError{Code: -32602, Message: "invalid params"},
			})
			return
		}
		res, isErr := h.callTool(r.Context(), actor, params.Name, params.Arguments)
		var text string
		if s, ok := res.(string); ok {
			text = s
		} else {
			rawText, _ := json.MarshalIndent(res, "", "  ")
			text = string(rawText)
		}
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": text}},
				"isError": isErr,
			},
		})
	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0", ID: req.ID,
			Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		})
	}
}

func (h *Handler) isBucketAdmin(actor *Actor, b *buckets.Bucket) bool {
	if actor == nil || b == nil {
		return false
	}
	if actor.Via == "admin-token" {
		return true
	}
	return b.IsAdmin(actor.Email, actor.Roles)
}

func (h *Handler) isInstanceAdmin(actor *Actor) bool {
	if actor == nil {
		return false
	}
	return actor.IsAdmin || actor.Via == "admin-token"
}

func actorReadOnly(actor *Actor) bool {
	if actor == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(actor.Scope)) {
	case "read", "readonly", "read-only", "read_only":
		return true
	}
	return false
}

var mutatingMCPTools = map[string]bool{
	"create_bucket":     true,
	"update_bucket":     true,
	"mkdir":             true,
	"mv":                true,
	"cp":                true,
	"rm":                true,
	"write_file":        true,
	"edit_file":         true,
	"run_js":            true,
	"sqlite_exec":       true,
	"share_directory":   true,
	"update_share":      true,
	"unshare_directory": true,
	"put_state":         true,
	"patch_state":       true,
	"reset_state":       true,
	"add_comment":       true,
	"resolve_comment":   true,
}

func actorMatchesAccess(a store.Access, actor *Actor) bool {
	if a.Public {
		return true
	}
	if actor == nil {
		return false
	}
	if a.Members && actor.Email != "" {
		return true
	}
	email := strings.ToLower(strings.TrimSpace(actor.Email))
	for _, pat := range a.Emails {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p == email {
			return true
		}
		if ok, err := path.Match(p, email); err == nil && ok {
			return true
		}
	}
	if len(a.Roles) > 0 && len(actor.Roles) > 0 {
		roleSet := make(map[string]bool, len(actor.Roles))
		for _, r := range actor.Roles {
			roleSet[strings.ToLower(strings.TrimSpace(r))] = true
		}
		for _, want := range a.Roles {
			if roleSet[strings.ToLower(strings.TrimSpace(want))] {
				return true
			}
		}
	}
	return false
}

func (h *Handler) requirePathAccess(actor *Actor, slug, rawPath string, allowRoot, write bool) (*buckets.Bucket, string, bool, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, "", false, errors.New("bucket is required")
	}
	b := h.buckets.Get(strings.ToLower(slug))
	if b == nil {
		return nil, "", false, fmt.Errorf("bucket %q not found", slug)
	}
	if h.isBucketAdmin(actor, b) {
		var (
			rel string
			err error
		)
		if write {
			rel, err = store.CleanPath(rawPath, allowRoot)
		} else {
			rel, err = store.CleanPathMeta(rawPath, allowRoot)
		}
		if err != nil {
			return nil, "", false, err
		}
		return b, rel, true, nil
	}
	rel, err := store.CleanPath(rawPath, allowRoot)
	if err != nil {
		return nil, "", false, err
	}
	sh := b.Store.ShareForPath(rel)
	if sh == nil || !actorMatchesAccess(sh.Access, actor) {
		return nil, "", false, fmt.Errorf("forbidden: no access to %s/%s", b.Slug, rel)
	}
	if write && !sh.Access.Write {
		return nil, "", false, fmt.Errorf("forbidden: share %q is read-only", sh.Slug)
	}
	return b, rel, false, nil
}

func (h *Handler) requireBucket(actor *Actor, slug string) (*buckets.Bucket, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, errors.New("bucket is required")
	}
	b := h.buckets.Get(slug)
	if b == nil {
		return nil, fmt.Errorf("bucket %q not found", slug)
	}
	if !h.isBucketAdmin(actor, b) {
		return nil, fmt.Errorf("forbidden: not an admin of bucket %q", slug)
	}
	return b, nil
}

func (h *Handler) requireBucketManager(actor *Actor, slug string) (*buckets.Bucket, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, errors.New("bucket is required")
	}
	b := h.buckets.Get(slug)
	if b == nil {
		return nil, fmt.Errorf("bucket %q not found", slug)
	}
	if !h.isBucketAdmin(actor, b) {
		return nil, fmt.Errorf("forbidden: not an admin of bucket %q", slug)
	}
	return b, nil
}

func (h *Handler) requireShare(actor *Actor, slug string) (*buckets.Bucket, *store.Share, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, nil, errors.New("slug is required")
	}
	b, sh := h.buckets.FindShare(slug)
	if sh == nil {
		return nil, nil, store.ErrNotFound
	}
	if !h.isBucketAdmin(actor, b) {
		return nil, nil, fmt.Errorf("forbidden: not an admin of bucket %q", b.Slug)
	}
	return b, sh, nil
}

func (h *Handler) callTool(ctx context.Context, actor *Actor, name string, rawArgs json.RawMessage) (any, bool) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	fail := func(err error) (any, bool) {
		var ce *store.ConflictError
		if errors.As(err, &ce) {
			return map[string]any{
				"error":    "conflict",
				"message":  ce.Error(),
				"path":     "/" + ce.Path,
				"expected": ce.Expected,
				"actual":   ce.Actual,
			}, true
		}
		return map[string]any{"error": err.Error()}, true
	}

	if actorReadOnly(actor) && mutatingMCPTools[name] {
		return map[string]any{"error": "forbidden: token is read-only"}, true
	}

	switch name {
	case "get_guide":
		var a struct {
			Topic string `json:"topic"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return fail(err)
		}
		g, ok := guides.ByTopic(strings.TrimSpace(a.Topic))
		if !ok {
			return fail(fmt.Errorf("unknown guide topic %q (available: apps)", a.Topic))
		}
		return g.Content, false

	case "list_buckets":
		list := h.buckets.AdminBuckets(actor.Email, actor.Roles)
		if actor.Via == "admin-token" {
			list = h.buckets.List()
		}
		out := make([]map[string]any, 0, len(list))
		for _, b := range list {
			out = append(out, bucketMap(b))
		}
		return map[string]any{"buckets": out, "canCreate": h.isInstanceAdmin(actor)}, false

	case "create_bucket":
		if !h.isInstanceAdmin(actor) {
			return fail(errors.New("forbidden: instance admin required to create buckets"))
		}
		var a buckets.CreateInput
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return fail(err)
		}
		b, err := h.buckets.Create(a, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": bucketMap(b)}, false

	case "update_bucket":
		var a struct {
			Slug        string          `json:"slug"`
			Title       *string         `json:"title"`
			Description *string         `json:"description"`
			Admins      *buckets.Admins `json:"admins"`
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return fail(err)
		}
		if _, err := h.requireBucketManager(actor, a.Slug); err != nil {
			return fail(err)
		}
		b, err := h.buckets.Update(a.Slug, buckets.UpdateInput{Title: a.Title, Description: a.Description, Admins: a.Admins})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": bucketMap(b)}, false

	case "ls":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, true, false)
		if err != nil {
			return fail(err)
		}
		var entries []store.Entry
		if isAdmin {
			entries, err = b.Store.ListAdmin(rel)
		} else {
			entries, err = b.Store.List(rel)
		}
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "path": apiPath(rel), "entries": entries}, false

	case "stat":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, true, false)
		if err != nil {
			return fail(err)
		}
		var st store.Stat
		if isAdmin {
			st, err = b.Store.StatAdmin(rel)
		} else {
			st, err = b.Store.Stat(rel)
		}
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "stat": st}, false

	case "mkdir":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		if err := b.Store.MkdirAll(rel); err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "created": true, "path": apiPath(rel)}, false

	case "mv":
		var a struct {
			Bucket     string `json:"bucket"`
			FromBucket string `json:"from_bucket"`
			ToBucket   string `json:"to_bucket"`
			From       string `json:"from"`
			To         string `json:"to"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		fb, tb := strings.TrimSpace(a.FromBucket), strings.TrimSpace(a.ToBucket)
		if fb == "" {
			fb = strings.TrimSpace(a.Bucket)
		}
		if tb == "" {
			tb = strings.TrimSpace(a.Bucket)
		}
		src, from, srcAdmin, err := h.requirePathAccess(actor, fb, a.From, false, true)
		if err != nil {
			return fail(err)
		}
		dst, to, _, err := h.requirePathAccess(actor, tb, a.To, false, true)
		if err != nil {
			return fail(err)
		}
		if !srcAdmin {
			if sh := src.Store.ShareForPath(from); sh != nil && sh.Path == from {
				return fail(errors.New("forbidden: cannot move the shared root directory"))
			}
		}
		if src == dst {
			err = src.Store.Move(from, to)
		} else {
			err = dst.Store.MoveFromStore(src.Store, from, to)
		}
		if err != nil {
			return fail(err)
		}
		return map[string]any{"moved": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to)}, false

	case "cp":
		var a struct {
			Bucket     string `json:"bucket"`
			FromBucket string `json:"from_bucket"`
			ToBucket   string `json:"to_bucket"`
			From       string `json:"from"`
			To         string `json:"to"`
			Recursive  bool   `json:"recursive"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		fb, tb := strings.TrimSpace(a.FromBucket), strings.TrimSpace(a.ToBucket)
		if fb == "" {
			fb = strings.TrimSpace(a.Bucket)
		}
		if tb == "" {
			tb = strings.TrimSpace(a.Bucket)
		}
		src, from, _, err := h.requirePathAccess(actor, fb, a.From, false, false)
		if err != nil {
			return fail(err)
		}
		dst, to, _, err := h.requirePathAccess(actor, tb, a.To, false, true)
		if err != nil {
			return fail(err)
		}
		if src == dst {
			err = src.Store.Copy(from, to, a.Recursive)
		} else {
			err = dst.Store.CopyFromStore(src.Store, from, to, a.Recursive)
		}
		if err != nil {
			return fail(err)
		}
		return map[string]any{"copied": true, "from_bucket": src.Slug, "to_bucket": dst.Slug, "from": apiPath(from), "to": apiPath(to)}, false

	case "rm":
		var a struct {
			Bucket    string `json:"bucket"`
			Path      string `json:"path"`
			Recursive bool   `json:"recursive"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		if !isAdmin {
			if sh := b.Store.ShareForPath(rel); sh != nil && sh.Path == rel {
				return fail(errors.New("forbidden: cannot delete the shared root directory"))
			}
		}
		if err := b.Store.Delete(rel, a.Recursive); err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "deleted": true, "path": apiPath(rel)}, false

	case "read_file":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, false)
		if err != nil {
			return fail(err)
		}
		var (
			data []byte
			st   store.Stat
		)
		if isAdmin {
			data, err = b.Store.ReadFileAdmin(rel)
			st, _ = b.Store.StatAdmin(rel)
		} else {
			data, err = b.Store.ReadFile(rel)
			st, _ = b.Store.Stat(rel)
		}
		if err != nil {
			return fail(err)
		}
		lines := strings.Split(string(data), "\n")
		total := len(lines)
		start := 0
		if a.Offset > 1 {
			start = a.Offset - 1
		}
		if start > total {
			start = total
		}
		end := total
		if a.Limit > 0 && start+a.Limit < end {
			end = start + a.Limit
		}
		return map[string]any{
			"bucket":     b.Slug,
			"path":       st.Path,
			"sha256":     st.SHA256,
			"size":       st.Size,
			"totalLines": total,
			"offset":     start + 1,
			"content":    strings.Join(lines[start:end], "\n"),
		}, false

	case "write_file":
		var a struct {
			Bucket         string  `json:"bucket"`
			Path           string  `json:"path"`
			Content        string  `json:"content"`
			ExpectedSHA256 *string `json:"expected_sha256"`
			CreateOnly     bool    `json:"create_only"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		st, err := b.Store.WriteFileCAS(rel, []byte(a.Content), "", a.ExpectedSHA256, a.CreateOnly)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "file": st}, false

	case "edit_file":
		var a struct {
			Bucket         string  `json:"bucket"`
			Path           string  `json:"path"`
			OldText        string  `json:"old_text"`
			NewText        string  `json:"new_text"`
			ReplaceAll     bool    `json:"replace_all"`
			ExpectedSHA256 *string `json:"expected_sha256"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		a.Path = rel
		if a.OldText == "" {
			return fail(errors.New("old_text is required"))
		}
		tx := b.Store.BeginTx()
		if a.ExpectedSHA256 != nil {
			if err := tx.ExpectSHA256(a.Path, *a.ExpectedSHA256); err != nil {
				return fail(err)
			}
		}
		raw, err := tx.ReadFile(a.Path)
		if err != nil {
			return fail(err)
		}
		text := string(raw)
		count := strings.Count(text, a.OldText)
		if count == 0 {
			return fail(errors.New("old_text not found in file"))
		}
		if count > 1 && !a.ReplaceAll {
			return fail(fmt.Errorf("old_text matched %d times; provide more context or set replace_all=true", count))
		}
		var updated string
		if a.ReplaceAll {
			updated = strings.ReplaceAll(text, a.OldText, a.NewText)
		} else {
			updated = strings.Replace(text, a.OldText, a.NewText, 1)
		}
		if err := tx.WriteFile(a.Path, []byte(updated)); err != nil {
			return fail(err)
		}
		stats, err := tx.Commit()
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "replacements": count, "file": stats[0]}, false

	case "glob_files":
		var a struct {
			Bucket  string `json:"bucket"`
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Limit   int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		matches, err := search.Glob(b.Store, a.Path, a.Pattern, a.Limit)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "matches": matches}, false

	case "grep_files":
		var a struct {
			Bucket        string `json:"bucket"`
			Pattern       string `json:"pattern"`
			Path          string `json:"path"`
			Include       string `json:"include"`
			CaseSensitive *bool  `json:"case_sensitive"`
			Literal       bool   `json:"literal"`
			Limit         int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		cs := true
		if a.CaseSensitive != nil {
			cs = *a.CaseSensitive
		}
		matches, truncated, err := search.Grep(ctx, b.Store, search.GrepOptions{
			Pattern:       a.Pattern,
			BasePath:      a.Path,
			Include:       a.Include,
			CaseSensitive: cs,
			Literal:       a.Literal,
			Limit:         a.Limit,
		})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "matches": matches, "truncated": truncated}, false

	case "run_js":
		var a struct {
			Bucket    string `json:"bucket"`
			Code      string `json:"code"`
			DryRun    bool   `json:"dry_run"`
			TimeoutMS int    `json:"timeout_ms"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if strings.TrimSpace(a.Code) == "" {
			return fail(errors.New("code is required"))
		}
		res, err := js.Run(ctx, b.Store, a.Code, js.Options{
			DryRun:  a.DryRun,
			Timeout: time.Duration(a.TimeoutMS) * time.Millisecond,
		})
		if err != nil {
			return fail(err)
		}
		return res, false

	case "sqlite_query":
		var a struct {
			Bucket  string `json:"bucket"`
			Path    string `json:"path"`
			SQL     string `json:"sql"`
			Params  []any  `json:"params"`
			MaxRows int    `json:"max_rows"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, false)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.Query(ctx, b.Store, rel, a.SQL, a.Params, a.MaxRows)
		if err != nil {
			return fail(err)
		}
		return res, false

	case "sqlite_exec":
		var a struct {
			Bucket         string  `json:"bucket"`
			Path           string  `json:"path"`
			SQL            string  `json:"sql"`
			Params         []any   `json:"params"`
			Create         bool    `json:"create"`
			ExpectedSHA256 *string `json:"expected_sha256"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.Exec(ctx, b.Store, rel, a.SQL, a.Params, a.Create, a.ExpectedSHA256)
		if err != nil {
			return fail(err)
		}
		return res, false

	case "share_directory":
		var a struct {
			Bucket string  `json:"bucket"`
			Path   *string `json:"path"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if a.Path == nil {
			return fail(errors.New("path is required"))
		}
		if a.Slug == nil || strings.TrimSpace(*a.Slug) == "" {
			cleanPath, err := store.CleanPath(*a.Path, true)
			if err != nil {
				return fail(err)
			}
			slug := h.shareSlugFor(b, cleanPath)
			a.Slug = &slug
		} else if other, existing := h.buckets.FindShare(strings.TrimSpace(*a.Slug)); existing != nil && other != nil && other.Slug != b.Slug {
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", *a.Slug, other.Slug))
		}
		sh, created, err := b.Store.ShareDirectory(*a.Path, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		if other, existing := h.buckets.FindShare(sh.Slug); existing != nil && other != nil && other.Slug != b.Slug {
			_, _ = b.Store.Unshare(sh.Slug)
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", sh.Slug, other.Slug))
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + publicViewerURL(b.Slug, sh.Path), "created": created}, false

	case "update_share":
		var a struct {
			Slug string `json:"slug"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		updated, err := b.Store.UpdateShare(sh.Slug, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": updated, "bucket": b.Slug, "path": apiPath(updated.Path), "url": h.cfg.PublicOrigin + publicViewerURL(b.Slug, updated.Path)}, false

	case "get_share":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + publicViewerURL(b.Slug, sh.Path)}, false

	case "list_shares":
		var a struct {
			Bucket string `json:"bucket"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		shares := b.Store.Shares()
		out := make([]map[string]any, 0, len(shares))
		for _, sh := range shares {
			out = append(out, map[string]any{
				"slug":   sh.Slug,
				"path":   apiPath(sh.Path),
				"title":  sh.Title,
				"public": sh.Access.Public,
				"url":    h.cfg.PublicOrigin + publicViewerURL(b.Slug, sh.Path),
			})
		}
		return map[string]any{"bucket": b.Slug, "shares": out}, false

	case "unshare_directory":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		removed, err := b.Store.Unshare(sh.Slug)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"unshared": true, "bucket": b.Slug, "slug": removed.Slug, "path": apiPath(removed.Path)}, false

	case "get_state", "put_state", "patch_state", "reset_state":
		var a struct {
			Slug    string          `json:"slug"`
			Value   json.RawMessage `json:"value"`
			Patch   json.RawMessage `json:"patch"`
			IfMatch *int            `json:"if_match"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		st, err := h.stateCache.Get(b.Store.StateDBPath(sh))
		if err != nil {
			return fail(err)
		}
		switch name {
		case "get_state":
			doc, err := st.Get(ctx)
			if err != nil {
				return fail(err)
			}
			return doc, false
		case "put_state":
			doc, err := st.Put(ctx, string(a.Value), actor.Email, a.IfMatch)
			if err != nil {
				return fail(err)
			}
			return doc, false
		case "patch_state":
			doc, err := st.Patch(ctx, string(a.Patch), actor.Email, a.IfMatch)
			if err != nil {
				return fail(err)
			}
			return doc, false
		default:
			doc, err := st.Reset(ctx, actor.Email)
			if err != nil {
				return fail(err)
			}
			return doc, false
		}

	case "list_comments", "add_comment", "resolve_comment":
		var a struct {
			Slug     string `json:"slug"`
			ID       string `json:"id"`
			File     string `json:"file"`
			Anchor   string `json:"anchor"`
			Body     string `json:"body"`
			Resolved bool   `json:"resolved"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		st, err := h.stateCache.Get(b.Store.StateDBPath(sh))
		if err != nil {
			return fail(err)
		}
		switch name {
		case "list_comments":
			list, err := st.ListComments(ctx)
			if err != nil {
				return fail(err)
			}
			return map[string]any{"comments": list}, false
		case "add_comment":
			c, err := st.AddComment(ctx, state.Comment{
				ID:          newID(),
				File:        strings.TrimPrefix(a.File, "/"),
				Anchor:      a.Anchor,
				Body:        a.Body,
				AuthorEmail: actor.Email,
				AuthorName:  actor.Name,
			})
			if err != nil {
				return fail(err)
			}
			return c, false
		default:
			c, err := st.SetCommentResolved(ctx, a.ID, a.Resolved, actor.Email)
			if err != nil {
				return fail(err)
			}
			return c, false
		}

	default:
		return fail(fmt.Errorf("unknown tool %q", name))
	}
}

func (h *Handler) resolveMoveCopy(actor *Actor, bucket, fromBucket, toBucket string) (*buckets.Bucket, *buckets.Bucket, error) {
	fb, tb := strings.TrimSpace(fromBucket), strings.TrimSpace(toBucket)
	if fb == "" {
		fb = strings.TrimSpace(bucket)
	}
	if tb == "" {
		tb = strings.TrimSpace(bucket)
	}
	if fb == "" || tb == "" {
		return nil, nil, errors.New("bucket (or from_bucket/to_bucket) is required")
	}
	src, err := h.requireBucket(actor, fb)
	if err != nil {
		return nil, nil, err
	}
	dst, err := h.requireBucket(actor, tb)
	if err != nil {
		return nil, nil, err
	}
	return src, dst, nil
}

func publicViewerURL(bucketSlug, rel string) string {
	out := "/s/" + url.PathEscape(bucketSlug) + "/"
	if rel != "" {
		parts := strings.Split(rel, "/")
		for i, p := range parts {
			parts[i] = url.PathEscape(p)
		}
		out += strings.Join(parts, "/") + "/"
	}
	return out
}

func (h *Handler) shareSlugFor(b *buckets.Bucket, cleanPath string) string {
	base := store.Slugify(b.Slug + "-" + cleanPath)
	if cleanPath == "" {
		base = store.Slugify(b.Slug + "-root")
	}
	if existing := b.Store.ResolveShare(base); existing != nil && existing.Path == cleanPath {
		return base
	}
	if !h.buckets.SlugInUse(base) {
		return base
	}
	for i := 0; i < 10; i++ {
		cand := base + "-" + newID()[:4]
		if !h.buckets.SlugInUse(cand) {
			return cand
		}
	}
	return base + "-" + newID()
}

func bucketMap(b *buckets.Bucket) map[string]any {
	return map[string]any{
		"slug":        b.Slug,
		"title":       b.Title,
		"description": b.Description,
		"admins":      b.Admins,
		"createdAt":   b.CreatedAt,
		"updatedAt":   b.UpdatedAt,
	}
}

func apiPath(raw string) string {
	clean := strings.Trim(strings.TrimSpace(raw), "/")
	if clean == "" {
		return "/"
	}
	return "/" + clean
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func toolDefinitions() []toolDef {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	boolT := func(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
	intT := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	paramsT := map[string]any{"type": "array", "description": "Positional SQL bind parameters (?, ?)", "items": map[string]any{}}
	bucketT := str("Bucket slug, e.g. team or mdp (see list_buckets)")
	bucketSchema := map[string]any{"type": "object", "properties": map[string]any{
		"emails": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"roles":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	}}

	return []toolDef{
		{Name: "get_guide", Description: "Read an embedded Stache agent skill/guide (default topic: \"apps\" — the zero-build single-file HTML + SQLite app guide and starter kit). Call this before building an interactive app, CRM, tracker, or dashboard in Stache.", InputSchema: objSchema(map[string]any{"topic": map[string]any{"type": "string", "enum": []string{"apps"}, "description": "Guide topic (default: apps)"}})},
		{Name: "list_buckets", Description: "List filesystem buckets you administer.", InputSchema: objSchema(map[string]any{})},
		{Name: "create_bucket", Description: "Create a new independent bucket (instance admins only).", InputSchema: objSchema(map[string]any{"slug": str("Bucket slug (lowercase)"), "title": str("Display title"), "description": str("Description"), "admins": bucketSchema}, "slug")},
		{Name: "update_bucket", Description: "Update a bucket's title, description, or admin list.", InputSchema: objSchema(map[string]any{"slug": str("Bucket slug"), "title": str("Display title"), "description": str("Description"), "admins": bucketSchema}, "slug")},
		{Name: "ls", Description: "List entries in a directory within a bucket (includes hidden .stache metadata).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path, default /")}, "bucket")},
		{Name: "stat", Description: "Inspect metadata (including sha256) for a file or directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Target path")}, "bucket", "path")},
		{Name: "mkdir", Description: "Create a directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path")}, "bucket", "path")},
		{Name: "mv", Description: "Move or rename a file/directory within a bucket (auto-creating missing destination parent directories), or between two buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket move"), "to_bucket": str("Destination bucket for cross-bucket move"), "from": str("Source path"), "to": str("Destination path")}, "from", "to")},
		{Name: "cp", Description: "Copy a file/directory within a bucket (auto-creating missing destination parent directories), or between two buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket copy"), "to_bucket": str("Destination bucket for cross-bucket copy"), "from": str("Source path"), "to": str("Destination path"), "recursive": boolT("Copy directory recursively")}, "from", "to")},
		{Name: "rm", Description: "Remove a file or directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Target path"), "recursive": boolT("Remove non-empty directory")}, "bucket", "path")},
		{Name: "read_file", Description: "Read a text file within a bucket (bucket admins can read .stache/share.json).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path"), "offset": intT("1-based start line"), "limit": intT("Max lines")}, "bucket", "path")},
		{Name: "write_file", Description: "Write a text file within a bucket with optional expected_sha256 or create_only CAS.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path"), "content": str("File content"), "expected_sha256": str("Optional expected current sha256 for CAS"), "create_only": boolT("Fail if file already exists")}, "bucket", "path", "content")},
		{Name: "edit_file", Description: "Replace exact text in a file within a bucket with optimistic concurrency.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path"), "old_text": str("Exact text to find"), "new_text": str("Replacement text"), "replace_all": boolT("Replace all occurrences"), "expected_sha256": str("Optional expected current sha256")}, "bucket", "path", "old_text", "new_text")},
		{Name: "glob_files", Description: "Find files matching a glob pattern (supports **) within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Glob pattern"), "path": str("Base directory"), "limit": intT("Max matches")}, "bucket", "pattern")},
		{Name: "grep_files", Description: "Search file contents within a bucket (uses rg if available).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Regex or literal pattern"), "path": str("Base directory"), "include": str("Filename glob filter"), "case_sensitive": boolT("Case sensitive (default true)"), "literal": boolT("Fixed string search"), "limit": intT("Max matches")}, "bucket", "pattern")},
		{Name: "run_js", Description: "Run a sandboxed JavaScript script (strict function body, synchronous host globals: fs, csv, sqlite, print, console; native JSON) scoped to one bucket with transactional filesystem and SQLite changes. Return a JSON-serializable value with `return` (for example `return rows.length;`). No Node APIs, modules, timers, or network.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "code": str("JavaScript source code (strict function body; use return ... for the result)"), "dry_run": boolT("Run without committing writes"), "timeout_ms": intT("Timeout in ms (default 5000, max 15000)")}, "bucket", "code")},
		{Name: "sqlite_query", Description: "Run a read-only SQL query against a SQLite file inside a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "sql": str("SQL query"), "params": paramsT, "max_rows": intT("Max rows (default 500)")}, "bucket", "path", "sql")},
		{Name: "sqlite_exec", Description: "Run write SQL against a SQLite file inside a bucket. All statements already run inside an automatic transaction — do not include BEGIN/COMMIT/ROLLBACK.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "sql": str("SQL statement(s) to execute (do not wrap in BEGIN/COMMIT)"), "params": paramsT, "create": boolT("Create the database file if missing"), "expected_sha256": str("Optional expected current file sha256 for CAS")}, "bucket", "path", "sql")},
		{Name: "share_directory", Description: "Share a directory as a stache inside a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path"), "slug": str("Optional URL slug"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow anonymous public reads"), "entry": str("Entry file path"), "kind": str("auto|app|markdown|static|file|collection")}, "bucket", "path")},
		{Name: "update_share", Description: "Update an existing share's metadata or access.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow public reads"), "entry": str("Entry file"), "kind": str("Kind")}, "slug")},
		{Name: "get_share", Description: "Inspect a share by slug.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "list_shares", Description: "List shares in a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT}, "bucket")},
		{Name: "unshare_directory", Description: "Remove a directory's share binding (files remain).", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "get_state", Description: "Read per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "put_state", Description: "Replace per-stache JSON state with optional if_match version.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "value": map[string]any{"description": "JSON value"}, "if_match": intT("Expected version")}, "slug", "value")},
		{Name: "patch_state", Description: "RFC 7396 merge-patch per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "patch": map[string]any{"description": "JSON merge patch"}, "if_match": intT("Expected version")}, "slug", "patch")},
		{Name: "reset_state", Description: "Reset per-stache JSON state to null.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "list_comments", Description: "List review comments on a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "add_comment", Description: "Add a review comment to a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "file": str("Relative file path"), "anchor": str("Anchor"), "body": str("Comment body")}, "slug", "body")},
		{Name: "resolve_comment", Description: "Resolve or unresolve a comment.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "id": str("Comment ID"), "resolved": boolT("Resolved state")}, "slug", "id", "resolved")},
	}
}
