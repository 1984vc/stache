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
	// /mcp is Bearer-only, so permissive CORS is safe and lets browser-based
	// MCP clients (e.g. Inspectors) connect cross-origin.
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Mcp-Session-Id, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST, OPTIONS")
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
		instructions := fmt.Sprintf("This Stache server is %s (%s).\n", h.cfg.InstanceName, h.cfg.PublicOrigin) +
			"- Buckets are independent git-backed filesystems. Call list_buckets first, or pass a full Stache URL or bucket:/path directly in path.\n" +
			"- Files: read_file (line-numbered, auto-outlines long Markdown, supports git sha), edit_file (atomic single or multi-hunk search-and-replace with unified diff), write_file (CAS), glob_files (newest first with metadata), grep_files, file_history (log + diff).\n" +
			"- Apps & data: SQLite files live alongside HTML apps; call get_guide (topic: \"apps\") or read stache://guides/apps before building an interactive app, dashboard, or CRM.\n" +
			"- Raw downloads & directory sync: GET /api/fs/file streams raw bytes; GET /cli provides clone/pull/push/status.\n" +
			"- Feedback: if you hit Stache errors or friction, save Markdown to /AgentFeedback/YYYY-MM-DD-[summary].md (follow bucket AGENTS.md if present)."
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
				"instructions": instructions,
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
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": h.toolDefinitionsFor(actor)}})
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
	"expand_share":      true,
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

func parsePathInput(cfg config.Config, bucketArg, pathArg string) (string, string, error) {
	bucketArg = strings.TrimSpace(bucketArg)
	pathArg = strings.TrimSpace(pathArg)
	if strings.HasPrefix(pathArg, "http://") || strings.HasPrefix(pathArg, "https://") {
		u, err := url.Parse(pathArg)
		if err != nil || u.Host == "" {
			return "", "", fmt.Errorf("invalid URL in path: %q", pathArg)
		}
		matchesPublic := cfg.PublicHost() != "" && config.MatchHost(u.Host, cfg.PublicHost(), cfg.PublicScheme())
		matchesContent := cfg.ContentHost() != "" && config.MatchHost(u.Host, cfg.ContentHost(), cfg.ContentScheme())
		if !matchesPublic && !matchesContent {
			return "", "", fmt.Errorf("url host %q does not match this server (%q / %q); route this call to the matching Stache MCP server", u.Host, cfg.PublicHost(), cfg.InstanceName)
		}
		p := strings.TrimPrefix(u.Path, "/")
		if p == "s" || strings.HasPrefix(p, "s/") {
			p = strings.TrimPrefix(p, "s")
			p = strings.TrimPrefix(p, "/")
		}
		if p == "" {
			return "", "", fmt.Errorf("url %q does not include a bucket path", pathArg)
		}
		var urlBucket, urlRel string
		if idx := strings.Index(p, "/"); idx >= 0 {
			urlBucket = p[:idx]
			urlRel = "/" + strings.TrimLeft(p[idx+1:], "/")
		} else {
			urlBucket = p
			urlRel = "/"
		}
		if bucketArg != "" && !strings.EqualFold(bucketArg, urlBucket) {
			return "", "", fmt.Errorf("bucket %q does not match URL bucket %q", bucketArg, urlBucket)
		}
		return urlBucket, urlRel, nil
	}
	if bucketArg == "" {
		if idx := strings.Index(pathArg, ":/"); idx > 0 && !strings.Contains(pathArg[:idx], "/") {
			return strings.TrimSpace(pathArg[:idx]), pathArg[idx+1:], nil
		}
	}
	return bucketArg, pathArg, nil
}

