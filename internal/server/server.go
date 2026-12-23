package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/collab"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/gitrepo"
	"github.com/1984vc/1984-stache/internal/mcp"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/1984vc/1984-stache/internal/ui"
	"github.com/1984vc/1984-stache/internal/watch"
)

type Server struct {
	cfg        config.Config
	buckets    *buckets.Manager
	stateCache *state.StoreCache
	collab     *collab.Manager
	auth       *auth.Handler
	authFn     Authenticator
	watchHub   *watch.Hub
	aiClient   *http.Client
	aiLimiter  *aiLimiter
	ttsLimiter *aiLimiter

	shellMux   *http.ServeMux
	contentMux *http.ServeMux
}

func New(cfg config.Config, bm *buckets.Manager, stateCache *state.StoreCache, authHandlers ...*auth.Handler) *Server {
	var ah *auth.Handler
	if len(authHandlers) > 0 {
		ah = authHandlers[0]
	}
	s := &Server{
		cfg:        cfg,
		buckets:    bm,
		stateCache: stateCache,
		collab:     collab.NewManager(stateCache, cfg.PublicOrigin),
		auth:       ah,
		watchHub:   watch.NewHub(),
		aiClient:   newAIHTTPClient(),
		aiLimiter:  newAILimiter(),
		ttsLimiter: newAILimiter(),
		shellMux:   http.NewServeMux(),
		contentMux: http.NewServeMux(),
	}
	bm.SetEvictHook(stateCache.ClosePrefix)
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	// Health
	s.shellMux.HandleFunc("GET /health", s.handleHealth)
	s.contentMux.HandleFunc("GET /health", s.handleHealth)

	// Buckets (independent filesystems with their own admins and git history)
	s.shellMux.HandleFunc("GET /api/buckets", s.handleBucketsList)
	s.shellMux.HandleFunc("POST /api/buckets", s.handleBucketCreate)
	s.shellMux.HandleFunc("GET /api/buckets/{bucket}", s.handleBucketGet)
	s.shellMux.HandleFunc("PATCH /api/buckets/{bucket}", s.handleBucketUpdate)
	s.shellMux.HandleFunc("DELETE /api/buckets/{bucket}", s.handleBucketDelete)

	// Admin filesystem API (shell host only; scoped by bucket)
	s.shellMux.HandleFunc("GET /api/fs/list", s.handleFSList)
	s.shellMux.HandleFunc("GET /api/fs/stat", s.handleFSStat)
	s.shellMux.HandleFunc("GET /api/fs/file", s.handleFSFileGet)
	s.shellMux.HandleFunc("HEAD /api/fs/file", s.handleFSFileGet)
	s.shellMux.HandleFunc("PUT /api/fs/file", s.handleFSFilePut)
	s.shellMux.HandleFunc("GET /api/fs/read", s.handleFSRead)
	s.shellMux.HandleFunc("POST /api/fs/edit", s.handleFSEdit)
	s.shellMux.HandleFunc("GET /api/fs/glob", s.handleFSGlob)
	s.shellMux.HandleFunc("POST /api/fs/dir", s.handleFSMkdir)
	s.shellMux.HandleFunc("POST /api/fs/move", s.handleFSMove)
	s.shellMux.HandleFunc("POST /api/fs/copy", s.handleFSCopy)
	s.shellMux.HandleFunc("DELETE /api/fs", s.handleFSDelete)
	s.shellMux.HandleFunc("GET /api/fs/tree", s.handleFSTree)
	s.shellMux.HandleFunc("POST /api/fs/sync", s.handleFSSync)
	s.shellMux.HandleFunc("POST /api/fs/js", s.handleFSJS)
	s.shellMux.HandleFunc("POST /api/fs/sqlite/query", s.handleSQLiteQuery)
	s.shellMux.HandleFunc("POST /api/fs/sqlite/exec", s.handleSQLiteExec)
	s.shellMux.HandleFunc("POST /api/fs/sqlite/batch", s.handleSQLiteBatch)
	s.shellMux.HandleFunc("POST /api/fs/sqlite/diff", s.handleSQLiteDiff)
	s.shellMux.HandleFunc("GET /api/fs/sqlite/schema", s.handleSQLiteSchema)
	s.shellMux.HandleFunc("GET /api/fs/watch", s.handleFSWatch)

	// Editor AI assistant (shell host only, instance admins only)
	s.shellMux.HandleFunc("GET /api/ai/status", s.handleAIStatus)
	s.shellMux.HandleFunc("POST /api/ai/chat", s.handleAIChat)
	s.shellMux.HandleFunc("POST /api/ai/tts", s.handleAITTS)

	// Search & Git history API (shell host only)
	s.shellMux.HandleFunc("GET /api/search", s.handleSearchAPI)
	s.shellMux.HandleFunc("GET /api/history", s.handleHistoryLog)
	s.shellMux.HandleFunc("POST /api/history/commit", s.handleHistoryCommit)
	s.shellMux.HandleFunc("GET /api/history/show", s.handleHistoryShow)
	s.shellMux.HandleFunc("GET /api/history/diff", s.handleHistoryDiff)
	s.shellMux.HandleFunc("POST /api/history/restore", s.handleHistoryRestore)

	// Git folders API + Git Smart HTTP (shell host only)
	s.shellMux.HandleFunc("GET /api/git/info", s.handleGitInfo)
	s.shellMux.HandleFunc("POST /api/git/init", s.handleGitInit)
	s.shellMux.HandleFunc("GET /api/git/list", s.handleGitList)
	s.shellMux.HandleFunc("GET /api/git/file", s.handleGitFile)
	s.shellMux.HandleFunc("/git/", s.handleGitHTTP)

	// Embedded TypeScript UI (shell host only)
	s.shellMux.Handle("GET /assets/", ui.AssetsHandler())
	s.shellMux.HandleFunc("GET /{$}", ui.ServeShellHTML)
	s.shellMux.HandleFunc("GET /settings/tokens", ui.ServeShellHTML)
	s.shellMux.HandleFunc("GET /settings/buckets/{bucket}", ui.ServeShellHTML)
	s.shellMux.HandleFunc("GET /shares", ui.ServeShellHTML)
	s.shellMux.HandleFunc("GET /activate", ui.ServeShellHTML)
	if s.cfg.SeparateContentHost() {
		s.shellMux.HandleFunc("GET /s/", s.handleShellShare)
		s.shellMux.HandleFunc("/share/", s.handleShellPublicShare)
	}
	// Clean workspace URLs: /<bucket> and /<bucket>/<path>
	s.shellMux.HandleFunc("/", s.handleWorkspaceShell)

	// Path-based viewer content-open handshake & access check (shell host only)
	s.shellMux.HandleFunc("GET /api/open", s.handleOpenContent)
	s.shellMux.HandleFunc("GET /api/access", s.handlePathAccess)

	// Agent surfaces (shell host only)
	s.shellMux.HandleFunc("GET /llms.txt", s.handleLLMsTxt)
	s.shellMux.HandleFunc("GET /AGENTS.md", s.handleLLMsTxt)
	s.shellMux.HandleFunc("GET /skills/stache-apps/SKILL.md", s.handleAppsSkill)
	s.shellMux.HandleFunc("GET /guides/apps", s.handleAppsSkill)
	s.shellMux.HandleFunc("GET /robots.txt", s.handleRobotsTxt)
	s.shellMux.HandleFunc("GET /favicon.svg", s.handleFavicon)
	s.shellMux.HandleFunc("GET /favicon.ico", s.handleFavicon)
	s.shellMux.HandleFunc("GET /og/{bucket}", s.handleOGImage)
	s.shellMux.HandleFunc("GET /cli", s.handleCLIScript)
	s.contentMux.HandleFunc("GET /robots.txt", s.handleRobotsTxt)
	s.contentMux.HandleFunc("GET /favicon.svg", s.handleFavicon)
	s.contentMux.HandleFunc("GET /favicon.ico", s.handleFavicon)
	s.contentMux.HandleFunc("GET /og/{bucket}", s.handleOGImage)

	// Auth & OAuth 2.1 routes
	if s.auth != nil {
		s.auth.RegisterShellRoutes(s.shellMux)
		s.auth.RegisterContentRoutes(s.contentMux)
		if !s.cfg.SeparateContentHost() {
			s.auth.RegisterContentRoutes(s.shellMux)
		}
		s.shellMux.HandleFunc("GET /api/stashes/{slug}/open", s.handleMintContentOpen)
	}

	// MCP Streamable HTTP (shell host only, strictly Bearer-only)
	mcpHandler := mcp.New(s.cfg, s.buckets, s.stateCache, func(r *http.Request) *mcp.Actor {
		if s.auth == nil {
			return nil
		}
		p := s.auth.AuthenticateBearer(r)
		if p == nil {
			return nil
		}
		id := principalToIdentity(p)
		return &mcp.Actor{
			Email:       id.Email,
			Name:        id.Name,
			Roles:       id.Roles,
			Scope:       id.Scope,
			IsAdmin:     s.isAdmin(id),
			Via:         id.Via,
			TokenBucket: id.TokenBucket,
			TokenPath:   id.TokenPath,
		}
	}, s.watchHub)
	if s.collab != nil {
		mcpHandler.SetExternalWriteHook(s.collab.NotifyPath)
	}
	s.shellMux.Handle("/mcp", mcpHandler)

	// Shares API (shell host only)
	s.shellMux.HandleFunc("GET /api/shares", s.handleSharesList)
	s.shellMux.HandleFunc("POST /api/shares", s.handleSharesCreate)
	s.shellMux.HandleFunc("GET /api/shares/{slug}", s.handleShareGet)
	s.shellMux.HandleFunc("PATCH /api/shares/{slug}", s.handleSharePatch)
	s.shellMux.HandleFunc("DELETE /api/shares/{slug}", s.handleShareDelete)
	s.shellMux.HandleFunc("POST /api/shares/{slug}/expand", s.handleShareExpand)

	// Per-stache state & comments API (shell host only)
	s.shellMux.HandleFunc("GET /api/stashes/{slug}/state", s.handleStateGet)
	s.shellMux.HandleFunc("PUT /api/stashes/{slug}/state", s.handleStatePut)
	s.shellMux.HandleFunc("PATCH /api/stashes/{slug}/state", s.handleStatePatch)
	s.shellMux.HandleFunc("DELETE /api/stashes/{slug}/state", s.handleStateDelete)
	s.shellMux.HandleFunc("GET /api/stashes/{slug}/comments", s.handleCommentsList)
	s.shellMux.HandleFunc("POST /api/stashes/{slug}/comments", s.handleCommentsCreate)
	s.shellMux.HandleFunc("PATCH /api/stashes/{slug}/comments/{id}", s.handleCommentPatch)
	s.shellMux.HandleFunc("GET /api/stashes/{slug}/collab", s.handleCollabWS)

	// Content host routes (viewer + path-scoped data APIs for HTML artifacts)
	s.contentMux.HandleFunc("GET /_assets/location.js", s.handleLocationJS)
	s.contentMux.HandleFunc("/s/", s.handleServeShare)
	s.contentMux.HandleFunc("/share/", s.handlePublicShare)
	s.contentMux.HandleFunc("GET /api/access", s.handlePathAccess)
	s.contentMux.HandleFunc("GET /api/fs/list", s.handleFSList)
	s.contentMux.HandleFunc("GET /api/fs/stat", s.handleFSStat)
	s.contentMux.HandleFunc("GET /api/fs/file", s.handleFSFileGet)
	s.contentMux.HandleFunc("HEAD /api/fs/file", s.handleFSFileGet)
	s.contentMux.HandleFunc("PUT /api/fs/file", s.handleFSFilePut)
	s.contentMux.HandleFunc("GET /api/fs/read", s.handleFSRead)
	s.contentMux.HandleFunc("POST /api/fs/edit", s.handleFSEdit)
	s.contentMux.HandleFunc("GET /api/fs/glob", s.handleFSGlob)
	s.contentMux.HandleFunc("POST /api/fs/dir", s.handleFSMkdir)
	s.contentMux.HandleFunc("POST /api/fs/move", s.handleFSMove)
	s.contentMux.HandleFunc("POST /api/fs/copy", s.handleFSCopy)
	s.contentMux.HandleFunc("DELETE /api/fs", s.handleFSDelete)
	s.contentMux.HandleFunc("GET /api/fs/tree", s.handleFSTree)
	s.contentMux.HandleFunc("POST /api/fs/sync", s.handleFSSync)
	s.contentMux.HandleFunc("POST /api/fs/sqlite/query", s.handleSQLiteQuery)
	s.contentMux.HandleFunc("POST /api/fs/sqlite/exec", s.handleSQLiteExec)
	s.contentMux.HandleFunc("POST /api/fs/sqlite/batch", s.handleSQLiteBatch)
	s.contentMux.HandleFunc("GET /api/fs/sqlite/schema", s.handleSQLiteSchema)
	s.contentMux.HandleFunc("GET /api/fs/watch", s.handleFSWatch)
	s.contentMux.HandleFunc("GET /api/search", s.handleSearchAPI)

	// In single-origin mode (local dev), expose content routes on shellMux as well.
	if !s.cfg.SeparateContentHost() {
		s.shellMux.HandleFunc("GET /_assets/location.js", s.handleLocationJS)
		s.shellMux.HandleFunc("/s/", s.handleServeShare)
		s.shellMux.HandleFunc("/share/", s.handlePublicShare)
	}
}

