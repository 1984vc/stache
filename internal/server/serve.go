package server

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/gitrepo"
	"github.com/1984vc/1984-stache/internal/store"
)

const locationJS = `(function(){var l=false;try{var s=document.getElementsByTagName("script");for(var i=0;i<s.length;i++){if(/[?&]listing=1(&|$)/.test(s[i].src||"")){l=true;break;}}}catch(e){}function send(){try{parent.postMessage({type:"stache:location",path:location.pathname,search:location.search,hash:location.hash,listing:l},"*");}catch(e){}}function end(){if(!l)return;try{parent.postMessage({type:"stache:listing-end"},"*");}catch(e){}}function markExt(a){if(!a||a.hasAttribute("download"))return;if(a.target&&a.target!=="_self")return;try{var u=new URL(a.href,location.href);if(u.origin!==location.origin&&(u.protocol==="http:"||u.protocol==="https:")){a.target="_blank";var rel=(a.getAttribute("rel")||"").toLowerCase();if(rel.indexOf("noopener")===-1)rel=(rel+" noopener").trim();if(rel.indexOf("noreferrer")===-1)rel=(rel+" noreferrer").trim();a.setAttribute("rel",rel);}}catch(err){}}function scanExt(){if(window===window.top)return;try{var links=document.querySelectorAll("a[href]");for(var i=0;i<links.length;i++)markExt(links[i]);}catch(e){}}function ready(){send();scanExt();}if(document.readyState==="loading"){document.addEventListener("DOMContentLoaded",ready);}else{ready();}window.addEventListener("pageshow",send);window.addEventListener("hashchange",send);window.addEventListener("pagehide",end);window.addEventListener("message",function(e){if(e.data&&e.data.type==="stache:request-location")send();});if(window!==window.top){document.addEventListener("click",function(e){if(e.defaultPrevented||e.button!==0||e.metaKey||e.ctrlKey||e.shiftKey||e.altKey)return;var a=e.target&&e.target.closest?e.target.closest("a[href]"):null;if(!a)return;if(a.hasAttribute("download"))return;markExt(a);if(a.target&&a.target!=="_self")return;try{var u=new URL(a.href,location.href);if(u.origin===location.origin&&u.pathname===location.pathname&&u.search===location.search&&u.hash)return;if(u.origin===location.origin&&(u.pathname.indexOf("/s/")===0||u.pathname.indexOf("/share/")===0)){e.preventDefault();parent.postMessage({type:"stache:navigate",path:u.pathname,search:u.search,hash:u.hash},"*");}}catch(err){}});}})();`

type listingRow struct {
	Name    string
	Href    string
	IsDir   bool
	Meta    string
	Ext     string
	ModTime string
}