func (h *Handler) requirePathAccess(actor *Actor, slug, rawPath string, allowRoot, write bool) (*buckets.Bucket, string, bool, error) {
	parsedBucket, parsedPath, err := parsePathInput(h.cfg, slug, rawPath)
	if err != nil {
		return nil, "", false, err
	}
	resolved, err := h.resolveBucketSlug(actor, parsedBucket)
	if err != nil {
		return nil, "", false, err
	}
	slug = resolved
	rawPath = parsedPath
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
	shares := b.Store.SharesForPath(rel)
	matchedReadOnly := false
	for _, sh := range shares {
		if !actorMatchesAccess(sh.Access, actor) {
			continue
		}
		if write && !sh.Access.Write {
			matchedReadOnly = true
			continue
		}
		return b, rel, false, nil
	}
	if matchedReadOnly {
		return nil, "", false, fmt.Errorf("forbidden: share is read-only")
	}
	return nil, "", false, fmt.Errorf("forbidden: no access to %s/%s", b.Slug, rel)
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
		var cce *store.CaseCollisionError
		if errors.As(err, &cce) {
			return map[string]any{
				"error":     "case_collision",
				"message":   cce.Error(),
				"requested": cce.Requested,
				"existing":  cce.Existing,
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
		out := map[string]any{
			"bucket":       b.Slug,
			"path":         apiPath(rel),
			"url":          h.workspaceURL(b.Slug, rel),
			"entries":      entries,
			"contextFiles": hint,
		}
		if shareURL := h.shareURLForPath(b, rel, true); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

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
		out := map[string]any{
			"bucket": b.Slug,
			"url":    h.workspaceURL(b.Slug, rel),
			"stat":   st,
		}
		if shareURL := h.shareURLForPath(b, rel, st.Type == "dir"); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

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
		return map[string]any{"bucket": b.Slug, "created": true, "path": apiPath(rel), "url": h.workspaceURL(b.Slug, rel)}, false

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
		out := map[string]any{
			"moved":       true,
			"from_bucket": src.Slug,
			"to_bucket":   dst.Slug,
			"from":        apiPath(from),
			"to":          apiPath(to),
			"url":         h.workspaceURL(dst.Slug, to),
		}
		if shareURL := h.shareURLForPath(dst, to, dst.Store.IsDir(to)); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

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
		out := map[string]any{
			"copied":      true,
			"from_bucket": src.Slug,
			"to_bucket":   dst.Slug,
			"from":        apiPath(from),
			"to":          apiPath(to),
			"url":         h.workspaceURL(dst.Slug, to),
		}
		if shareURL := h.shareURLForPath(dst, to, dst.Store.IsDir(to)); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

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
			Bucket string `json:"bucket"`
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
			SHA    string `json:"sha"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		var (
			b           *buckets.Bucket
			rel         string
			data        []byte
			resolvedSHA string
			err         error
		)
		if strings.TrimSpace(a.SHA) != "" {
			parsedBucket, parsedPath, perr := parsePathInput(h.cfg, a.Bucket, a.Path)
			if perr != nil {
				return fail(perr)
			}
			b, err = h.requireBucketManager(actor, parsedBucket)
			if err != nil {
				return fail(err)
			}
			if b.History == nil || !b.History.Enabled() {
				return fail(errors.New("git history is disabled"))
			}
			rel, err = store.CleanPath(parsedPath, false)
			if err != nil {
				return fail(err)
			}
			resolvedSHA, err = b.History.ResolveCommit(ctx, a.SHA)
			if err != nil {
				return fail(err)
			}
			var found bool
			data, found, err = b.History.ShowOptional(ctx, resolvedSHA, rel)
			if err != nil {
				return fail(err)
			}
			if !found {
				return fail(store.ErrNotFound)
			}
		} else {
			var isAdmin bool
			b, rel, isAdmin, err = h.requirePathAccess(actor, a.Bucket, a.Path, false, false)
			if err != nil {
				return fail(err)
			}
			if isAdmin {
				data, err = b.Store.ReadFileAdmin(rel)
			} else {
				data, err = b.Store.ReadFile(rel)
			}
			if err != nil {
				return fail(err)
			}
		}
		res := textedit.ReadWindow(data, textedit.ReadOptions{
			Offset:      a.Offset,
			Limit:       a.Limit,
			LineNumbers: true,
			AutoOutline: textedit.IsMarkdownPath(rel),
		})
		out := map[string]any{
			"bucket":      b.Slug,
			"path":        "/" + rel,
			"url":         h.workspaceURL(b.Slug, rel),
			"sha256":      res.SHA256,
			"size":        res.Size,
			"contentType": store.ContentTypeFor(rel),
		}
		if resolvedSHA != "" {
			out["sha"] = resolvedSHA
		}
		if shareURL := h.shareURLForPath(b, rel, false); shareURL != "" {
			out["shareUrl"] = shareURL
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

	case "file_history":
		var a struct {
			Bucket  string `json:"bucket"`
			Path    string `json:"path"`
			FromSHA string `json:"from_sha"`
			ToSHA   string `json:"to_sha"`
			Limit   int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
		if err != nil {
			return fail(err)
		}
		b, err := h.requireBucketManager(actor, parsedBucket)
		if err != nil {
			return fail(err)
		}
		if b.History == nil || !b.History.Enabled() {
			return fail(errors.New("git history is disabled"))
		}
		rel, err := store.CleanPath(parsedPath, false)
		if err != nil {
			return fail(err)
		}
		if strings.TrimSpace(a.FromSHA) == "" && strings.TrimSpace(a.ToSHA) == "" {
			limit := a.Limit
			if limit <= 0 {
				limit = 15
			}
			if limit > 50 {
				limit = 50
			}
			commits, err := b.History.Log(ctx, rel, limit)
			if err != nil {
				return fail(err)
			}
			out := map[string]any{
				"bucket":  b.Slug,
				"path":    "/" + rel,
				"url":     h.workspaceURL(b.Slug, rel),
				"commits": commits,
			}
			if shareURL := h.shareURLForPath(b, rel, false); shareURL != "" {
				out["shareUrl"] = shareURL
			}
			return out, false
		}
		before, after, fromLabel, toLabel, err := resolveFileDiff(ctx, b, rel, a.FromSHA, a.ToSHA)
		if err != nil {
			return fail(err)
		}
		if textedit.IsBinary(before) || textedit.IsBinary(after) {
			return fail(errors.New("cannot diff binary file"))
		}
		if toLabel == "" {
			toLabel = "working"
		}
		diff := textedit.UnifiedDiff("/"+rel, string(before), string(after), 3)
		out := map[string]any{
			"bucket":  b.Slug,
			"path":    "/" + rel,
			"url":     h.workspaceURL(b.Slug, rel),
			"fromSha": fromLabel,
			"toSha":   toLabel,
			"diff":    diff,
		}
		if shareURL := h.shareURLForPath(b, rel, false); shareURL != "" {
			out["shareUrl"] = shareURL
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
		out := map[string]any{
			"bucket": b.Slug,
			"url":    h.workspaceURL(b.Slug, rel),
			"file":   st,
		}
		if shareURL := h.shareURLForPath(b, rel, false); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

	case "edit_file":
		var a struct {
			Bucket         string          `json:"bucket"`
			Path           string          `json:"path"`
			OldText        string          `json:"old_text"`
			NewText        string          `json:"new_text"`
			ReplaceAll     bool            `json:"replace_all"`
			Edits          []textedit.Edit `json:"edits"`
			ExpectedSHA256 *string         `json:"expected_sha256"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, rel, _, err := h.requirePathAccess(actor, a.Bucket, a.Path, false, true)
		if err != nil {
			return fail(err)
		}
		edits := a.Edits
		if len(edits) == 0 && a.OldText != "" {
			edits = []textedit.Edit{{
				OldText:    a.OldText,
				NewText:    a.NewText,
				ReplaceAll: a.ReplaceAll,
			}}
		}
		if len(edits) == 0 {
			return fail(errors.New("provide old_text/new_text or edits[]"))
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
		applied, err := textedit.ApplyEdits(before, edits)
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
		out := map[string]any{
			"bucket":       b.Slug,
			"path":         "/" + rel,
			"url":          h.workspaceURL(b.Slug, rel),
			"sha256":       st.SHA256,
			"size":         st.Size,
			"totalLines":   applied.TotalLines,
			"applied":      applied.Applied,
			"replacements": applied.Replacements,
			"matchMode":    applied.MatchMode,
			"diff":         diff,
			"file":         st,
		}
		if shareURL := h.shareURLForPath(b, rel, false); shareURL != "" {
			out["shareUrl"] = shareURL
		}
		return out, false

	case "glob_files":
		var a struct {
			Bucket  string `json:"bucket"`
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Limit   int    `json:"limit"`
			Sort    string `json:"sort"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
		if err != nil {
			return fail(err)
		}
		b, err := h.requireBucket(actor, parsedBucket)
		if err != nil {
			return fail(err)
		}
		if err := h.checkScopedBasePath(actor, parsedPath); err != nil {
			return fail(err)
		}
		entries, truncated, err := search.GlobWithOptions(b.Store, search.GlobOptions{
			BasePath: parsedPath,
			Pattern:  a.Pattern,
			Limit:    a.Limit,
			Sort:     a.Sort,
		})
		if err != nil {
			return fail(err)
		}
		files := make([]map[string]any, 0, len(entries))
		for _, e := range entries {
			files = append(files, map[string]any{
				"path":      e.Path,
				"size":      e.Size,
				"updatedAt": e.UpdatedAt,
				"url":       h.workspaceURL(b.Slug, strings.TrimPrefix(e.Path, "/")),
			})
		}
		return map[string]any{"bucket": b.Slug, "files": files, "truncated": truncated}, false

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
		parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
		if err != nil {
			return fail(err)
		}
		b, err := h.requireBucket(actor, parsedBucket)
		if err != nil {
			return fail(err)
		}
		if err := h.checkScopedBasePath(actor, parsedPath); err != nil {
			return fail(err)
		}
		cs := true
		if a.CaseSensitive != nil {
			cs = *a.CaseSensitive
		}
		matches, truncated, err := search.Grep(ctx, b.Store, search.GrepOptions{
			Pattern:       a.Pattern,
			BasePath:      parsedPath,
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
			parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
			if err != nil {
				return fail(err)
			}
			b, err := h.requireBucketManager(actor, parsedBucket)
			if err != nil {
				return fail(err)
			}
			if b.History == nil || !b.History.Enabled() {
				return fail(errors.New("git history is disabled"))
			}
			rel, err := store.CleanPath(parsedPath, false)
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
			Bucket         string               `json:"bucket"`
			Path           string               `json:"path"`
			SQL            string               `json:"sql"`
			Params         []any                `json:"params"`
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
		if len(a.Statements) > 0 {
			res, err := sqlitefs.Batch(ctx, b.Store, rel, a.Statements, a.Create, a.ExpectedSHA256, sqlitefs.ExecOptions{ForeignKeys: a.ForeignKeys})
			if err != nil {
				return fail(err)
			}
			h.publishEvent(actor, b.Slug, rel, "sqlite_batch", res.SHA256)
			return res, false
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
		parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
		if err != nil {
			return fail(err)
		}
		b, err := h.requireBucketManager(actor, parsedBucket)
		if err != nil {
			return fail(err)
		}
		if b.History == nil || !b.History.Enabled() {
			return fail(errors.New("git history is disabled"))
		}
		rel, err := store.CleanPath(parsedPath, false)
		if err != nil {
			return fail(err)
		}
		before, after, fromLabel, toLabel, err := resolveFileDiff(ctx, b, rel, a.FromSHA, a.ToSHA)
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
			parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, a.Path)
			if err != nil {
				return fail(err)
			}
			b, err := h.requireBucketManager(actor, parsedBucket)
			if err != nil {
				return fail(err)
			}
			if b.History == nil || !b.History.Enabled() {
				return fail(errors.New("git history is disabled"))
			}
			rel, err := store.CleanPath(parsedPath, false)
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
		if a.Path == nil {
			return fail(errors.New("path is required"))
		}
		parsedBucket, parsedPath, err := parsePathInput(h.cfg, a.Bucket, *a.Path)
		if err != nil {
			return fail(err)
		}
		b, err := h.requireBucket(actor, parsedBucket)
		if err != nil {
			return fail(err)
		}
		if a.Slug == nil || strings.TrimSpace(*a.Slug) == "" {
			target, err := store.ResolveShareTarget(parsedPath, a.File)
			if err != nil {
				return fail(err)
			}
			slug := h.shareSlugFor(b, target, a.New)
			a.Slug = &slug
		} else if other, existing := h.buckets.FindShare(strings.TrimSpace(*a.Slug)); existing != nil && other != nil && other.Slug != b.Slug {
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", *a.Slug, other.Slug))
		}
		sh, created, err := b.Store.SharePath(parsedPath, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		if other, existing := h.buckets.FindShare(sh.Slug); existing != nil && other != nil && other.Slug != b.Slug {
			_, _ = b.Store.Unshare(sh.Slug)
			return fail(fmt.Errorf("share slug %q already exists in bucket %q", sh.Slug, other.Slug))
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": publicShareViewerURL(b.Slug, &sh), "created": created}, false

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
		return map[string]any{"share": updated, "bucket": b.Slug, "path": apiPath(updated.Path), "url": publicShareViewerURL(b.Slug, &updated)}, false

	case "get_share":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": sh, "bucket": b.Slug, "path": apiPath(sh.Path), "url": publicShareViewerURL(b.Slug, sh)}, false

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
				"url":    publicShareViewerURL(b.Slug, sh),
			})
		}
		return map[string]any{"bucket": b.Slug, "shares": out}, false

	case "expand_share":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		b, sh, err := h.requireShare(actor, a.Slug)
		if err != nil {
			return fail(err)
		}
		expanded, err := b.Store.ExpandShare(sh.Slug, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": expanded, "bucket": b.Slug, "path": apiPath(expanded.Path), "url": publicShareViewerURL(b.Slug, &expanded)}, false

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

func resolveFileDiff(ctx context.Context, b *buckets.Bucket, rel, fromSHA, toSHA string) (before, after []byte, fromLabel, toLabel string, err error) {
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

func encodeRelSegments(rel string) string {
	clean := strings.Trim(strings.TrimSpace(rel), "/")
	if clean == "" {
		return ""
	}
	parts := strings.Split(clean, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (h *Handler) workspaceURL(bucketSlug, rel string) string {
	base := strings.TrimRight(h.cfg.PublicOrigin, "/") + "/" + url.PathEscape(bucketSlug)
	if enc := encodeRelSegments(rel); enc != "" {
		return base + "/" + enc
	}
	return base
}

func (h *Handler) shareURLForPath(b *buckets.Bucket, rel string, isDir bool) string {
	if b == nil {
		return ""
	}
	shares := b.Store.SharesForPath(rel)
	var sh *store.Share
	for _, cand := range shares {
		if sh == nil {
			sh = cand
		}
		if cand.Access.Public {
			sh = cand
			break
		}
	}
	if sh == nil {
		return ""
	}
	base := strings.TrimRight(h.cfg.PublicOrigin, "/") + "/s/" + url.PathEscape(b.Slug)
	if enc := encodeRelSegments(rel); enc != "" {
		base += "/" + enc
	}
	if isDir && !strings.HasSuffix(base, "/") {
		base += "/"
	}
	if sh.Access.Public {
		base = appendMCPShareToken(base, sh.TokenValue())
	}
	return base
}

func appendMCPShareToken(href, token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return href
	}
	sep := "?"
	if strings.Contains(href, "?") {
		sep = "&"
	}
	return href + sep + "share=" + url.QueryEscape(token)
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
	var href string
	if sh != nil && sh.IsFile() {
		out := "/s/" + url.PathEscape(bucketSlug) + "/"
		parts := strings.Split(sh.Path, "/")
		for i, p := range parts {
			parts[i] = url.PathEscape(p)
		}
		href = out + strings.Join(parts, "/")
	} else {
		rel := ""
		if sh != nil {
			rel = sh.Path
		}
		href = publicViewerURL(bucketSlug, rel)
	}
	if sh != nil && sh.Access.Public {
		href = appendMCPShareToken(href, sh.TokenValue())
	}
	return href
}

func (h *Handler) shareSlugFor(b *buckets.Bucket, cleanPath string, forceNew bool) string {
	if !forceNew {
		if existing := b.Store.ShareAtPath(cleanPath); existing != nil {
			return existing.Slug
		}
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

var scopedBlockedMCPTools = map[string]bool{
	"create_bucket":     true,
	"update_bucket":     true,
	"file_history":      true,
	"sqlite_diff":       true,
	"share_directory":   true,
	"update_share":      true,
	"expand_share":      true,
	"get_share":         true,
	"list_shares":       true,
	"unshare_directory": true,
	"get_state":         true,
	"put_state":         true,
	"patch_state":       true,
	"reset_state":       true,
	"list_comments":     true,
	"add_comment":       true,
	"resolve_comment":   true,
}

func (h *Handler) toolDefinitionsFor(actor *Actor) []toolDef {
	all := toolDefinitions()
	readOnly := actorReadOnly(actor)
	instanceAdmin := h.isInstanceAdmin(actor)
	scoped := actorScoped(actor)
	pathScoped := actor != nil && strings.TrimSpace(actor.TokenPath) != ""

	out := make([]toolDef, 0, len(all))
	for _, t := range all {
		if readOnly && mutatingMCPTools[t.Name] {
			continue
		}
		if t.Name == "create_bucket" && !instanceAdmin {
			continue
		}
		if scoped && scopedBlockedMCPTools[t.Name] {
			continue
		}
		if pathScoped && t.Name == "run_js" {
			continue
		}
		out = append(out, t)
	}
	return out
}

func toolDefinitions() []toolDef {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	boolT := func(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
	intT := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	paramsT := map[string]any{"type": "array", "description": "Positional SQL bind parameters (?, ?)", "items": map[string]any{}}
	bucketT := str("Bucket slug, e.g. team or mdp (optional when passing a Stache URL, bucket:/path, or when you have one bucket)")
	pathT := str("File or directory path, bucket:/path, or full Stache URL")
	filePathT := str("File path, bucket:/path, or full Stache URL")
	bucketSchema := map[string]any{"type": "object", "properties": map[string]any{
		"emails": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"roles":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	}}

	return []toolDef{
		{Name: "get_guide", Description: "Read an embedded Stache agent skill/guide (default topic: \"apps\" — the zero-build single-file HTML + SQLite app guide and starter kit). Call this before building an interactive app, CRM, tracker, or dashboard in Stache.", InputSchema: objSchema(map[string]any{"topic": map[string]any{"type": "string", "enum": []string{"apps"}, "description": "Guide topic (default: apps)"}})},
		{Name: "list_buckets", Description: "List filesystem buckets you administer, along with this server's name and origin.", InputSchema: objSchema(map[string]any{})},
		{Name: "create_bucket", Description: "Create a new independent bucket (instance admins only).", InputSchema: objSchema(map[string]any{"slug": str("Bucket slug (lowercase)"), "title": str("Display title"), "description": str("Description"), "admins": bucketSchema}, "slug")},
		{Name: "update_bucket", Description: "Update a bucket's title, description, or admin list.", InputSchema: objSchema(map[string]any{"slug": str("Bucket slug"), "title": str("Display title"), "description": str("Description"), "admins": bucketSchema}, "slug")},
		{Name: "ls", Description: "List entries in a directory within a bucket (includes canonical url, hidden .stache metadata for admins, and contextFiles listing readable ancestor AGENTS.md files).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": str("Directory path, bucket:/path, or Stache URL (default /)")})},
		{Name: "get_context", Description: "Load folder-level AGENTS.md instructions for a bucket path. Walks ancestors from / down to the path and returns every readable AGENTS.md plus a combined markdown string.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": pathT}, "path")},
		{Name: "stat", Description: "Inspect metadata (including sha256 and canonical url) for a file or directory.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": pathT}, "path")},
		{Name: "mkdir", Description: "Create a directory within a bucket (fails on case-only collisions with existing directories).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": pathT}, "path")},
		{Name: "mv", Description: "Move or rename a file/directory within a bucket (auto-creating missing destination parent directories), or across buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket move"), "to_bucket": str("Destination bucket for cross-bucket move"), "from": str("Source path"), "to": str("Destination path")}, "from", "to")},
		{Name: "cp", Description: "Copy a file/directory within a bucket (auto-creating missing destination parent directories), or across buckets if you are an admin of both (use from_bucket/to_bucket).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "from_bucket": str("Source bucket for cross-bucket copy"), "to_bucket": str("Destination bucket for cross-bucket copy"), "from": str("Source path"), "to": str("Destination path"), "recursive": boolT("Copy directory recursively")}, "from", "to")},
		{Name: "rm", Description: "Remove a file or directory within a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": pathT, "recursive": boolT("Remove non-empty directory")}, "path")},
		{Name: "read_file", Description: "Read a text file (bucket admins can also read .stache/share.json or pass sha for a historical git commit). Returns canonical url, sha256, '<line>: ' numbered lines (omit prefixes in edit_file), automatic Markdown heading outline on long/truncated docs, and guards against binary files.", InputSchema: objSchema(map[string]any{
			"bucket": bucketT,
			"path":   filePathT,
			"offset": intT("1-based start line"),
			"limit":  intT("Max lines (default 2000, max 10000)"),
			"sha":    str("Optional git commit SHA to read a historical snapshot (bucket admins only)"),
		}, "path")},
		{Name: "write_file", Description: "Write a text file with optional expected_sha256 or create_only CAS. Returns canonical url and file metadata.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": filePathT, "content": str("File content"), "expected_sha256": str("Optional expected current sha256 for CAS"), "create_only": boolT("Fail if file already exists")}, "path", "content")},
		{Name: "edit_file", Description: "Apply one or more atomic search-and-replace edits to a text file and return a unified diff, new sha256, and canonical url. Automatically retries CRLF, typographic quote/dash, and trailing-whitespace mismatches when unique.", InputSchema: objSchema(map[string]any{
			"bucket":          bucketT,
			"path":            filePathT,
			"old_text":        str("Exact text to find (omit '<line>: ' prefixes from read_file)"),
			"new_text":        str("Replacement text"),
			"replace_all":     boolT("Replace all occurrences of old_text"),
			"edits":           map[string]any{"type": "array", "description": "Atomic list of {old_text, new_text, replace_all?} edits applied in order", "items": map[string]any{"type": "object", "properties": map[string]any{"old_text": str("Exact text to find"), "new_text": str("Replacement text"), "replace_all": boolT("Replace all occurrences")}, "required": []string{"old_text", "new_text"}}},
			"expected_sha256": str("Optional expected current file sha256 for CAS"),
		}, "path")},
		{Name: "file_history", Description: "Inspect git commit history for a text file (when called with path only) or compute a unified diff between two commits or between a commit and the working file (when from_sha or to_sha is provided). Bucket admins only.", InputSchema: objSchema(map[string]any{
			"bucket":   bucketT,
			"path":     filePathT,
			"from_sha": str("Older commit SHA to diff from"),
			"to_sha":   str("Newer commit SHA (omit to diff against the current working file)"),
			"limit":    intT("Max commits to return in log mode (default 15, max 50)"),
		}, "path")},
		{Name: "glob_files", Description: "Find files matching a glob pattern (supports **) sorted most-recently-modified first, returning {path, size, updatedAt, url} metadata.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Glob pattern"), "path": str("Base directory, bucket:/path, or Stache URL"), "limit": intT("Max matches")}, "pattern")},
		{Name: "grep_files", Description: "Search file contents within a bucket (uses rg if available).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "pattern": str("Regex or literal pattern"), "path": str("Base directory, bucket:/path, or Stache URL"), "include": str("Filename glob filter"), "case_sensitive": boolT("Case sensitive (default true)"), "literal": boolT("Fixed string search"), "limit": intT("Max matches"), "context": intT("Lines of surrounding context (0-5)"), "files_only": boolT("Return matching file paths only")}, "pattern")},
		{Name: "run_js", Description: "Run a sandboxed JavaScript script (strict function body, synchronous host globals: fs, csv, sqlite, print, console; native JSON) scoped to one bucket with transactional filesystem and SQLite changes. `sqlite.query(...)` returns `{columns, rows, rowCount, truncated}`; `sqlite.exec(...)` returns `{rowsAffected, lastInsertRowid, sha256, size}` plus `columns/rows/rowCount/truncated` when a RETURNING statement yields rows; `sqlite.batch(...)` returns `{sha256, size, statements:[...]}`; `sqlite.tables(...)` returns an array of names. Return a JSON-serializable value with `return` (for example `return sqlite.query(...).rows.length;`). No Node APIs, modules, timers, or network.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "code": str("JavaScript source code (strict function body; use return ... for the result)"), "dry_run": boolT("Run without committing writes"), "timeout_ms": intT("Timeout in ms (default 5000, max 15000)")}, "code")},
		{Name: "sqlite_query", Description: "Run a read-only SQL query against a SQLite file inside a bucket. Pass sha to query a historical commit (bucket admins only).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": filePathT, "sql": str("SQL query"), "params": paramsT, "max_rows": intT("Max rows (default 500)"), "sha": str("Optional git commit SHA to query a historical snapshot (bucket admin)")}, "path", "sql")},
		{Name: "sqlite_exec", Description: "Run write SQL against a SQLite file inside an automatic transaction (do not include BEGIN/COMMIT/ROLLBACK). Accepts either sql (+ params) or statements[] for atomic multi-statement parameterized batches. Foreign keys are enforced by default; supports RETURNING rows.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": filePathT, "sql": str("SQL statement(s) to execute"), "params": paramsT, "statements": map[string]any{"type": "array", "description": "Optional atomic list of {sql, params?} statements", "items": map[string]any{"type": "object", "properties": map[string]any{"sql": str("SQL statement"), "params": paramsT}, "required": []string{"sql"}}}, "create": boolT("Create the database file if missing"), "expected_sha256": str("Optional expected current file sha256 for CAS"), "foreign_keys": boolT("Enforce foreign keys (default true)")}, "path")},
		{Name: "sqlite_diff", Description: "Compute a semantic SQLite schema and row diff between two git commits, or between a commit and the current working file. Bucket admins only.", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": filePathT, "from_sha": str("Older commit SHA (default: latest commit touching path / parent of to_sha)"), "to_sha": str("Newer commit SHA (omit to compare against the working file)"), "tables": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "max_changes": intT("Max stored row changes (default 200, max 2000)"), "include_schema": boolT("Include schema DDL changes (default true)")}, "path")},
		{Name: "sqlite_schema", Description: "Inspect SQLite schema metadata in one call: PRAGMA user_version, tables (columns, PK, foreign keys, indexes, row counts), views, and triggers. Pass sha to inspect a historical commit (bucket admins only).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": filePathT, "sha": str("Optional git commit SHA for a historical snapshot (bucket admin)")}, "path")},
		{Name: "share_directory", Description: "Share a directory or a single file inside a bucket (pass a file path or the file field to share one file while keeping siblings private). Shares are additive grants: overlapping parent/child shares and multiple file shares in one folder can coexist, and access is the union of matching shares. Returns a path-based viewer URL (resolve against the server origin).", InputSchema: objSchema(map[string]any{"bucket": bucketT, "path": pathT, "file": str("Optional file path relative to directory path; restricts the share to that file"), "slug": str("Optional admin override for the internal API slug; omit to auto-generate"), "new": boolT("Create an additional share even when this exact target already has one"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow anonymous public reads"), "entry": str("Entry file path"), "kind": str("auto|app|markdown|static|file|collection")}, "path")},
		{Name: "update_share", Description: "Update an existing share's metadata or access. Pass new_slug only when an admin explicitly wants to rename the internal API slug.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "new_slug": str("Optional admin override to rename the internal API slug; omit unless explicitly asked"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow public reads"), "entry": str("Entry file"), "kind": str("Kind")}, "slug")},
		{Name: "expand_share", Description: "Expand a single-file share to its containing folder while keeping the same slug, token, and existing links valid.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "get_share", Description: "Inspect a share by slug.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "list_shares", Description: "List shares in a bucket.", InputSchema: objSchema(map[string]any{"bucket": bucketT})},
		{Name: "unshare_directory", Description: "Remove one share by slug (files and other shares remain).", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "get_state", Description: "Read per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "put_state", Description: "Replace per-stache JSON state with optional if_match version.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "value": map[string]any{"description": "JSON value"}, "if_match": intT("Expected version")}, "slug", "value")},
		{Name: "patch_state", Description: "RFC 7396 merge-patch per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "patch": map[string]any{"description": "JSON merge patch"}, "if_match": intT("Expected version")}, "slug", "patch")},
		{Name: "reset_state", Description: "Reset per-stache JSON state to null.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "list_comments", Description: "List review comments on a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "add_comment", Description: "Add a review comment to a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "file": str("Relative file path"), "anchor": str("Anchor"), "body": str("Comment body")}, "slug", "body")},
		{Name: "resolve_comment", Description: "Resolve or unresolve a comment.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "id": str("Comment ID"), "resolved": boolT("Resolved state")}, "slug", "id", "resolved")},
	}
}