func limitRequestBody(w http.ResponseWriter, r *http.Request) {
	if r.Body == nil {
		return
	}
	var limit int64 = 8 << 20
	if isGitSmartHTTPPath(r.URL.Path) {
		limit = gitrepo.MaxHTTPBodyBytes + 1
	} else {
		switch {
		case r.URL.Path == "/api/fs/file" && (r.Method == http.MethodPut || r.Method == http.MethodPost):
			limit = maxUploadBytes + 1
		case r.URL.Path == "/api/fs/sync" && r.Method == http.MethodPost:
			limit = maxSyncBytes + 1
		case r.URL.Path == "/mcp":
			limit = 64 << 20
		case r.URL.Path == "/api/fs/js":
			limit = 16 << 20
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	limitRequestBody(w, r)
	if s.cfg.SeparateContentHost() {
		if config.MatchHost(r.Host, s.cfg.PublicHost(), s.cfg.PublicScheme()) {
			s.shellMux.ServeHTTP(w, r)
			return
		}
		if config.MatchHost(r.Host, s.cfg.ContentHost(), s.cfg.ContentScheme()) {
			s.contentMux.ServeHTTP(w, r)
			return
		}
		writeJSON(w, http.StatusMisdirectedRequest, map[string]string{
			"error": "unknown host",
		})
		return
	}

	// Single-origin mode (local dev): accept configured host.
	if r.Host != "" && !config.MatchHost(r.Host, s.cfg.PublicHost(), s.cfg.PublicScheme()) {
		writeJSON(w, http.StatusMisdirectedRequest, map[string]string{
			"error": "unknown host",
		})
		return
	}
	s.shellMux.ServeHTTP(w, r)
}

func (s *Server) ShellHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitRequestBody(w, r)
		s.shellMux.ServeHTTP(w, r)
	})
}