var listingTmpl = template.Must(template.New("listing").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex,nofollow">
<title>{{.Title}}</title>
{{if .Head}}{{.Head}}{{end}}
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<script>if(window!==window.top)document.documentElement.classList.add("in-frame");</script>
<style>
.in-frame .top{display:none}
:root{color-scheme:light dark;--bg:#f6f6fa;--panel:#fff;--panel2:#fbfbfe;--text:#1b1b24;--muted:#6b6b7b;--line:#e7e7ef;--accent:#5553d9;--hover:#f4f4fb}
@media (prefers-color-scheme:dark){:root{--bg:#0b0b10;--panel:#121219;--panel2:#15151d;--text:#ececf1;--muted:#9a9aa8;--line:#26262f;--accent:#9b99ff;--hover:#191923}}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--text);font-family:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;-webkit-font-smoothing:antialiased}
.top{max-width:920px;margin:0 auto;padding:20px 24px 0;display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap}
.crumbs{display:flex;align-items:center;gap:6px;flex-wrap:wrap;font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--muted)}
.crumbs a{color:var(--muted);text-decoration:none;padding:2px 6px;border-radius:6px}
.crumbs a:hover{color:var(--accent);background:var(--hover)}
.crumbs .sep{opacity:.45}
.crumbs .here{color:var(--text);padding:2px 6px}
.actions{display:flex;align-items:center;gap:8px;font-size:13px}
.actions a{color:var(--text);text-decoration:none;border:1px solid var(--line);background:var(--panel);padding:5px 10px;border-radius:7px}
.actions a:hover{border-color:var(--accent);color:var(--accent)}
main{max-width:920px;margin:18px auto 64px;padding:0 24px}
.hero{display:flex;align-items:flex-end;justify-content:space-between;gap:16px;flex-wrap:wrap;margin:4px 4px 16px}
.hero h1{margin:0;font-size:25px;letter-spacing:-.02em;font-weight:650}
.hero .sub{color:var(--muted);font-size:13px;margin-top:4px}
.badge{display:inline-flex;align-items:center;gap:6px;font-size:11.5px;border:1px solid var(--line);border-radius:999px;padding:3px 10px;color:var(--muted);background:var(--panel)}
.badge:before{content:"";width:6px;height:6px;border-radius:99px;background:var(--accent)}
.list{background:var(--panel);border:1px solid var(--line);border-radius:14px;overflow:hidden;box-shadow:0 1px 2px rgba(0,0,0,.03),0 12px 28px rgba(20,20,50,.05)}
.row{display:grid;grid-template-columns:36px minmax(0,1fr) auto auto;align-items:center;gap:12px;padding:11px 16px;border-bottom:1px solid var(--line);text-decoration:none;color:var(--text)}
.row:last-child{border-bottom:0}
.row:hover{background:var(--hover)}
.row .icon{width:22px;height:22px;display:flex;align-items:center;justify-content:center;color:var(--muted)}
.row.is-dir .icon{color:var(--accent)}
.row .name{font-size:14px;font-weight:520;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.row .name .slash{color:var(--muted);opacity:.5}
.row .ext{font:11px/1 ui-monospace,SFMono-Regular,Menlo,monospace;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);border:1px solid var(--line);border-radius:6px;padding:4px 6px;background:var(--panel2)}
.row .meta{font:12px/1.3 ui-monospace,SFMono-Regular,Menlo,monospace;color:var(--muted);text-align:right;white-space:nowrap}
.row .meta small{display:block;font-size:11px;opacity:.75;margin-top:2px}
.up .icon{color:var(--muted)}
.empty{padding:48px 24px;text-align:center;color:var(--muted)}
.empty strong{display:block;color:var(--text);font-size:15px;margin-bottom:4px}
.git-clone{display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;padding:10px 14px;margin-bottom:14px;background:var(--panel);border:1px solid var(--line);border-radius:12px;font-size:12.5px}
.git-clone code{font:12px/1.4 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;color:var(--text);overflow-x:auto;white-space:nowrap}
.git-clone span{font:11px/1 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;text-transform:uppercase;letter-spacing:.04em;color:var(--accent);border:1px solid var(--line);border-radius:999px;padding:3px 8px;background:var(--panel2)}
@media(max-width:640px){main{padding:0 14px}.top{padding:14px 14px 0}.row{grid-template-columns:28px minmax(0,1fr) auto;padding:10px 12px}.row .ext{display:none}.row .meta small{display:none}}
</style>
</head>
<body>
<div class="top">
  <nav class="crumbs">{{.Nav}}</nav>
  <div class="actions">{{.Actions}}</div>
</div>
<main>
  <div class="hero">
    <div>
      <h1>{{.BucketTitle}}</h1>
      <div class="sub">{{if .Subpath}}{{.Subpath}}{{else}}/{{end}}</div>
    </div>
    {{if .AccessLabel}}<span class="badge">{{.AccessLabel}}</span>{{end}}
  </div>
  {{if .GitCloneCmd}}
  <div class="git-clone">
    <code>{{.GitCloneCmd}}</code>
    <span>git · read-only</span>
  </div>
  {{end}}
  <div class="list" role="list">
    {{if .ParentHref}}
    <a class="row up" href="{{.ParentHref}}" role="listitem">
      <span class="icon"><svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19V5"/><path d="m5 12 7-7 7 7"/></svg></span>
      <span class="name">..</span><span></span><span class="meta"></span>
    </a>
    {{end}}
    {{range .Entries}}
    <a class="row {{if .IsDir}}is-dir{{end}}" href="{{.Href}}" role="listitem">
      <span class="icon">{{if .IsDir}}<svg viewBox="0 0 24 24" width="21" height="21" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>{{else}}<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round"><path d="M7 3h7l4 4v14H7z"/><path d="M14 3v4h4"/></svg>{{end}}</span>
      <span class="name">{{.Name}}{{if .IsDir}}<span class="slash">/</span>{{end}}</span>
      <span class="ext">{{if .Ext}}{{.Ext}}{{end}}</span>
      <span class="meta">{{.Meta}}{{if .ModTime}}<small>{{.ModTime}}</small>{{end}}</span>
    </a>
    {{else}}
    <div class="empty"><strong>This folder is empty</strong>No files have been added here yet.</div>
    {{end}}
  </div>
</main>
<script src="/_assets/location.js?listing=1"></script>
</body>
</html>
`))

var gateTmpl = template.Must(template.New("gate").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex,nofollow">
<title>{{.Title}}</title>
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<style>
:root{color-scheme:light dark;--bg:#f6f6fa;--panel:#fff;--text:#1b1b24;--muted:#6b6b7b;--line:#e7e7ef;--line2:#d9d9e6;--accent:#5553d9;--glow:rgba(85,83,217,.14);--shadow:rgba(25,25,70,.12)}
@media (prefers-color-scheme:dark){:root{--bg:#0b0b10;--panel:#14141c;--text:#ececf2;--muted:#8f90a2;--line:#242432;--line2:#2f2f40;--accent:#7c7bf7;--glow:rgba(124,123,247,.2);--shadow:rgba(0,0,0,.5)}}
*{box-sizing:border-box}
html,body{margin:0;min-height:100%;background:var(--bg);color:var(--text);font-family:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;-webkit-font-smoothing:antialiased}
body{min-height:100vh;min-height:100dvh;display:flex;align-items:center;justify-content:center;padding:28px 18px;background:radial-gradient(900px 480px at 50% -8%,var(--glow),transparent 62%),radial-gradient(600px 380px at 100% 100%,var(--glow),transparent 70%),var(--bg)}
.card{max-width:440px;width:100%;background:var(--panel);border:1px solid var(--line);border-radius:22px;padding:34px 32px 28px;text-align:center;box-shadow:0 24px 70px var(--shadow);position:relative;overflow:hidden}
.card:before{content:"";position:absolute;inset:0 0 auto;height:1px;background:linear-gradient(90deg,transparent,var(--accent),transparent);opacity:.65}
.mark{width:56px;height:56px;border-radius:17px;background:linear-gradient(145deg,var(--accent),#8f6cf7);color:#fff;display:flex;align-items:center;justify-content:center;margin:0 auto 16px;box-shadow:0 10px 28px color-mix(in srgb,var(--accent) 35%,transparent)}
.eyebrow{font:600 11px/1 ui-monospace,SFMono-Regular,Menlo,monospace;letter-spacing:.16em;text-transform:uppercase;color:var(--muted);margin-bottom:10px}
h1{font-size:24px;line-height:1.2;letter-spacing:-.03em;margin:0 0 10px;font-weight:650}
p{color:var(--muted);font-size:14.5px;line-height:1.65;margin:0 auto 22px;max-width:340px}
.actions{display:flex;align-items:center;justify-content:center;gap:9px;flex-wrap:wrap}
a.btn{display:inline-flex;align-items:center;justify-content:center;min-height:38px;text-decoration:none;padding:0 16px;border-radius:10px;font-size:14px;font-weight:560;border:1px solid var(--line2);color:var(--text);background:var(--panel)}
a.btn:hover{border-color:var(--accent);color:var(--accent);text-decoration:none}
a.btn.primary{background:var(--accent);border-color:var(--accent);color:#fff;box-shadow:0 8px 20px color-mix(in srgb,var(--accent) 28%,transparent)}
a.btn.primary:hover{filter:brightness(1.07);color:#fff}
.path{display:inline-block;max-width:100%;margin-top:20px;padding:8px 11px;border:1px solid var(--line);border-radius:10px;background:color-mix(in srgb,var(--bg) 65%,transparent);font:12px/1.5 ui-monospace,SFMono-Regular,Menlo,monospace;color:var(--muted);overflow-wrap:anywhere;text-align:left}
.foot{margin-top:16px;font-size:11.5px;color:var(--muted);opacity:.8}
@media (max-width:480px){.card{padding:28px 20px 24px;border-radius:18px}h1{font-size:21px}.actions{flex-direction:column}.actions a.btn{width:100%}}
</style>
</head>
<body>
<div class="card">
  <div class="mark"><svg viewBox="0 0 24 24" width="27" height="27" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="11" width="16" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/><path d="M12 15v2"/></svg></div>
  <div class="eyebrow">stache</div>
  <h1>{{.Title}}</h1>
  <p>{{.Message}}</p>
  <div class="actions">
    {{if .LoginHref}}<a class="btn primary" href="{{.LoginHref}}">Sign in to continue</a>{{end}}
    {{if .HomeHref}}<a class="btn" href="{{.HomeHref}}">Go to stache</a>{{end}}
  </div>
  <div class="path">{{.Exposed}}</div>
  <div class="foot">Private files, shared deliberately.</div>
</div>
</body>
</html>
`))

func (s *Server) handleLocationJS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(locationJS))
}

