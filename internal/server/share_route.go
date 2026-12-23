package server

import (
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/1984vc/1984-stache/internal/fslock"
	"github.com/1984vc/1984-stache/internal/gitrepo"
	"github.com/1984vc/1984-stache/internal/store"
	"github.com/1984vc/1984-stache/internal/ui"
)

// parseShareGitHTTPPath parses /share/<code>[.git][/<sub-repo>[.git]]<git-endpoint>.
func parseShareGitHTTPPath(urlPath string) (code, subRepoRel, gitSubPath string, ok bool) {
	if !strings.HasPrefix(urlPath, "/share/") {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(urlPath, "/share/")
	repoPart := ""
	sub := ""

	for _, ep := range gitHTTPEndpoints {
		if strings.HasSuffix(rest, ep) {
			repoPart = strings.TrimSuffix(rest, ep)
			sub = ep
			break
		}
	}
	if sub == "" {
		if idx := strings.Index(rest, "/objects/"); idx > 0 {
			repoPart = rest[:idx]
			sub = rest[idx:]
		} else {
			return "", "", "", false
		}
	}
	if _, valid := gitrepo.ValidateGitSubPath(sub); !valid {
		return "", "", "", false
	}

	repoPart = strings.TrimSuffix(repoPart, ".git")
	repoPart = strings.Trim(repoPart, "/")
	if repoPart == "" {
		return "", "", "", false
	}

	parts := strings.SplitN(repoPart, "/", 2)
	cSeg, err := url.PathUnescape(parts[0])
	if err != nil {
		return "", "", "", false
	}
	cSeg = strings.TrimSuffix(strings.TrimSpace(cSeg), ".git")
	if cSeg == "" {
		return "", "", "", false
	}

	var rel string
	if len(parts) == 2 && parts[1] != "" {
		unesc, err := url.PathUnescape(parts[1])
		if err != nil {
			return "", "", "", false
		}
		unesc = strings.TrimSuffix(unesc, ".git")
		clean, err := store.CleanPath(unesc, true)
		if err != nil {
			return "", "", "", false
		}
		rel = clean
	}
	return cSeg, rel, sub, true
}

func (s *Server) handleShareGitHTTP(w http.ResponseWriter, r *http.Request, code, subRepoRel, gitSubPath string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	b, sh := s.buckets.FindShareByToken(code)
	if b == nil || sh == nil || !sh.Access.Public || sh.IsFile() {
		http.NotFound(w, r)
		return
	}

	isPush := gitSubPath == "/git-receive-pack" ||
		(gitSubPath == "/info/refs" && r.URL.Query().Get("service") == "git-receive-pack")
	if isPush {
		http.Error(w, "Anonymous push via share link is not allowed.", http.StatusForbidden)
		return
	}

	targetRel, err := store.CleanPath(joinRel(sh.Path, subRepoRel), true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !shareCoversPath(sh, targetRel) {
		http.NotFound(w, r)
		return
	}

	repoDir := b.Path
	if targetRel != "" {
		repoDir = filepath.Join(b.Path, filepath.FromSlash(targetRel))
	}
	if !gitrepo.IsRepoDir(repoDir) {
		http.NotFound(w, r)
		return
	}
	unlock := fslock.RLock(b.Path)
	defer unlock()
	if err := gitrepo.ServeHTTPBackend(w, r, repoDir, gitSubPath, ""); err != nil {
		http.Error(w, "git backend unavailable", http.StatusServiceUnavailable)
		return
	}
}

func parsePublicSharePath(urlPath string) (code, sub string, ok bool) {
	if !strings.HasPrefix(urlPath, "/share/") {
		return "", "", false
	}
	rest := strings.TrimPrefix(urlPath, "/share/")
	if rest == "" {
		return "", "", false
	}
	var codeSeg string
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		codeSeg = rest[:i]
		sub = rest[i+1:]
	} else {
		codeSeg = rest
	}
	codeSeg, err := url.PathUnescape(codeSeg)
	if err != nil || strings.TrimSpace(codeSeg) == "" {
		return "", "", false
	}
	return codeSeg, sub, true
}

// handlePublicShare serves capability-URL public shares at /share/<code>/...
// (and anonymous read-only Git Smart HTTP at /share/<code>[.git][/<subpath>.git]/*).
func (s *Server) handlePublicShare(w http.ResponseWriter, r *http.Request) {
	if code, subRepoRel, gitSubPath, ok := parseShareGitHTTPPath(r.URL.Path); ok {
		s.handleShareGitHTTP(w, r, code, subRepoRel, gitSubPath)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}

	code, sub, ok := parsePublicSharePath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, sh := s.buckets.FindShareByToken(code)
	if b == nil || sh == nil || !sh.Access.Public {
		s.writeWebGate(
			w, r, nil, nil, "", http.StatusNotFound,
			"Link not found",
			"This share link is invalid or has been revoked.",
		)
		return
	}

	// Silently set the HttpOnly share cookie so interactive HTML apps calling
	// same-origin /api/fs/... or /api/fs/sqlite/... keep working with zero changes.
	s.setShareTokenCookie(w, sh.TokenValue())

	id := s.authenticate(r)
	loggedIn := id != nil && (s.isBucketAdmin(b, id) || s.canReadShare(b, sh, id))
	vctx := viewerCtx{
		ShareCode: sh.TokenValue(),
		ShareRoot: sh.Path,
		LoggedIn:  loggedIn,
	}

	// Single-file share: only serve the exact shared file (siblings stay private).
	if sh.IsFile() {
		cleanSub := strings.Trim(sub, "/")
		if cleanSub != "" && cleanSub != path.Base(sh.Path) {
			http.NotFound(w, r)
			return
		}
		if !b.Store.Exists(sh.Path) || b.Store.IsDir(sh.Path) {
			http.NotFound(w, r)
			return
		}
		s.serveViewerFileWithCtx(w, r, b, sh, sh.Path, vctx)
		return
	}

	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	fullRel := joinRel(sh.Path, cleanSub)

	// Explicit folder listing view.
	if r.URL.Query().Get("view") == "files" {
		if !b.Store.IsDir(fullRel) {
			http.NotFound(w, r)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/") {
			s.redirectDirSlash(w, r)
			return
		}
		s.serveDirectoryListingWithCtx(w, r, b, sh, fullRel, vctx)
		return
	}

	// Directory: redirect to trailing slash so relative links resolve inside
	// /share/<code>/, then render entry/index or directory listing.
	if b.Store.IsDir(fullRel) {
		if !strings.HasSuffix(r.URL.Path, "/") {
			s.redirectDirSlash(w, r)
			return
		}
		if sh.Entry != "" && sh.Path == fullRel {
			if entryRel, err := store.CleanPath(joinRel(fullRel, sh.Entry), false); err == nil &&
				b.Store.Exists(entryRel) && !b.Store.IsDir(entryRel) {
				s.serveViewerFileWithCtx(w, r, b, sh, entryRel, vctx)
				return
			}
		}
		for _, idx := range []string{"index.html", "index.md", "index.markdown", "README.md"} {
			rel := joinRel(fullRel, idx)
			if b.Store.Exists(rel) && !b.Store.IsDir(rel) {
				s.serveViewerFileWithCtx(w, r, b, sh, rel, vctx)
				return
			}
		}
		s.serveDirectoryListingWithCtx(w, r, b, sh, fullRel, vctx)
		return
	}

	// Exact file.
	if b.Store.Exists(fullRel) && !b.Store.IsDir(fullRel) {
		s.serveViewerFileWithCtx(w, r, b, sh, fullRel, vctx)
		return
	}

	// Extensionless convenience: /foo -> /foo.html or /foo.md.
	if cleanSub != "" {
		for _, candidate := range []string{fullRel + ".html", fullRel + ".md"} {
			if b.Store.Exists(candidate) && !b.Store.IsDir(candidate) {
				s.serveViewerFileWithCtx(w, r, b, sh, candidate, vctx)
				return
			}
		}
	}

	// SPA fallback for app shares.
	if sh.Kind == "app" {
		idx := joinRel(sh.Path, "index.html")
		if b.Store.Exists(idx) && !b.Store.IsDir(idx) {
			s.serveViewerFileWithCtx(w, r, b, sh, idx, vctx)
			return
		}
	}

	// Custom 404.html inside the share root.
	notFoundRel := joinRel(sh.Path, "404.html")
	if b.Store.Exists(notFoundRel) && !b.Store.IsDir(notFoundRel) {
		if data, err := b.Store.ReadFile(notFoundRel); err == nil {
			s.setDocHeaders(w, sh, "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			if r.Method != http.MethodHead {
				_, _ = w.Write(data)
			}
			return
		}
	}
	http.NotFound(w, r)
}

// handleShellPublicShare handles /share/... on the shell origin when
// SeparateContentHost() is enabled. Git Smart HTTP is served directly; web
// requests serve the SPA shell with OG preview metadata.
func (s *Server) handleShellPublicShare(w http.ResponseWriter, r *http.Request) {
	if code, subRepoRel, gitSubPath, ok := parseShareGitHTTPPath(r.URL.Path); ok {
		s.handleShareGitHTTP(w, r, code, subRepoRel, gitSubPath)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	if r.URL.Query().Get("raw") == "1" {
		http.Redirect(w, r, strings.TrimRight(s.cfg.ContentOrigin, "/")+r.URL.RequestURI(), http.StatusFound)
		return
	}
	// Redirect /share/<code> -> /share/<code>/ for folder shares so relative links resolve cleanly.
	if code, sub, ok := parsePublicSharePath(r.URL.Path); ok {
		if b, sh := s.buckets.FindShareByToken(code); b != nil && sh != nil && sh.Access.Public && !sh.IsFile() {
			if cleanSub, err := store.CleanPath(sub, true); err == nil {
				fullRel := joinRel(sh.Path, cleanSub)
				if b.Store.IsDir(fullRel) && !strings.HasSuffix(r.URL.Path, "/") {
					s.redirectDirSlash(w, r)
					return
				}
			}
		}
	}
	meta := s.shellPublicSharePreviewMeta(r)
	if meta != "" {
		ui.ServeShellHTMLWithHead(w, r, meta)
		return
	}
	ui.ServeShellHTML(w, r)
}

func (s *Server) shellPublicSharePreviewMeta(r *http.Request) string {
	code, sub, ok := parsePublicSharePath(r.URL.Path)
	if !ok {
		return ""
	}
	b, sh := s.buckets.FindShareByToken(code)
	if b == nil || sh == nil || !sh.Access.Public {
		return ""
	}
	if sh.IsFile() {
		cleanSub := strings.Trim(sub, "/")
		if cleanSub != "" && cleanSub != path.Base(sh.Path) {
			return ""
		}
		return s.sharePreviewMetaHTML(b, sh, sh.Path, false)
	}
	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		return ""
	}
	fullRel := joinRel(sh.Path, cleanSub)
	isDir := b.Store.IsDir(fullRel) || strings.HasSuffix(r.URL.Path, "/")
	return s.sharePreviewMetaHTML(b, sh, fullRel, isDir)
}