func (s *Server) ContentHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limitRequestBody(w, r)
		s.contentMux.ServeHTTP(w, r)
	})
}

func (s *Server) Close() {
	if s.collab != nil {
		s.collab.Close()
	}
	if s.watchHub != nil {
		s.watchHub.Close()
	}
	s.stateCache.CloseAll()
}

func (s *Server) handleCollabWS(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := s.authenticate(r)
	if id == nil {
		s.writeUnauthorized(w, r, "")
		return
	}
	if !s.canWriteShareRequest(r, b, sh, id) || scopeIsReadOnly(id.Scope) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Write access required."})
		return
	}
	relSub := r.URL.Query().Get("path")
	var cleanSub, fullRel string
	if sh.IsFile() {
		if relSub != "" {
			clean, err := store.CleanPath(relSub, false)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
				return
			}
			if clean != sh.File {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "This share only covers one file."})
				return
			}
		}
		cleanSub = sh.File
		fullRel = sh.Path
	} else {
		if relSub == "" {
			relSub = sh.Entry
		}
		if relSub == "" {
			relSub = "index.md"
		}
		clean, err := store.CleanPath(relSub, false)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
			return
		}
		cleanSub = clean
		fullRel = cleanSub
		if sh.Path != "" {
			fullRel = sh.Path + "/" + cleanSub
		}
	}
	if !tokenScopeAllowsPath(id, b, fullRel) {
		s.writeAccessDenied(w, id)
		return
	}
	s.collab.ServeWS(w, r, b.Store, sh, cleanSub, id.Email, id.Name)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePathAccess(w http.ResponseWriter, r *http.Request) {
	b, ok := s.resolveBucketForAPI(w, bucketFromQuery(r))
	if !ok {
		return
	}
	raw := r.URL.Query().Get("path")
	if raw == "" {
		raw = "/"
	}
	rel, err := store.CleanPath(raw, true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	id := s.authenticate(r)
	if id != nil && (!tokenScopeAllowsPath(id, b, rel) || (id.Via == "view" && !viewScopeAllows(b, id, rel))) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	isAdmin := s.isBucketAdmin(b, id)
	if id != nil && id.Via == "view" {
		isAdmin = false
	}
	shares := b.Store.SharesForPath(rel)
	readShare, canRead := s.canReadAnyShare(r, b, shares, id)
	_, canWrite := s.canWriteAnyShare(r, b, shares, id)
	if id != nil && scopeIsReadOnly(id.Scope) {
		canWrite = false
	}
	var shareOut *shareSummary
	if canRead && readShare != nil {
		sum := toShareSummaryForViewer(b, *readShare, isAdmin)
		shareOut = &sum
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":   b.Slug,
		"title":    b.Title,
		"path":     apiPath(rel),
		"isAdmin":  isAdmin,
		"canRead":  canRead,
		"canWrite": canWrite,
		"share":    shareOut,
	})
}

