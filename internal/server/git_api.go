package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/1984vc/1984-stache/internal/fslock"
	"github.com/1984vc/1984-stache/internal/gitrepo"
	"github.com/1984vc/1984-stache/internal/store"
)

const maxGitFileViewBytes = 10 << 20 // 10 MiB

var gitHTTPEndpoints = []string{
	"/info/refs",
	"/git-upload-pack",
	"/git-receive-pack",
	"/HEAD",
}

// parseGitHTTPPath parses /git/<bucket>[/<repo-path>][.git]<git-endpoint>.
func parseGitHTTPPath(urlPath string) (bucketSeg, repoRel, gitSubPath string, ok bool) {
	if !strings.HasPrefix(urlPath, "/git/") {
		return "", "", "", false
	}
	rest := strings.TrimPrefix(urlPath, "/git/")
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
	bSeg, err := url.PathUnescape(parts[0])
	if err != nil || strings.TrimSpace(bSeg) == "" {
		return "", "", "", false
	}
	var rel string
	if len(parts) == 2 && parts[1] != "" {
		unesc, err := url.PathUnescape(parts[1])
		if err != nil {
			return "", "", "", false
		}
		clean, err := store.CleanPath(unesc, true)
		if err != nil {
			return "", "", "", false
		}
		rel = clean
	}
	return bSeg, rel, sub, true
}

func (s *Server) authenticateGit(r *http.Request) *Identity {
	if s.authFn != nil {
		return s.authFn(r)
	}
	if s.auth == nil {
		return nil
	}
	if p := s.auth.AuthenticateBearer(r); p != nil {
		return principalToIdentity(p)
	}
	if p := s.auth.AuthenticateBasicToken(r); p != nil {
		return principalToIdentity(p)
	}
	return nil
}

func (s *Server) writeGitAuthChallenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="stache"`)
	http.Error(w, fmt.Sprintf("Authentication required. Use your Stache personal token as the password (create one at %s/settings/tokens or via 'stache login').", s.cfg.PublicOrigin), http.StatusUnauthorized)
}

func (s *Server) gitCloneURL(bucketSlug, repoRel string) string {
	base := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/git/" + url.PathEscape(bucketSlug)
	if enc := encodeRelSegments(repoRel); enc != "" {
		return base + "/" + enc + ".git"
	}
	return base + ".git"
}

func isGitSmartHTTPPath(urlPath string) bool {
	if strings.HasPrefix(urlPath, "/git/") {
		_, _, _, ok := parseGitHTTPPath(urlPath)
		return ok
	}
	if strings.HasPrefix(urlPath, "/share/") {
		_, _, _, ok := parseShareGitHTTPPath(urlPath)
		return ok
	}
	return false
}

func writeGitBackendError(w http.ResponseWriter, err error) {
	if errors.Is(err, gitrepo.ErrRequestTooLarge) || errors.Is(err, gitrepo.ErrTooLarge) {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "git backend unavailable", http.StatusServiceUnavailable)
}

func (s *Server) handleGitHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	bucketSeg, repoRel, gitSubPath, ok := parseGitHTTPPath(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}

	isPush := gitSubPath == "/git-receive-pack" ||
		(gitSubPath == "/info/refs" && r.URL.Query().Get("service") == "git-receive-pack")

	id := s.authenticateGit(r)
	b := s.findBucketBySegment(bucketSeg)
	if b == nil {
		if id == nil {
			s.writeGitAuthChallenge(w)
			return
		}
		http.NotFound(w, r)
		return
	}

	repoDir := b.Path
	if repoRel != "" {
		resolved, err := b.Store.AbsPath(repoRel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		repoDir = resolved
	}
	if !gitrepo.IsRepoDir(repoDir) {
		if id == nil {
			s.writeGitAuthChallenge(w)
			return
		}
		http.NotFound(w, r)
		return
	}

	if !tokenScopeAllowsPath(id, b, repoRel) {
		if id == nil {
			s.writeGitAuthChallenge(w)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	if isPush {
		if id == nil {
			s.writeGitAuthChallenge(w)
			return
		}
		if scopeIsReadOnly(id.Scope) {
			http.Error(w, "read-only token cannot push", http.StatusForbidden)
			return
		}
		if _, allowed := s.canWriteAnyShare(r, b, b.Store.SharesForPath(repoRel), id); !allowed {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	} else {
		if _, allowed := s.canReadAnyShare(r, b, b.Store.SharesForPath(repoRel), id); !allowed {
			if id == nil {
				s.writeGitAuthChallenge(w)
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}

	remoteUser := ""
	if id != nil {
		remoteUser = id.Email
		if remoteUser == "" {
			remoteUser = "stache"
		}
	}

	if isPush {
		unlock := fslock.Lock(b.Path)
		defer unlock()
		if err := gitrepo.EnsureHTTPConfig(r.Context(), repoDir); err != nil {
			http.Error(w, "git repo configuration failed", http.StatusInternalServerError)
			return
		}
		if gitSubPath == "/git-receive-pack" {
			// Snapshot any uncommitted web/API edits before receiving pushed commits
			// so they aren't clobbered and git pull can merge them cleanly.
			_, _ = gitrepo.CommitDirty(r.Context(), repoDir, id.Name, id.Email, "stache: web/api edits")
		}
		if err := gitrepo.ServeHTTPBackend(w, r, repoDir, gitSubPath, remoteUser); err != nil {
			writeGitBackendError(w, err)
			return
		}
		if gitSubPath == "/git-receive-pack" {
			s.publishWatch(b.Slug, repoRel, "git_push", "", actorFromIdentity(id))
		}
		return
	}

	unlock := fslock.RLock(b.Path)
	defer unlock()
	if err := gitrepo.ServeHTTPBackend(w, r, repoDir, gitSubPath, remoteUser); err != nil {
		writeGitBackendError(w, err)
		return
	}
}

func (s *Server) handleGitInfo(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		rawPath = "/"
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), rawPath, true)
	if !ok {
		return
	}
	if !gitrepo.Available() {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "isRepo": false})
		return
	}
	includeBucket := r.URL.Query().Get("include_bucket") == "1"
	var repoRel string
	var found bool
	if includeBucket {
		repoRel, found = gitrepo.FindRepo(b.Path, rel)
	} else {
		repoRel, found = gitrepo.FindSubRepo(b.Path, rel)
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled": true,
			"isRepo":  false,
			"bucket":  b.Slug,
			"path":    apiPath(rel),
		})
		return
	}
	repoDir := b.Path
	if repoRel != "" {
		repoDir = filepath.Join(b.Path, filepath.FromSlash(repoRel))
	}
	info, err := gitrepo.Info(r.Context(), repoDir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "git_info_failed", "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":    true,
		"isRepo":     true,
		"bucket":     b.Slug,
		"path":       apiPath(rel),
		"repoPath":   apiPath(repoRel),
		"cloneUrl":   s.gitCloneURL(b.Slug, repoRel),
		"headBranch": info.HeadBranch,
		"headSha":    info.HeadSHA,
		"dirty":      info.Dirty,
		"branches":   info.Branches,
	})
}

func (s *Server) handleGitInit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Bucket        string `json:"bucket"`
		Path          string `json:"path"`
		DefaultBranch string `json:"defaultBranch"`
		InitialCommit *bool  `json:"initialCommit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json", "message": "Invalid JSON body."})
		return
	}
	b, id, rel, _, ok := s.requirePathWrite(w, r, body.Bucket, body.Path, false)
	if !ok {
		return
	}
	if !gitrepo.Available() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "git_unavailable", "message": "git binary is not available on this server"})
		return
	}
	unlock := fslock.Lock(b.Path)
	initResult, err := gitrepo.Init(r.Context(), b.Path, rel, body.DefaultBranch, &gitrepo.InitOptions{InitialCommit: body.InitialCommit})
	unlock()
	if err != nil {
		if errors.Is(err, gitrepo.ErrBadRef) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_branch", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "git_init_failed", "message": err.Error()})
		return
	}
	repoDir := filepath.Join(b.Path, filepath.FromSlash(rel))
	info, _ := gitrepo.Info(r.Context(), repoDir)
	s.publishWatch(b.Slug, rel, "git_init", "", actorFromIdentity(id))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                   true,
		"enabled":              true,
		"isRepo":               true,
		"bucket":               b.Slug,
		"repoPath":             apiPath(rel),
		"cloneUrl":             s.gitCloneURL(b.Slug, rel),
		"headBranch":           info.HeadBranch,
		"headSha":              info.HeadSHA,
		"dirty":                info.Dirty,
		"branches":             info.Branches,
		"initialCommitCreated": initResult.InitialCommitCreated,
	})
}

