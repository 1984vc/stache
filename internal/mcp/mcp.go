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
	"github.com/1984vc/1984-stache/internal/textedit"
	"github.com/1984vc/1984-stache/internal/version"
	"github.com/1984vc/1984-stache/internal/watch"
)

type Actor struct {
	Email       string
	Name        string
	Roles       []string
	Scope       string
	IsAdmin     bool // instance-level admin (bucket management)
	Via         string
	TokenBucket string
	TokenPath   string
}

type BearerAuthenticator func(r *http.Request) *Actor

type Handler struct {
	cfg        config.Config
	buckets    *buckets.Manager
	stateCache *state.StoreCache
	authFn     BearerAuthenticator
	watchHub   *watch.Hub
	onWrite    func(storeRoot, rel string)
}

func (h *Handler) SetExternalWriteHook(fn func(storeRoot, rel string)) {
	h.onWrite = fn
}

func (h *Handler) notifyExternalWrite(b *buckets.Bucket, rel string) {
	if h.onWrite != nil && b != nil && rel != "" {
		h.onWrite(b.Path, rel)
	}
}

func New(cfg config.Config, bm *buckets.Manager, stateCache *state.StoreCache, authFn BearerAuthenticator, watchHubs ...*watch.Hub) *Handler {
	h := &Handler{
		cfg:        cfg,
		buckets:    bm,
		stateCache: stateCache,
		authFn:     authFn,
	}
	if len(watchHubs) > 0 {
		h.watchHub = watchHubs[0]
	}
	return h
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
				"serverInfo":   map[string]any{"name": "stache", "title": h.cfg.InstanceName, "version": version.Version},
				"instructions": fmt.Sprintf("This Stache server is %s (%s). ", h.cfg.InstanceName, h.cfg.PublicOrigin) + "Stache is a set of independent filesystem buckets (for example team and mdp). Every filesystem, share, state, search, history, SQLite and JavaScript tool is scoped to one bucket; only mv/cp can cross buckets and only when the caller is an admin of both. Use list_buckets first, then pass bucket on each call. Inside a bucket, use ls/stat/read_file/write_file/edit_file/glob_files/grep_files, sqlite_query/sqlite_exec/sqlite_batch/sqlite_diff/sqlite_schema, run_js, get_context (loads folder AGENTS.md instructions for a path), share_directory/share_file/update_share/unshare_directory, and state/comments tools. Use GET /api/fs/watch (SSE) or the app starter kit EventSource listener for live updates. Files can also be downloaded raw over HTTP with GET or HEAD /api/fs/file?bucket=...&path=... (exact bytes, Content-Type, ETag, Range; Bearer token or viewer/session cookie; public shares on the content origin need no auth) or /s/<bucket>/<path>?raw=1; prefer raw HTTP downloads for large or binary files instead of read_file JSON. For directory sync, save GET /cli as stache.mjs and use clone/pull/push/status (GET /api/fs/tree manifest + POST /api/fs/sync atomic delta guarded by expected_revision; push fails with 409 if upstream changed so you pull/merge first). Share slugs are internal API keys; omit slug when creating shares unless the user explicitly asks for one — Stache auto-generates a unique slug with a 12-char base36 suffix. Per-stache metadata lives in the bucket's hidden .stache/share.json (readable by bucket admins); set its `file` field (or use share_file / share_directory with a file path) to share a single file only so siblings stay private. When building an interactive HTML + SQLite app, dashboard, CRM, tracker, or viewer in Stache, call get_guide (topic: \"apps\") or read MCP resource stache://guides/apps first for the zero-build single-file architecture, auth/CSRF/CAS rules, and copy-pasteable CSS+JS starter kit. If you have feedback on Stache (errors you ran into or things to improve), save it as Markdown to /feedback/YYYYDDMM-[summary-of-issue].md (create /feedback if it does not exist).",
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
	if !actorTokenBucketAllows(actor, b) {
		return false
	}
	if actor.Via == "admin-token" {
		return true
	}
	return b.IsAdmin(actor.Email, actor.Roles)
}