// handleShellShare serves the SPA shell for viewer URLs on the shell origin.
// Raw downloads (?raw=1) are handed to the /api/open handshake so clients that
// follow redirects reach the content origin and receive the raw bytes.
func (s *Server) handleShellShare(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("raw") == "1" {
		http.Redirect(w, r, "/api/open?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	meta := s.shellSharePreviewMeta(r)
	if meta != "" {
		ui.ServeShellHTMLWithHead(w, r, meta)
		return
	}
	ui.ServeShellHTML(w, r)
}

func (s *Server) shellSharePreviewMeta(r *http.Request) string {
	rest := strings.TrimPrefix(r.URL.Path, "/s/")
	if rest == "" {
		return ""
	}
	bucketSeg := rest
	sub := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		bucketSeg = rest[:i]
		sub = rest[i+1:]
	}
	b := s.findBucketBySegment(bucketSeg)
	if b == nil {
		return ""
	}
	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		return ""
	}
	shares := b.Store.SharesForPath(cleanSub)
	for _, cand := range shares {
		if !cand.Access.Public || !s.requestHasShareToken(r, cand) {
			continue
		}
		isDir := b.Store.IsDir(cleanSub) || strings.HasSuffix(r.URL.Path, "/")
		return s.sharePreviewMetaHTML(b, cand, cleanSub, isDir)
	}
	return ""
}