func (s *Server) findBucketBySegment(seg string) *buckets.Bucket {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return nil
	}
	if b := s.buckets.Get(strings.ToLower(seg)); b != nil {
		return b
	}
	for _, b := range s.buckets.List() {
		if strings.EqualFold(b.Slug, seg) || strings.EqualFold(b.Title, seg) {
			return b
		}
	}
	return nil
}

func (s *Server) handleServeShare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/s/")
	if rest == "" {
		http.NotFound(w, r)
		return
	}
	var bucketSeg, sub string
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		bucketSeg = rest[:i]
		sub = rest[i+1:]
	} else {
		// /s/<bucket> -> /s/<bucket>/
		target := "/s/" + rest + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}

	b := s.findBucketBySegment(bucketSeg)
	if b == nil {
		http.NotFound(w, r)
		return
	}
	cleanSub, err := store.CleanPath(sub, true)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	shares := b.Store.SharesForPath(cleanSub)
	id := s.authenticate(r)
	queryToken := r.URL.Query().Get("share")
	for _, cand := range shares {
		if cand.Access.Public && tokenMatchesShare(queryToken, cand) {
			s.setShareTokenCookie(w, cand.TokenValue())
		}
	}
	if id != nil && (!tokenScopeAllowsPath(id, b, cleanSub) || (id.Via == "view" && !viewScopeAllows(b, id, cleanSub))) {
		s.writeWebAccessDenied(w, r, id, b, cleanSub)
		return
	}
	sh, allowed := s.canReadAnyShare(r, b, shares, id)
	if !allowed {
		for _, cand := range shares {
			if cand.Access.Public && !s.shareTokenExempt(b, id) && !s.requestHasShareToken(r, cand) {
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

	// Explicit folder listing view.
	if r.URL.Query().Get("view") == "files" {
		if !b.Store.IsDir(cleanSub) {
			http.NotFound(w, r)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/") {
			s.redirectDirSlash(w, r)
			return
		}
		s.serveDirectoryListing(w, r, b, sh, cleanSub)
		return
	}

	// Directory: redirect to trailing slash, then render index.md/index.html if
	// present, otherwise show a directory listing.
	if b.Store.IsDir(cleanSub) {
		if !strings.HasSuffix(r.URL.Path, "/") {
			s.redirectDirSlash(w, r)
			return
		}
		if sh != nil && sh.Entry != "" && sh.Path == cleanSub {
			if entryRel, err := store.CleanPath(joinRel(cleanSub, sh.Entry), false); err == nil &&
				b.Store.Exists(entryRel) && !b.Store.IsDir(entryRel) {
				s.serveViewerFile(w, r, b, sh, entryRel)
				return
			}
		}
		for _, idx := range []string{"index.html", "index.md", "index.markdown", "README.md"} {
			rel := joinRel(cleanSub, idx)
			if b.Store.Exists(rel) && !b.Store.IsDir(rel) {
				s.serveViewerFile(w, r, b, sh, rel)
				return
			}
		}
		s.serveDirectoryListing(w, r, b, sh, cleanSub)
		return
	}

	// Exact file.
	if b.Store.Exists(cleanSub) && !b.Store.IsDir(cleanSub) {
		s.serveViewerFile(w, r, b, sh, cleanSub)
		return
	}

	// Extensionless convenience: /foo -> /foo.md or /foo.html inside a share.
	if sh != nil && cleanSub != "" {
		for _, candidate := range []string{cleanSub + ".html", cleanSub + ".md"} {
			if b.Store.Exists(candidate) && !b.Store.IsDir(candidate) {
				s.serveViewerFile(w, r, b, sh, candidate)
				return
			}
		}
	}

	// SPA fallback for app shares.
	if sh != nil && sh.Kind == "app" {
		idx := joinRel(sh.Path, "index.html")
		if b.Store.Exists(idx) && !b.Store.IsDir(idx) {
			s.serveViewerFile(w, r, b, sh, idx)
			return
		}
	}

	// Custom 404.html inside a share root.
	if sh != nil {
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
	}
	http.NotFound(w, r)
}

func (s *Server) redirectDirSlash(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Path + "/"
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	if name == "" {
		return dir
	}
	return dir + "/" + name
}

func escapeHTML(v string) string { return stdhtml.EscapeString(v) }

// viewerCtx controls how viewer links and breadcrumbs are rendered.
// When ShareCode is non-empty, all links are rooted at /share/<code>/... with
// no ?share= query parameter and no internal bucket/parent-folder leakage.
type viewerCtx struct {
	ShareCode string
	ShareRoot string
	LoggedIn  bool
}

func (c viewerCtx) isCapability() bool {
	return strings.TrimSpace(c.ShareCode) != ""
}

func (s *Server) viewerCrumbs(b *buckets.Bucket, sh *store.Share, rel string, isFile bool, token string, vctx viewerCtx) string {
	if vctx.isCapability() {
		relIn := relWithinShare(vctx.ShareRoot, rel)
		rootLabel := ""
		if sh != nil {
			rootLabel = strings.TrimSpace(sh.Title)
		}
		if rootLabel == "" {
			if vctx.ShareRoot != "" {
				rootLabel = path.Base(vctx.ShareRoot)
			} else if b.Title != "" {
				rootLabel = b.Title
			} else {
				rootLabel = "Shared"
			}
		}
		var sb strings.Builder
		if sh != nil && sh.IsFile() {
			sb.WriteString(`<span class="here">` + escapeHTML(rootLabel) + `</span>`)
			return sb.String()
		}
		var parts []string
		if relIn != "" {
			parts = strings.Split(relIn, "/")
		}
		rootHref := publicSharePathURL(vctx.ShareCode, "", true)
		if len(parts) == 0 {
			sb.WriteString(`<span class="here">` + escapeHTML(rootLabel) + `</span>`)
			return sb.String()
		}
		sb.WriteString(`<a href="` + escapeHTML(rootHref) + `">` + escapeHTML(rootLabel) + `</a>`)
		acc := ""
		for i, part := range parts {
			acc = joinRel(acc, part)
			sb.WriteString(`<span class="sep">/</span>`)
			if i == len(parts)-1 {
				sb.WriteString(`<span class="here">` + escapeHTML(part) + `</span>`)
			} else {
				sb.WriteString(`<a href="` + escapeHTML(publicSharePathURL(vctx.ShareCode, acc, true)) + `">` + escapeHTML(part) + `</a>`)
			}
		}
		return sb.String()
	}

	var parts []string
	if rel != "" {
		parts = strings.Split(rel, "/")
	}
	var sb strings.Builder
	rootLabel := b.Title
	if rootLabel == "" {
		rootLabel = b.Slug
	}
	rootHref := appendShareQuery(publicPathURL(b.Slug, ""), token)
	if len(parts) == 0 {
		sb.WriteString(`<span class="here">` + escapeHTML(rootLabel) + `</span>`)
		return sb.String()
	}
	sb.WriteString(`<a href="` + escapeHTML(rootHref) + `">` + escapeHTML(rootLabel) + `</a>`)
	acc := ""
	for i, part := range parts {
		acc = joinRel(acc, part)
		sb.WriteString(`<span class="sep">/</span>`)
		last := i == len(parts)-1
		if last {
			sb.WriteString(`<span class="here">` + escapeHTML(part) + `</span>`)
		} else {
			sb.WriteString(`<a href="` + escapeHTML(appendShareQuery(publicPathURL(b.Slug, acc), token)) + `">` + escapeHTML(part) + `</a>`)
		}
	}
	return sb.String()
}

func (s *Server) viewerActions(b *buckets.Bucket, sh *store.Share, rel string, isFile bool, token string, vctx viewerCtx) string {
	var sb strings.Builder
	if vctx.isCapability() {
		relIn := relWithinShare(vctx.ShareRoot, rel)
		if isFile {
			if sh == nil || !sh.IsFile() {
				parentIn := parentOf(relIn)
				sb.WriteString(`<a href="` + escapeHTML(publicSharePathURL(vctx.ShareCode, parentIn, true)+"?view=files") + `">Folder</a>`)
			}
			var rawHref string
			if sh != nil && sh.IsFile() {
				rawHref = publicSharePathURL(vctx.ShareCode, "", false) + "?raw=1"
			} else {
				rawHref = publicSharePathURL(vctx.ShareCode, relIn, false) + "?raw=1"
			}
			sb.WriteString(`<a href="` + escapeHTML(rawHref) + `">Raw</a>`)
		} else {
			sb.WriteString(`<a href="` + escapeHTML(publicSharePathURL(vctx.ShareCode, relIn, true)+"?view=files") + `">Files</a>`)
		}
		if vctx.LoggedIn && b != nil {
			wsHref := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/" + url.PathEscape(b.Slug)
			if enc := encodePathSegments(rel); enc != "" {
				wsHref += "/" + enc
			}
			sb.WriteString(`<a href="` + escapeHTML(wsHref) + `">Workspace</a>`)
		}
		return sb.String()
	}

	if isFile {
		if sh == nil || !sh.IsFile() {
			parent := parentOf(rel)
			if parent != "" {
				sb.WriteString(`<a href="` + escapeHTML(appendShareQuery(publicPathURL(b.Slug, parent)+"?view=files", token)) + `">Folder</a>`)
			} else {
				sb.WriteString(`<a href="` + escapeHTML(appendShareQuery(publicPathURL(b.Slug, "")+"?view=files", token)) + `">Folder</a>`)
			}
		}
		rawHref := appendShareQuery("/s/"+url.PathEscape(b.Slug)+"/"+encodePathSegments(rel)+"?raw=1", token)
		sb.WriteString(`<a href="` + escapeHTML(rawHref) + `">Raw</a>`)
	} else {
		sb.WriteString(`<a href="` + escapeHTML(appendShareQuery(publicPathURL(b.Slug, rel)+"?view=files", token)) + `">Files</a>`)
	}
	return sb.String()
}

func parentOf(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return ""
}

func serveShareLabel(sh *store.Share) string {
	if sh == nil {
		return ""
	}
	return describeAccessPublic(sh.Access)
}

func (s *Server) serveViewerFile(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, rel string) {
	s.serveViewerFileWithCtx(w, r, b, sh, rel, viewerCtx{})
}

func (s *Server) serveViewerFileWithCtx(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, rel string, vctx viewerCtx) {
	// Render markdown on the fly unless ?raw=1 is requested.
	if store.IsMarkdown(rel) && r.URL.Query().Get("raw") != "1" {
		data, err := b.Store.ReadFile(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		token := publicShareToken(sh)
		preview := resolveSharePreview(b, sh, rel, false)
		rendered, err := store.RenderMarkdownHTMLWithOptions(store.MarkdownRenderOptions{
			FallbackTitle: filepath.Base(rel),
			TitleOverride: preview.Title,
			Source:        string(data),
			NavHTML:       s.viewerCrumbs(b, sh, rel, true, token, vctx),
			ActionsHTML:   s.viewerActions(b, sh, rel, true, token, vctx),
			HeadHTML:      s.sharePreviewMetaHTML(b, sh, rel, false),
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "markdown_render_failed"})
			return
		}
		s.setDocHeaders(w, sh, "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(rendered))
		}
		return
	}

	f, info, err := b.Store.OpenFile(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if info.IsDir() {
		http.NotFound(w, r)
		return
	}

	ct := store.ContentTypeFor(info.Name())
	if isDocContentType(ct) {
		if meta := s.sharePreviewMetaHTML(b, sh, rel, false); meta != "" && r.URL.Query().Get("raw") != "1" && info.Size() <= 5<<20 {
			if data, readErr := b.Store.ReadFile(rel); readErr == nil {
				out := injectHTMLMeta(data, meta)
				s.setDocHeaders(w, sh, ct)
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusOK)
				if r.Method != http.MethodHead {
					_, _ = w.Write(out)
				}
				return
			}
		}
		s.setDocHeaders(w, sh, ct)
	} else {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) serveDirectoryListing(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, rel string) {
	s.serveDirectoryListingWithCtx(w, r, b, sh, rel, viewerCtx{})
}

func (s *Server) serveDirectoryListingWithCtx(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, sh *store.Share, rel string, vctx viewerCtx) {
	entries, err := b.Store.List(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	token := publicShareToken(sh)
	filesSuffix := ""
	if r.URL.Query().Get("view") == "files" {
		filesSuffix = "?view=files"
	}

	var base string
	if vctx.isCapability() {
		relIn := relWithinShare(vctx.ShareRoot, rel)
		base = publicSharePathURL(vctx.ShareCode, relIn, true)
	} else {
		base = publicPathURL(b.Slug, rel)
	}

	rows := make([]listingRow, 0, len(entries))
	for _, e := range entries {
		href := base + url.PathEscape(e.Name)
		row := listingRow{
			Name:    e.Name,
			Href:    href,
			IsDir:   e.Type == "dir",
			ModTime: formatViewerTime(e.ModTime),
		}
		if e.Type == "dir" {
			if vctx.isCapability() {
				row.Href = href + "/" + filesSuffix
			} else {
				row.Href = appendShareQuery(href+"/"+filesSuffix, token)
			}
			row.Meta = "Folder"
		} else {
			if vctx.isCapability() {
				row.Href = href
			} else {
				row.Href = appendShareQuery(href, token)
			}
			row.Meta = formatSize(e.Size)
			row.Ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(e.Name)), ".")
			if len(row.Ext) > 5 {
				row.Ext = row.Ext[:5]
			}
		}
		rows = append(rows, row)
	}

	var parentHref string
	if vctx.isCapability() {
		relIn := relWithinShare(vctx.ShareRoot, rel)
		if relIn != "" {
			parentIn := parentOf(relIn)
			parentHref = publicSharePathURL(vctx.ShareCode, parentIn, true) + filesSuffix
		}
	} else if rel != "" {
		parent := parentOf(rel)
		parentHref = appendShareQuery(publicPathURL(b.Slug, parent)+filesSuffix, token)
	}

	heading := b.Title
	if heading == "" {
		heading = b.Slug
	}
	subpathDisplay := apiPath(rel)
	title := heading
	if vctx.isCapability() {
		relIn := relWithinShare(vctx.ShareRoot, rel)
		if sh != nil && strings.TrimSpace(sh.Title) != "" {
			heading = strings.TrimSpace(sh.Title)
		} else if vctx.ShareRoot != "" {
			heading = path.Base(vctx.ShareRoot)
		}
		title = heading
		if relIn != "" {
			title = path.Base(relIn) + " · " + heading
		}
		subpathDisplay = apiPath(relIn)
	} else if rel != "" {
		title = path.Base(rel) + " · " + title
	}

	var gitCloneCmd string
	if vctx.isCapability() && gitrepo.Available() {
		dirFS := b.Path
		if rel != "" {
			dirFS = filepath.Join(b.Path, filepath.FromSlash(rel))
		}
		if gitrepo.IsRepoDir(dirFS) {
			relIn := relWithinShare(vctx.ShareRoot, rel)
			cloneURL := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/share/" + url.PathEscape(vctx.ShareCode)
			if relIn != "" {
				cloneURL += "/" + encodePathSegments(relIn)
			}
			cloneURL += ".git"
			gitCloneCmd = "git clone " + cloneURL
		}
	}

	var buf bytes.Buffer
	_ = listingTmpl.Execute(&buf, struct {
		Title       string
		Head        template.HTML
		BucketTitle string
		Subpath     string
		Nav         template.HTML
		Actions     template.HTML
		ParentHref  string
		Entries     []listingRow
		AccessLabel string
		GitCloneCmd string
	}{
		Title:       title,
		Head:        template.HTML(s.sharePreviewMetaHTML(b, sh, rel, true)), //nolint:gosec // escaped by helper
		BucketTitle: heading,
		Subpath:     subpathDisplay,
		Nav:         template.HTML(s.viewerCrumbs(b, sh, rel, false, token, vctx)),  //nolint:gosec // escaped
		Actions:     template.HTML(s.viewerActions(b, sh, rel, false, token, vctx)), //nolint:gosec // escaped
		ParentHref:  parentHref,
		Entries:     rows,
		AccessLabel: serveShareLabel(sh),
		GitCloneCmd: gitCloneCmd,
	})

	s.setDocHeaders(w, sh, "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

func formatViewerTime(raw string) string {
	if raw == "" {
		return ""
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return ""
	}
	return t.Local().Format("Jan 2, 2006 15:04")
}

func (s *Server) setDocHeaders(w http.ResponseWriter, sh *store.Share, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	ancestor := "'self'"
	if s.cfg.SeparateContentHost() {
		ancestor = s.cfg.PublicOrigin
	}
	cspCfg := store.CSP{Mode: "artifact"}
	if sh != nil {
		cspCfg = sh.CSP
	}
	if csp := cspFor(cspCfg, ancestor); csp != "" {
		w.Header().Set("Content-Security-Policy", csp)
	}
}

func (s *Server) writeWebAccessDenied(w http.ResponseWriter, r *http.Request, id *Identity, b *buckets.Bucket, rel string) {
	if id != nil {
		s.writeWebGate(
			w, r, id, b, rel, http.StatusForbidden,
			"You don't have access to this page",
			"Your account is signed in, but it doesn't match this page's access rules. Ask a workspace admin for access, or switch accounts.",
		)
		return
	}
	s.writeWebGate(
		w, r, id, b, rel, http.StatusUnauthorized,
		"Sign in to view this page",
		"This page is private. Sign in with an account that has access to view it.",
	)
}

func (s *Server) writeWebGate(w http.ResponseWriter, r *http.Request, id *Identity, b *buckets.Bucket, rel string, status int, title, message string) {
	loginHref := ""
	if id == nil && s.loginConfigured() {
		next := r.URL.RequestURI()
		loginHref = s.cfg.PublicOrigin + "/auth/login?next=" + url.QueryEscape(next)
	}
	homeHref := strings.TrimRight(s.cfg.PublicOrigin, "/") + "/"
	if homeHref == "/" {
		homeHref = "/"
	}
	exposed := r.URL.Path
	if b != nil {
		exposed = "/s/" + b.Slug + "/"
		if rel != "" {
			exposed += rel
		}
	}
	var buf bytes.Buffer
	_ = gateTmpl.Execute(&buf, map[string]any{
		"Title":     title,
		"Message":   message,
		"LoginHref": loginHref,
		"HomeHref":  homeHref,
		"Exposed":   exposed,
	})
	s.setDocHeaders(w, nil, "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

func (s *Server) loginConfigured() bool {
	if s.auth == nil {
		return s.cfg.DevMode || s.cfg.AuthBrokerURL != "" || (s.cfg.GoogleClientID != "" && s.cfg.GoogleClientSecret != "")
	}
	return s.cfg.DevMode || s.cfg.AuthBrokerURL != "" || (s.cfg.GoogleClientID != "" && s.cfg.GoogleClientSecret != "")
}

func isDocContentType(ct string) bool {
	return strings.HasPrefix(ct, "text/html") ||
		ct == "image/svg+xml" ||
		strings.HasPrefix(ct, "application/xhtml+xml")
}

func encodePathSegments(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func formatSize(size int64) string {
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	if size < 1024*1024 {
		return fmt.Sprintf("%.1f KiB", float64(size)/1024)
	}
	return fmt.Sprintf("%.1f MiB", float64(size)/(1024*1024))
}