func (h *Handler) isInstanceAdmin(actor *Actor) bool {
	if actor == nil || actorScoped(actor) {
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

func actorScoped(actor *Actor) bool {
	return actor != nil && (strings.TrimSpace(actor.TokenBucket) != "" || strings.TrimSpace(actor.TokenPath) != "")
}

func pathPrefixAllows(prefix, rel string) bool {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return true
	}
	rel = strings.Trim(strings.TrimSpace(rel), "/")
	if rel == "" {
		return false
	}
	return rel == prefix || strings.HasPrefix(rel, prefix+"/")
}

func actorTokenBucketAllows(actor *Actor, b *buckets.Bucket) bool {
	if actor == nil || strings.TrimSpace(actor.TokenBucket) == "" {
		return true
	}
	if b == nil {
		return false
	}
	return strings.EqualFold(actor.TokenBucket, b.Slug)
}

func actorTokenPathAllows(actor *Actor, rel string) bool {
	if actor == nil || strings.TrimSpace(actor.TokenPath) == "" {
		return true
	}
	return pathPrefixAllows(actor.TokenPath, rel)
}

func (h *Handler) publishEvent(actor *Actor, bucket, rel, kind, sha string) {
	if h.watchHub == nil {
		return
	}
	email := ""
	if actor != nil {
		email = actor.Email
	}
	h.watchHub.Publish(watch.Event{
		Bucket: bucket,
		Path:   apiPath(rel),
		Kind:   kind,
		SHA256: sha,
		Actor:  email,
	})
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
	"sqlite_batch":      true,
	"share_directory":   true,
	"share_file":        true,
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

func (h *Handler) resolveBucketSlug(actor *Actor, slug string) (string, error) {
	slug = strings.TrimSpace(slug)
	if slug != "" {
		return slug, nil
	}
	if actor != nil && strings.TrimSpace(actor.TokenBucket) != "" {
		return strings.TrimSpace(actor.TokenBucket), nil
	}
	if h.buckets != nil {
		var owned []string
		for _, b := range h.buckets.List() {
			if h.isBucketAdmin(actor, b) {
				owned = append(owned, b.Slug)
			}
		}
		if len(owned) == 1 {
			return owned[0], nil
		}
		if len(owned) > 1 {
			return "", fmt.Errorf("bucket is required (available: %s)", strings.Join(owned, ", "))
		}
	}
	return "", errors.New("bucket is required")
}

func (h *Handler) requirePathAccess(actor *Actor, slug, rawPath string, allowRoot, write bool) (*buckets.Bucket, string, bool, error) {
	resolved, err := h.resolveBucketSlug(actor, slug)
	if err != nil {
		return nil, "", false, err
	}
	slug = resolved
	b := h.buckets.Get(strings.ToLower(slug))
	if b == nil {
		return nil, "", false, fmt.Errorf("bucket %q not found", slug)
	}
	if !actorTokenBucketAllows(actor, b) {
		return nil, "", false, fmt.Errorf("forbidden: token is scoped to another bucket")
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
		if !actorTokenPathAllows(actor, rel) {
			return nil, "", false, fmt.Errorf("forbidden: path is outside the token's path scope")
		}
		return b, rel, true, nil
	}
	rel, err := store.CleanPath(rawPath, allowRoot)
	if err != nil {
		return nil, "", false, err
	}
	if !actorTokenPathAllows(actor, rel) {
		return nil, "", false, fmt.Errorf("forbidden: path is outside the token's path scope")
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
	resolved, err := h.resolveBucketSlug(actor, slug)
	if err != nil {
		return nil, err
	}
	slug = resolved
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
	if actorScoped(actor) {
		return nil, errors.New("forbidden: scoped tokens cannot manage bucket-level settings")
	}
	return h.requireBucket(actor, slug)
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
	if actorScoped(actor) {
		return nil, nil, errors.New("forbidden: scoped tokens cannot manage shares or state")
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
	ctx = sqlitefs.WithActor(ctx, sqlitefs.Actor{Email: actor.Email, Name: actor.Name, Via: actor.Via})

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
			if !actorTokenBucketAllows(actor, b) {
				continue
			}
			out = append(out, bucketMap(b))
		}
		return map[string]any{
			"server":    h.cfg.InstanceName,
			"origin":    h.cfg.PublicOrigin,
			"buckets":   out,
			"canCreate": h.isInstanceAdmin(actor),
		}, false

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
		hint := []string{}
		for _, f := range h.agentsHint(actor, b, rel) {
			hint = append(hint, f)
		}
		return map[string]any{"bucket": b.Slug, "path": apiPath(rel), "entries": entries, "contextFiles": hint}, false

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
		h.publishEvent(actor, b.Slug, rel, "mkdir", "")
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
		h.publishEvent(actor, src.Slug, from, "delete", "")
		h.publishEvent(actor, dst.Slug, to, "move", "")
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
		h.publishEvent(actor, dst.Slug, to, "copy", "")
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
		h.publishEvent(actor, b.Slug, rel, "delete", "")
		return map[string]any{"bucket": b.Slug, "deleted": true, "path": apiPath(rel)}, false

	case "read_file":
		var a struct {
			Bucket      string `json:"bucket"`
			Path        string `json:"path"`
			Offset      int    `json:"offset"`
			Limit       int    `json:"limit"`
			EndLine     int    `json:"end_line"`
			MaxBytes    int    `json:"max_bytes"`
			LineNumbers *bool  `json:"line_numbers"`
			Outline     bool   `json:"outline"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, false)
		if err != nil {
			return fail(err)
		}
		var data []byte
		if isAdmin {
			data, err = b.Store.ReadFileAdmin(rel)
		} else {
			data, err = b.Store.ReadFile(rel)
		}
		if err != nil {
			return fail(err)
		}
		lineNumbers := true
		if a.LineNumbers != nil {
			lineNumbers = *a.LineNumbers
		}
		res := textedit.ReadWindow(data, textedit.ReadOptions{
			Offset:      a.Offset,
			Limit:       a.Limit,
			EndLine:     a.EndLine,
			MaxBytes:    a.MaxBytes,
			LineNumbers: lineNumbers,
			Outline:     a.Outline,
		})
		out := map[string]any{
			"bucket":      b.Slug,
			"path":        "/" + rel,
			"sha256":      res.SHA256,
			"size":        res.Size,
			"contentType": store.ContentTypeFor(rel),
		}
		if res.Binary {
			out["binary"] = true
			out["message"] = fmt.Sprintf("Binary file (%d bytes); use GET /api/fs/file?bucket=%s&path=/%s to download raw bytes.", res.Size, b.Slug, rel)
			return out, false
		}
		out["totalLines"] = res.TotalLines
		out["offset"] = res.Offset
		out["endLine"] = res.EndLine
		out["truncated"] = res.Truncated
		if res.NextOffset > 0 {
			out["nextOffset"] = res.NextOffset
		}
		out["content"] = res.Content
		if len(res.Headings) > 0 {
			out["headings"] = res.Headings
		}
		return out, false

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
		h.publishEvent(actor, b.Slug, rel, "write", st.SHA256)
		h.notifyExternalWrite(b, rel)
		return map[string]any{"bucket": b.Slug, "file": st}, false

	case "edit_file":
		var a struct {
			Bucket         string          `json:"bucket"`
			Path           string          `json:"path"`
			OldText        string          `json:"old_text"`
			NewText        string          `json:"new_text"`
			ReplaceAll     bool            `json:"replace_all"`
			StartLine      int             `json:"start_line"`
			EndLine        int             `json:"end_line"`
			Insert         string          `json:"insert"`
			Heading        string          `json:"heading"`
			Edits          []textedit.Edit `json:"edits"`
			ExpectedSHA256 *string         `json:"expected_sha256"`
			DryRun         bool            `json:"dry_run"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		edits := a.Edits
		if len(edits) == 0 && (a.OldText != "" || a.StartLine != 0 || a.EndLine != 0 || strings.TrimSpace(a.Insert) != "") {
			edits = []textedit.Edit{{
				OldText:    a.OldText,
				NewText:    a.NewText,
				ReplaceAll: a.ReplaceAll,
				StartLine:  a.StartLine,
				EndLine:    a.EndLine,
				Insert:     a.Insert,
				Heading:    a.Heading,
			}}
		}
		if len(edits) == 0 {
			return fail(errors.New("provide old_text/new_text, start_line/end_line, insert, or edits[]"))
		}
		tx := b.Store.BeginTx()
		if a.ExpectedSHA256 != nil {
			if err := tx.ExpectSHA256(rel, *a.ExpectedSHA256); err != nil {
				return fail(err)
			}
		}
		raw, err := tx.ReadFile(rel)
		if err != nil {
			return fail(err)
		}
		if len(raw) > textedit.MaxTextEditBytes {
			return fail(fmt.Errorf("file exceeds text edit limit (%d bytes); use write_file or PUT /api/fs/file", textedit.MaxTextEditBytes))
		}
		if textedit.IsBinary(raw) {
			return fail(errors.New("cannot run text edits on a binary file"))
		}
		if a.ExpectedSHA256 != nil {
			if st, err := b.Store.Stat(rel); err == nil && st.SHA256 != *a.ExpectedSHA256 {
				return fail(&store.ConflictError{Path: rel, Expected: *a.ExpectedSHA256, Actual: st.SHA256})
			}
		}
		before := string(raw)
		applied, err := textedit.ApplyEdits(before, edits, a.ExpectedSHA256 != nil)
		if err != nil {
			if ee, ok := textedit.IsEditError(err); ok {
				res := map[string]any{"error": ee.Code, "message": ee.Message}
				if ee.Hint != "" {
					res["hint"] = ee.Hint
				}
				if len(ee.Lines) > 0 {
					res["lines"] = ee.Lines
				}
				return res, true
			}
			return fail(err)
		}
		diff := textedit.UnifiedDiff("/"+rel, before, applied.Content, 3)
		if a.DryRun {
			st, err := b.Store.Stat(rel)
			if err != nil {
				return fail(err)
			}
			return map[string]any{
				"bucket":       b.Slug,
				"path":         "/" + rel,
				"sha256":       st.SHA256,
				"size":         len(applied.Content),
				"totalLines":   applied.TotalLines,
				"applied":      applied.Applied,
				"replacements": applied.Replacements,
				"matchMode":    applied.MatchMode,
				"diff":         diff,
				"dryRun":       true,
			}, false
		}
		if err := tx.WriteFile(rel, []byte(applied.Content)); err != nil {
			return fail(err)
		}
		stats, err := tx.Commit()
		if err != nil {
			return fail(err)
		}
		st := stats[0]
		h.publishEvent(actor, b.Slug, rel, "edit", st.SHA256)
		h.notifyExternalWrite(b, rel)
		return map[string]any{
			"bucket":       b.Slug,
			"path":         "/" + rel,
			"sha256":       st.SHA256,
			"size":         st.Size,
			"totalLines":   applied.TotalLines,
			"applied":      applied.Applied,
			"replacements": applied.Replacements,
			"matchMode":    applied.MatchMode,
			"diff":         diff,
			"file":         st,
		}, false

	case "glob_files":
		var a struct {
			Bucket  string `json:"bucket"`
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Limit   int    `json:"limit"`
			Sort    string `json:"sort"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if err := h.checkScopedBasePath(actor, a.Path); err != nil {
			return fail(err)
		}
		matches, truncated, err := search.GlobWithOptions(b.Store, search.GlobOptions{
			BasePath:    a.Path,
			Pattern:     a.Pattern,
			Limit:       a.Limit,
			SortByMtime: strings.EqualFold(a.Sort, "mtime"),
		})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"bucket": b.Slug, "matches": matches, "truncated": truncated}, false

	case "grep_files":
		var a struct {
			Bucket        string `json:"bucket"`
			Pattern       string `json:"pattern"`
			Path          string `json:"path"`
			Include       string `json:"include"`
			CaseSensitive *bool  `json:"case_sensitive"`
			Literal       bool   `json:"literal"`
			Limit         int    `json:"limit"`
			Context       int    `json:"context"`
			FilesOnly     bool   `json:"files_only"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if err := h.checkScopedBasePath(actor, a.Path); err != nil {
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
			Context:       a.Context,
			FilesOnly:     a.FilesOnly,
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
		if actor != nil && strings.TrimSpace(actor.TokenPath) != "" {
			return fail(errors.New("forbidden: path-scoped tokens cannot run scripts"))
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
		if !a.DryRun {
			for _, st := range res.Written {
				rel := strings.TrimPrefix(st.Path, "/")
				h.publishEvent(actor, b.Slug, rel, "js", st.SHA256)
				h.notifyExternalWrite(b, rel)
			}
		}
		return res, false

	case "sqlite_query":
		var a struct {
			Bucket  string `json:"bucket"`
			Path    string `json:"path"`
			SQL     string `json:"sql"`
			Params  []any  `json:"params"`
			MaxRows int    `json:"max_rows"`
			SHA     string `json:"sha"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if strings.TrimSpace(a.SHA) != "" {
			b, err := h.requireBucketManager(actor, a.Bucket)
			if err != nil {
				return fail(err)
			}
			if b.History == nil || !b.History.Enabled() {
				return fail(errors.New("git history is disabled"))
			}
			rel, err := store.CleanPath(a.Path, false)
			if err != nil {
				return fail(err)
			}
			data, found, err := b.History.ShowOptional(ctx, a.SHA, rel)
			if err != nil {
				return fail(err)
			}
			if !found {
				return fail(store.ErrNotFound)
			}
			res, err := sqlitefs.QueryBytes(ctx, data, a.SQL, a.Params, a.MaxRows)
			if err != nil {
				return fail(err)
			}
			res.Path = apiPath(rel)
			return res, false
		}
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
			ForeignKeys    *bool   `json:"foreign_keys"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.ExecWithOptions(ctx, b.Store, rel, a.SQL, a.Params, a.Create, a.ExpectedSHA256, sqlitefs.ExecOptions{ForeignKeys: a.ForeignKeys})
		if err != nil {
			return fail(err)
		}
		h.publishEvent(actor, b.Slug, rel, "sqlite_exec", res.SHA256)
		return res, false

	case "sqlite_batch":
		var a struct {
			Bucket         string               `json:"bucket"`
			Path           string               `json:"path"`
			Statements     []sqlitefs.Statement `json:"statements"`
			Create         bool                 `json:"create"`
			ExpectedSHA256 *string              `json:"expected_sha256"`
			ForeignKeys    *bool                `json:"foreign_keys"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.Batch(ctx, b.Store, rel, a.Statements, a.Create, a.ExpectedSHA256, sqlitefs.ExecOptions{ForeignKeys: a.ForeignKeys})
		if err != nil {
			return fail(err)
		}
		h.publishEvent(actor, b.Slug, rel, "sqlite_batch", res.SHA256)
		return res, false

	case "sqlite_diff":
		var a struct {
			Bucket        string   `json:"bucket"`
			Path          string   `json:"path"`
			FromSHA       string   `json:"from_sha"`
			ToSHA         string   `json:"to_sha"`
			Tables        []string `json:"tables"`
			MaxChanges    int      `json:"max_changes"`
			IncludeSchema *bool    `json:"include_schema"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, err := h.requireBucketManager(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if b.History == nil || !b.History.Enabled() {
			return fail(errors.New("git history is disabled"))
		}
		rel, err := store.CleanPath(a.Path, false)
		if err != nil {
			return fail(err)
		}
		before, after, fromLabel, toLabel, err := resolveSQLiteDiff(ctx, b, rel, a.FromSHA, a.ToSHA)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.DiffBytes(ctx, before, after, sqlitefs.DiffOptions{
			Tables:        a.Tables,
			MaxChanges:    a.MaxChanges,
			IncludeSchema: a.IncludeSchema,
		})
		if err != nil {
			return fail(err)
		}
		res.Path = apiPath(rel)
		res.FromSHA = fromLabel
		res.ToSHA = toLabel
		return res, false

	case "sqlite_schema":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
			SHA    string `json:"sha"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if strings.TrimSpace(a.SHA) != "" {
			b, err := h.requireBucketManager(actor, a.Bucket)
			if err != nil {
				return fail(err)
			}
			if b.History == nil || !b.History.Enabled() {
				return fail(errors.New("git history is disabled"))
			}
			rel, err := store.CleanPath(a.Path, false)
			if err != nil {
				return fail(err)
			}
			data, found, err := b.History.ShowOptional(ctx, a.SHA, rel)
			if err != nil {
				return fail(err)
			}
			if !found {
				return fail(store.ErrNotFound)
			}
			res, err := sqlitefs.SchemaBytes(ctx, data)
			if err != nil {
				return fail(err)
			}
			res.Path = apiPath(rel)
			return res, false
		}
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, false)
		if err != nil {
			return fail(err)
		}
		res, err := sqlitefs.Schema(ctx, b.Store, rel)
		if err != nil {
			return fail(err)
		}
		return res, false

	case "get_context":
		var a struct {
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, isAdmin, err := h.requirePathAccess(actor, a.Bucket, a.Path, true, false)
		if err != nil {
			return fail(err)
		}
		dir := rel
		var st store.Stat
		if isAdmin {
			st, err = b.Store.StatAdmin(rel)
		} else {
			st, err = b.Store.Stat(rel)
		}
		if err == nil && st.Type == "file" {
			if i := strings.LastIndex(dir, "/"); i >= 0 {
				dir = dir[:i]
			} else {
				dir = ""
			}
		}
		files, err := h.collectAgentsFiles(actor, b, dir)
		if err != nil {
			return fail(err)
		}
		var combined strings.Builder
		for i, f := range files {
			if i > 0 {
				combined.WriteString("\n\n---\n\n")
			}
			fmt.Fprintf(&combined, "# %s\n\n%s", f["path"], f["content"])
		}
		return map[string]any{
			"bucket":       b.Slug,
			"path":         apiPath(rel),
			"contextFiles": files,
			"combined":     combined.String(),
		}, false

	case "share_directory", "share_file":
		var a struct {
			Bucket string  `json:"bucket"`
			Path   *string `json:"path"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		if actorScoped(actor) {
			return fail(errors.New("forbidden: scoped tokens cannot manage shares or state"))
		}
		b, err := h.requireBucket(actor, a.Bucket)
		if err != nil {
			return fail(err)
		}
		if a.Path == nil {
			return fail(errors.New("path is required"))
		}
		if a.Slug == nil || strings.TrimSpace(*a.Slug) == "" {
			target, err := store.ResolveShareTarget(*a.Path, a.File)
			if err != nil {
				return fail(err)
			}
			slug := h.shareSlugFor(b, target)
			a.Slug = &slug
		} else if other, existing := h.buckets.FindShare(strings.TrimSpace(*a.Slug)); existing != nil && other != nil && other.Slug != b.Slug {
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", *a.Slug, other.Slug))
		}
		sh, created, err := b.Store.SharePath(*a.Path, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		if other, existing := h.buckets.FindShare(sh.Slug); existing != nil && other != nil && other.Slug != b.Slug {
			_, _ = b.Store.Unshare(sh.Slug)
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", sh.Slug, other.Slug))
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + publicShareViewerURL(b.Slug, &sh), "created": created}, false

	case "update_share":
		var a struct {
			Slug    string `json:"slug"`
			NewSlug string `json:"new_slug"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		if strings.TrimSpace(a.NewSlug) != "" {
			a.ShareInput.Slug = &a.NewSlug
		}
		if a.ShareInput.Slug != nil && strings.TrimSpace(*a.ShareInput.Slug) != "" && strings.TrimSpace(*a.ShareInput.Slug) != sh.Slug {
			newSlug := strings.TrimSpace(*a.ShareInput.Slug)
			if other, existing := h.buckets.FindShare(newSlug); existing != nil && other != nil {
				return fail(fmt.Errorf("share slug %q already exists in bucket %q", newSlug, other.Slug))
			}
		}
		updated, err := b.Store.UpdateShare(sh.Slug, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": updated, "bucket": b.Slug, "path": apiPath(updated.Path), "url": h.cfg.PublicOrigin + publicShareViewerURL(b.Slug, &updated)}, false

	case "get_share":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + publicShareViewerURL(b.Slug, sh)}, false

	case "list_shares":
		var a struct {
			Bucket string `json:"bucket"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if actorScoped(actor) {
			return fail(errors.New("forbidden: scoped tokens cannot manage shares or state"))
		}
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
				"file":   sh.File,
				"title":  sh.Title,
				"public": sh.Access.Public,
				"url":    h.cfg.PublicOrigin + publicShareViewerURL(b.Slug, sh),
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

func (h *Handler) checkScopedBasePath(actor *Actor, rawPath string) error {
	if actor == nil || strings.TrimSpace(actor.TokenPath) == "" {
		return nil
	}
	rel, err := store.CleanPath(rawPath, true)
	if err != nil {
		return err
	}
	if !actorTokenPathAllows(actor, rel) {
		return errors.New("forbidden: path is outside the token's path scope")
	}
	return nil
}

func ancestorDirs(dir string) []string {
	dir = strings.Trim(dir, "/")
	if dir == "" {
		return []string{""}
	}
	parts := strings.Split(dir, "/")
	out := []string{""}
	acc := ""
	for _, p := range parts {
		if acc == "" {
			acc = p
		} else {
			acc += "/" + p
		}
		out = append(out, acc)
	}
	return out
}

func (h *Handler) agentsHint(actor *Actor, b *buckets.Bucket, dir string) []string {
	out := []string{}
	for _, d := range ancestorDirs(dir) {
		cand := "AGENTS.md"
		if d != "" {
			cand = d + "/AGENTS.md"
		}
		_, rel, isAdmin, err := h.requirePathAccess(actor, b.Slug, cand, false, false)
		if err != nil {
			continue
		}
		var st store.Stat
		if isAdmin {
			st, err = b.Store.StatAdmin(rel)
		} else {
			st, err = b.Store.Stat(rel)
		}
		if err == nil && st.Type == "file" {
			out = append(out, apiPath(rel))
		}
	}
	return out
}

func (h *Handler) collectAgentsFiles(actor *Actor, b *buckets.Bucket, dir string) ([]map[string]any, error) {
	out := []map[string]any{}
	for _, d := range ancestorDirs(dir) {
		cand := "AGENTS.md"
		if d != "" {
			cand = d + "/AGENTS.md"
		}
		_, rel, isAdmin, err := h.requirePathAccess(actor, b.Slug, cand, false, false)
		if err != nil {
			// Ancestors outside a share/token scope are simply skipped; the
			// base path itself was already authorized by the caller.
			continue
		}
		var data []byte
		if isAdmin {
			data, err = b.Store.ReadFileAdmin(rel)
		} else {
			data, err = b.Store.ReadFile(rel)
		}
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"path":    apiPath(rel),
			"content": string(data),
		})
	}
	return out, nil
}

func resolveSQLiteDiff(ctx context.Context, b *buckets.Bucket, rel, fromSHA, toSHA string) (before, after []byte, fromLabel, toLabel string, err error) {
	if strings.TrimSpace(toSHA) == "" {
		data, rerr := b.Store.ReadFileAdmin(rel)
		if rerr != nil {
			return nil, nil, "", "", rerr
		}
		after = data
		if strings.TrimSpace(fromSHA) != "" {
			sha, rerr := b.History.ResolveCommit(ctx, fromSHA)
			if rerr != nil {
				return nil, nil, "", "", rerr
			}
			fromLabel = sha
			old, found, rerr := b.History.ShowOptional(ctx, sha, rel)
			if rerr != nil {
				return nil, nil, "", "", rerr
			}
			if found {
				before = old
			}
			return before, after, fromLabel, toLabel, nil
		}
		sha, rerr := b.History.LatestCommitForPath(ctx, rel)
		if rerr != nil {
			return nil, nil, "", "", rerr
		}
		if sha != "" {
			fromLabel = sha
			old, found, rerr := b.History.ShowOptional(ctx, sha, rel)
			if rerr != nil {
				return nil, nil, "", "", rerr
			}
			if found {
				before = old
			}
		}
		return before, after, fromLabel, toLabel, nil
	}
	toCommit, rerr := b.History.ResolveCommit(ctx, toSHA)
	if rerr != nil {
		return nil, nil, "", "", rerr
	}
	toLabel = toCommit
	data, found, rerr := b.History.ShowOptional(ctx, toCommit, rel)
	if rerr != nil {
		return nil, nil, "", "", rerr
	}
	if !found {
		return nil, nil, "", "", store.ErrNotFound
	}
	after = data
	if strings.TrimSpace(fromSHA) != "" {
		fromCommit, rerr := b.History.ResolveCommit(ctx, fromSHA)
		if rerr != nil {
			return nil, nil, "", "", rerr
		}
		fromLabel = fromCommit
		old, found, rerr := b.History.ShowOptional(ctx, fromCommit, rel)
		if rerr != nil {
			return nil, nil, "", "", rerr
		}
		if found {
			before = old
		}
		return before, after, fromLabel, toLabel, nil
	}
	parent, has, rerr := b.History.ParentCommit(ctx, toCommit)
	if rerr != nil {
		return nil, nil, "", "", rerr
	}
	if has {
		fromLabel = parent
		old, found, rerr := b.History.ShowOptional(ctx, parent, rel)
		if rerr != nil {
			return nil, nil, "", "", rerr
		}
		if found {
			before = old
		}
	}
	return before, after, fromLabel, toLabel, nil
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

func publicShareViewerURL(bucketSlug string, sh *store.Share) string {
	if sh != nil && sh.IsFile() {
		out := "/s/" + url.PathEscape(bucketSlug) + "/"
		parts := strings.Split(sh.Path, "/")
		for i, p := range parts {
			parts[i] = url.PathEscape(p)
		}
		return out + strings.Join(parts, "/")
	}
	rel := ""
	if sh != nil {
		rel = sh.Path
	}
	return publicViewerURL(bucketSlug, rel)
}

func (h *Handler) shareSlugFor(b *buckets.Bucket, cleanPath string) string {
	if existing := b.Store.ShareAtPath(cleanPath); existing != nil {
		return existing.Slug
	}
	for i := 0; i < 10; i++ {
		candidate := store.AutoShareSlug(b.Slug, cleanPath)
		if !h.buckets.SlugInUse(candidate) {
			return candidate
		}
	}
	return store.AutoShareSlug(b.Slug, cleanPath)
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
		{Name: "ls", Description: "List entries in a directory within a bucket (includes hidden .stache metadata and a contextFiles hint listing readable ancestor AGENTS.md files).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path, default /")}, "bucket")},
		{Name: "get_context", Description: "Load folder-level AGENTS.md instructions for a bucket path. Walks ancestors from / down to the path and returns every readable AGENTS.md (respecting token and share boundaries), plus a combined markdown string.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory or file path")}, "bucket", "path")},
		{Name: "stat", Description: "Inspect metadata (including sha256) for a file or directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Target path")}, "bucket", "path")},
		{Name: "mkdir", Description: "Create a directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path")}, "bucket", "path")},
		{Name: "mv", Description: "Move or rename a file/directory within a bucket (auto-creating missing destination parent directories), or between two buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket move"), "to_bucket": str("Destination bucket for cross-bucket move"), "from": str("Source path"), "to": str("Destination path")}, "from", "to")},
		{Name: "cp", Description: "Copy a file/directory within a bucket (auto-creating missing destination parent directories), or between two buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket copy"), "to_bucket": str("Destination bucket for cross-bucket copy"), "from": str("Source path"), "to": str("Destination path"), "recursive": boolT("Copy directory recursively")}, "from", "to")},
		{Name: "rm", Description: "Remove a file or directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Target path"), "recursive": boolT("Remove non-empty directory")}, "bucket", "path")},
		{Name: "read_file", Description: "Read a text file within a bucket (bucket admins can read .stache/share.json). Lines are prefixed with '<line>: ' by default (omit those prefixes in edit_file; pass line_numbers=false for raw text). Caps at 2000 lines / 128 KiB by default and guards against binary files (for binary or large downloads prefer GET /api/fs/file?bucket=...&path=...). Pass outline=true for a Markdown heading table with line numbers.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path"), "offset": intT("1-based start line"), "limit": intT("Max lines (default 2000, max 10000)"), "end_line": intT("Optional 1-based inclusive end line"), "max_bytes": intT("Max response bytes (default 131072, max 524288)"), "line_numbers": boolT("Prefix each line with '<line>: ' (default true)"), "outline": boolT("Include Markdown heading outline with line numbers")}, "path")},
		{Name: "write_file", Description: "Write a text file within a bucket with optional expected_sha256 or create_only CAS.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path"), "content": str("File content"), "expected_sha256": str("Optional expected current sha256 for CAS"), "create_only": boolT("Fail if file already exists")}, "path", "content")},
		{Name: "edit_file", Description: "Apply one or more atomic surgical edits to a text file and return a unified diff + new sha256. Supports single old_text/new_text, multi-hunk edits[], 1-based start_line/end_line ranges (requires expected_sha256), and Markdown inserts (top, bottom, after_heading). Automatically retries CRLF, typographic quote/dash, and trailing-whitespace mismatches when unique.", InputSchema: objSchema(map[string]any{
			"bucket":          bucketT,
			"path":            str("File path"),
			"old_text":        str("Exact text to find (single-edit shorthand; omit '<line>: ' prefixes from read_file)"),
			"new_text":        str("Replacement or inserted text"),
			"replace_all":     boolT("Replace all occurrences of old_text"),
			"start_line":      intT("1-based start line to replace (requires expected_sha256)"),
			"end_line":        intT("1-based inclusive end line to replace (defaults to start_line)"),
			"insert":          map[string]any{"type": "string", "enum": []string{"top", "bottom", "after_heading"}, "description": "Insert new_text without reading/matching old_text"},
			"heading":         str("Target Markdown heading when insert=after_heading"),
			"edits":           map[string]any{"type": "array", "description": "Atomic list of edits applied together (each with old_text/new_text, start_line/end_line/new_text, or insert/new_text)", "items": map[string]any{"type": "object", "properties": map[string]any{"old_text": str("Exact text to find"), "new_text": str("Replacement or inserted text"), "replace_all": boolT("Replace all occurrences"), "start_line": intT("1-based start line"), "end_line": intT("1-based inclusive end line"), "insert": str("top|bottom|after_heading"), "heading": str("Markdown heading for after_heading")}}},
			"expected_sha256": str("Expected current file sha256 for CAS (required for start_line/end_line)"),
			"dry_run":         boolT("Preview unified diff without writing"),
		}, "path")},
		{Name: "glob_files", Description: "Find files matching a glob pattern (supports **) within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Glob pattern"), "path": str("Base directory"), "limit": intT("Max matches"), "sort": map[string]any{"type": "string", "enum": []string{"name", "mtime"}, "description": "Sort order (name or mtime descending)"}}, "pattern")},
		{Name: "grep_files", Description: "Search file contents within a bucket (uses rg if available).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Regex or literal pattern"), "path": str("Base directory"), "include": str("Filename glob filter"), "case_sensitive": boolT("Case sensitive (default true)"), "literal": boolT("Fixed string search"), "limit": intT("Max matches"), "context": intT("Lines of surrounding context (0-5)"), "files_only": boolT("Return matching file paths only")}, "pattern")},
		{Name: "run_js", Description: "Run a sandboxed JavaScript script (strict function body, synchronous host globals: fs, csv, sqlite, print, console; native JSON) scoped to one bucket with transactional filesystem and SQLite changes. Return a JSON-serializable value with `return` (for example `return rows.length;`). No Node APIs, modules, timers, or network.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "code": str("JavaScript source code (strict function body; use return ... for the result)"), "dry_run": boolT("Run without committing writes"), "timeout_ms": intT("Timeout in ms (default 5000, max 15000)")}, "bucket", "code")},
		{Name: "sqlite_query", Description: "Run a read-only SQL query against a SQLite file inside a bucket. Pass sha to query a historical commit (bucket admins only).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "sql": str("SQL query"), "params": paramsT, "max_rows": intT("Max rows (default 500)"), "sha": str("Optional git commit SHA to query a historical snapshot (bucket admin)")}, "bucket", "path", "sql")},
		{Name: "sqlite_exec", Description: "Run write SQL against a SQLite file inside a bucket. All statements already run inside an automatic transaction — do not include BEGIN/COMMIT/ROLLBACK. Foreign keys are enforced by default; set foreign_keys=false for table-rebuild migrations. Supports RETURNING/clauses that return rows.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "sql": str("SQL statement(s) to execute (do not wrap in BEGIN/COMMIT)"), "params": paramsT, "create": boolT("Create the database file if missing"), "expected_sha256": str("Optional expected current file sha256 for CAS"), "foreign_keys": boolT("Enforce foreign keys (default true)")}, "bucket", "path", "sql")},
		{Name: "sqlite_batch", Description: "Execute parameterized SQL statements atomically in one transaction. Each statement supports RETURNING rows. Use for multi-row CRM updates with row-level optimistic locking instead of whole-file CAS conflicts.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "statements": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"sql": str("SQL statement"), "params": paramsT}, "required": []string{"sql"}}}, "create": boolT("Create the database file if missing"), "expected_sha256": str("Optional expected current file sha256 for CAS"), "foreign_keys": boolT("Enforce foreign keys (default true)")}, "bucket", "path", "statements")},
		{Name: "sqlite_diff", Description: "Compute a semantic SQLite schema and row diff between two git commits, or between a commit and the current working file. Returns schema changes, per-table inserted/updated/deleted rows with exact column changes, and full counts even when truncated. Bucket admins only.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "from_sha": str("Older commit SHA (default: latest commit touching path / parent of to_sha)"), "to_sha": str("Newer commit SHA (omit to compare against the working file)"), "tables": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "max_changes": intT("Max stored row changes (default 200, max 2000)"), "include_schema": boolT("Include schema DDL changes (default true)")}, "bucket", "path")},
		{Name: "sqlite_schema", Description: "Inspect SQLite schema metadata in one call: PRAGMA user_version, tables (columns, PK, foreign keys, indexes, row counts), views, and triggers. Pass sha to inspect a historical commit (bucket admins only).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Path to the SQLite file"), "sha": str("Optional git commit SHA for a historical snapshot (bucket admin)")}, "bucket", "path")},
		{Name: "share_directory", Description: "Share a directory as a stache inside a bucket, or pass a file path (or file field) to share a single file only.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory or file path"), "file": str("Optional file path relative to directory path; restricts the share to that file"), "slug": str("Optional admin override for the internal API slug; omit to auto-generate (recommended — do not set unless the user explicitly asks)"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow anonymous public reads"), "entry": str("Entry file path"), "kind": str("auto|app|markdown|static|file|collection")}, "bucket", "path")},
		{Name: "share_file", Description: "Share a single file (only that file is readable; siblings stay private).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("File path, or directory path with file"), "file": str("Optional file path relative to path"), "slug": str("Optional admin override for the internal API slug; omit to auto-generate (recommended — do not set unless the user explicitly asks)"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow anonymous public reads"), "kind": str("auto|app|markdown|static|file|collection")}, "bucket", "path")},
		{Name: "update_share", Description: "Update an existing share's metadata or access. Pass new_slug only when an admin explicitly wants to rename the internal API slug.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "new_slug": str("Optional admin override to rename the internal API slug; omit unless explicitly asked"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow public reads"), "entry": str("Entry file"), "kind": str("Kind")}, "slug")},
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