func (s *Server) handleWorkspaceShell(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	if trimmed == "" {
		ui.ServeShellHTML(w, r)
		return
	}
	seg := trimmed
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		seg = trimmed[:i]
	}
	if s.findBucketBySegment(seg) != nil {
		ui.ServeShellHTML(w, r)
		return
	}
	http.NotFound(w, r)
}

// handleOpenContent is the shell-origin entry point used by the frame UI for
// path-based viewer URLs (/s/<bucket>/<path>). It authorizes the viewer,
// then redirects either directly to public content or through a short-lived
// view grant on the content origin.
func (s *Server) handleOpenContent(w http.ResponseWriter, r *http.Request) {
	next := r.URL.Query().Get("next")
	if !validContentViewerNext(next) {
		http.Error(w, "invalid next", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(next, "/share/") {
		u, err := url.Parse(next)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		code, _, ok := parsePublicSharePath(u.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, sh := s.buckets.FindShareByToken(code)
		if b == nil || sh == nil || !sh.Access.Public {
			s.writeWebGate(w, r, nil, nil, "", http.StatusNotFound, "Link not found", "This share link is invalid or has been revoked.")
			return
		}
		if !s.cfg.SeparateContentHost() {
			http.Redirect(w, r, next, http.StatusFound)
			return
		}
		http.Redirect(w, r, strings.TrimRight(s.cfg.ContentOrigin, "/")+next, http.StatusFound)
		return
	}
	b, cleanSub, ok := s.parseViewerNext(next)
	if !ok {
		http.NotFound(w, r)
		return
	}
	shares := b.Store.SharesForPath(cleanSub)
	id := s.authenticate(r)
	nextToken := ""
	if u, err := url.Parse(next); err == nil {
		nextToken = u.Query().Get("share")
	}
	for _, cand := range shares {
		if cand.Access.Public && (tokenMatchesShare(nextToken, cand) || tokenMatchesShare(r.URL.Query().Get("share"), cand)) {
			s.setShareTokenCookie(w, cand.TokenValue())
		}
	}
	var chosen *store.Share
	allowed := false
	if len(shares) > 0 {
		chosen = shares[0]
	}
	if s.isBucketAdmin(b, id) {
		allowed = true
	} else {
		for _, cand := range shares {
			if !s.canReadShare(b, cand, id) {
				continue
			}
			if cand.Access.Public && !s.shareTokenExempt(b, id) &&
				!tokenMatchesShare(nextToken, cand) && !s.requestHasShareToken(r, cand) {
				continue
			}
			chosen = cand
			allowed = true
			break
		}
	}
	if id != nil && !tokenScopeAllowsPath(id, b, cleanSub) {
		allowed = false
	}
	if !allowed {
		for _, cand := range shares {
			if cand.Access.Public && !s.shareTokenExempt(b, id) &&
				!tokenMatchesShare(nextToken, cand) && !s.requestHasShareToken(r, cand) {
				s.writeWebGate(
					w, r, id, b, cleanSub, http.StatusNotFound,
					"Private page",
					"This page is private. Use the exact link you were given, or sign in with an account that has access.",
				)
				return
			}
		}
		s.writeWebAccessDenied(w, r, id, b, cleanSub)
		return
	}
	if !s.cfg.SeparateContentHost() {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	if id == nil {
		http.Redirect(w, r, s.cfg.ContentOrigin+next, http.StatusFound)
		return
	}
	if s.auth == nil {
		http.Redirect(w, r, s.cfg.ContentOrigin+next, http.StatusFound)
		return
	}
	grantSlug := "path"
	grantPrefix := ""
	if chosen != nil {
		grantSlug = chosen.Slug
		grantPrefix = chosen.Path
	}
	grant, err := s.auth.Store().SignViewGrant(grantSlug, b.Slug, grantPrefix, auth.Principal{
		Email: id.Email,
		Name:  id.Name,
		Sub:   id.Sub,
		Roles: id.Roles,
	}, 2*time.Minute)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "grant_failed"})
		return
	}
	target := s.cfg.ContentOrigin + "/_open?grant=" + url.QueryEscape(grant) + "&next=" + url.QueryEscape(next)
	http.Redirect(w, r, target, http.StatusFound)
}

func validContentViewerNext(raw string) bool {
	if raw == "" || (!strings.HasPrefix(raw, "/s/") && !strings.HasPrefix(raw, "/share/")) || strings.HasPrefix(raw, "//") ||
		strings.HasPrefix(raw, "/\\") || strings.ContainsAny(raw, "\\\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "" && u.Host == "" && (strings.HasPrefix(u.Path, "/s/") || strings.HasPrefix(u.Path, "/share/"))
}

func (s *Server) parseViewerNext(raw string) (*buckets.Bucket, string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(u.Path, "/s/") {
		return nil, "", false
	}
	rest := strings.TrimPrefix(u.Path, "/s/")
	if rest == "" {
		return nil, "", false
	}
	bucketSeg := rest
	sub := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		bucketSeg = rest[:i]
		sub = rest[i+1:]
	}
	b := s.findBucketBySegment(bucketSeg)
	if b == nil {
		return nil, "", false
	}
	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		return nil, "", false
	}
	return b, cleanSub, true
}