func (s *Server) handleGitList(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		rawPath = "/"
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ref_required", "message": "Query parameter 'ref' (branch name) is required."})
		return
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), rawPath, true)
	if !ok {
		return
	}
	repoRel, found := gitrepo.FindRepo(b.Path, rel)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_a_repo", "message": "No git repository covers this path."})
		return
	}
	subPath := rel
	if repoRel != "" {
		subPath = strings.TrimPrefix(strings.TrimPrefix(rel, repoRel), "/")
	}
	repoDir := b.Path
	if repoRel != "" {
		repoDir = filepath.Join(b.Path, filepath.FromSlash(repoRel))
	}
	entries, err := gitrepo.ListTree(r.Context(), repoDir, ref, subPath, repoRel)
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":   b.Slug,
		"path":     apiPath(rel),
		"repoPath": apiPath(repoRel),
		"ref":      ref,
		"entries":  entries,
	})
}

func (s *Server) handleGitFile(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.Query().Get("path")
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ref_required", "message": "Query parameter 'ref' (branch name) is required."})
		return
	}
	b, _, rel, _, ok := s.requirePathRead(w, r, bucketFromQuery(r), rawPath, false)
	if !ok {
		return
	}
	repoRel, found := gitrepo.FindRepo(b.Path, rel)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_a_repo", "message": "No git repository covers this path."})
		return
	}
	subPath := rel
	if repoRel != "" {
		subPath = strings.TrimPrefix(strings.TrimPrefix(rel, repoRel), "/")
	}
	if subPath == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_path", "message": "File path required."})
		return
	}
	repoDir := b.Path
	if repoRel != "" {
		repoDir = filepath.Join(b.Path, filepath.FromSlash(repoRel))
	}
	data, err := gitrepo.ReadFile(r.Context(), repoDir, ref, subPath, maxGitFileViewBytes)
	if err != nil {
		writeGitError(w, err)
		return
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(subPath)))
	if ct == "" || strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "image/svg") {
		// Serve HTML/SVG from branch preview as plain text on the shell origin to prevent XSS.
		ct = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func writeGitError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, gitrepo.ErrBadRef):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_ref", "message": err.Error()})
	case errors.Is(err, gitrepo.ErrNotFound), errors.Is(err, gitrepo.ErrNotRepo):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found", "message": err.Error()})
	case errors.Is(err, gitrepo.ErrTooLarge):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "file_too_large", "message": err.Error()})
	case errors.Is(err, gitrepo.ErrNotRegular):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "not_a_file", "message": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "git_error", "message": err.Error()})
	}
}