func (s *Server) handleMintContentOpen(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	b, sh := s.resolveShare(slug)
	if sh == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	id := s.authenticate(r)
	if !s.canReadShare(b, sh, id) || (id != nil && !tokenScopeAllowsPath(id, b, sh.Path)) {
		s.writeAccessDenied(w, id)
		return
	}
	next := r.URL.Query().Get("next")
	if next == "" {
		next = publicShareURL(b.Slug, *sh)
	}
	if !validContentViewerNext(next) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_next"})
		return
	}
	if id == nil {
		http.Redirect(w, r, s.cfg.ContentOrigin+next, http.StatusFound)
		return
	}
	grant, err := s.auth.Store().SignViewGrant(slug, b.Slug, sh.Path, auth.Principal{
		Email: id.Email,
		Name:  id.Name,
		Sub:   id.Sub,
		Roles: id.Roles,
	}, 2*time.Minute)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "grant_failed"})
		return
	}
	target := s.cfg.ContentOrigin + "/_open?grant=" + url.QueryEscape(grant) + "&next=" + url.QueryEscape(next)
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) publishWatch(bucket, rel, kind, sha, actor string) {
	if s.watchHub == nil {
		return
	}
	s.watchHub.Publish(watch.Event{
		Bucket: bucket,
		Path:   apiPath(rel),
		Kind:   kind,
		SHA256: sha,
		Actor:  actor,
	})
}

func actorFromIdentity(id *Identity) string {
	if id == nil {
		return ""
	}
	return id.Email
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
