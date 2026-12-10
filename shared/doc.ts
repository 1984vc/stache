export interface TocEntry {
  level: 2 | 3;
  id: string;
  text: string;
}

export interface DocPageLink {
  path: string;
  title: string;
}

export interface DocRenderOptions {
  stash: string;
  siteTitle: string;
  description: string;
  pageTitle: string;
  content: string;
  toc: TocEntry[];
  pages: DocPageLink[];
  currentPath: string;
  builtAt: string;
  commit: string | null;
}

export function escapeHtml(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function pageHref(stash: string, path: string): string {
  const base = `/s/${encodeURIComponent(stash)}/`;
  return path === "index.html" ? base : base + path.split("/").map(encodeURIComponent).join("/");
}

const CSS = `
:root{
  color-scheme:light dark;
  --bg:#fbfbfd; --panel:#ffffff; --text:#17171c; --muted:#63636f; --line:#e7e7ec;
  --accent:#4f46e5; --accent-soft:rgba(79,70,229,.08); --code:#f4f4f7; --code-line:#e4e4ea;
  --sans:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,"Liberation Mono",monospace;
  --max:74ch;
}
@media (prefers-color-scheme:dark){
  :root{
    --bg:#0a0a0d; --panel:#101014; --text:#e9e9ee; --muted:#9696a3; --line:#24242b;
    --accent:#8b8af9; --accent-soft:rgba(139,138,249,.12); --code:#14141a; --code-line:#26262f;
  }
}
*{box-sizing:border-box}
html{-webkit-text-size-adjust:100%}
body{margin:0;background:var(--bg);color:var(--text);font-family:var(--sans);line-height:1.65;-webkit-font-smoothing:antialiased}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline;text-underline-offset:3px}
.top{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:14px 28px;border-bottom:1px solid var(--line);font-size:12.5px;color:var(--muted)}
.top .back{color:var(--muted);font-weight:500}
.top .crumb{font-family:var(--mono);font-size:11.5px;opacity:.75}
.shell{display:grid;grid-template-columns:220px minmax(0,1fr);gap:52px;max-width:1180px;margin:0 auto;padding:36px 28px 96px}
.side{position:sticky;top:28px;align-self:start;max-height:calc(100vh - 56px);overflow:auto}
.site{font-weight:650;letter-spacing:-.02em;font-size:14px;line-height:1.35;margin-bottom:4px}
.site a{color:var(--text)}
.side .desc{color:var(--muted);font-size:12px;line-height:1.5;margin:6px 0 20px}
.pages{list-style:none;margin:0;padding:0;border-left:1px solid var(--line)}
.pages li{margin:0}
.pages a{display:block;padding:5px 0 5px 12px;margin-left:-1px;border-left:1px solid transparent;color:var(--muted);font-size:13px;line-height:1.4}
.pages a:hover{color:var(--text);text-decoration:none}
.pages a[aria-current=page]{color:var(--text);border-left-color:var(--accent);font-weight:550}
main{min-width:0}
.prose{max-width:var(--max)}
.prose>:first-child{margin-top:0}
.prose h1{font-size:2.05rem;line-height:1.15;letter-spacing:-.035em;margin:0 0 1rem}
.prose h2{font-size:1.35rem;letter-spacing:-.02em;margin:2.4rem 0 .8rem;padding-top:1.4rem;border-top:1px solid var(--line)}
.prose h3{font-size:1.08rem;letter-spacing:-.01em;margin:1.8rem 0 .6rem}
.prose h4{font-size:.95rem;margin:1.4rem 0 .5rem;text-transform:uppercase;letter-spacing:.06em;color:var(--muted)}
.prose p,.prose li{font-size:1rem}
.prose p{margin:0 0 1.05rem}
.prose ul,.prose ol{margin:0 0 1.05rem;padding-left:1.35rem}
.prose li{margin:.25rem 0}
.prose li>p{margin:.25rem 0}
.prose blockquote{margin:1.4rem 0;padding:.2rem 0 .2rem 1rem;border-left:3px solid var(--accent);color:var(--muted)}
.prose blockquote p:last-child{margin-bottom:0}
.prose hr{border:0;border-top:1px solid var(--line);margin:2.4rem 0}
.prose img{max-width:100%;height:auto;border-radius:10px;border:1px solid var(--line)}
.prose a.anchor{color:var(--muted);opacity:0;margin-left:.35rem;font-weight:400;text-decoration:none}
.prose h2:hover a.anchor,.prose h3:hover a.anchor{opacity:.6}
.prose code{font-family:var(--mono);font-size:.87em;background:var(--code);border:1px solid var(--code-line);border-radius:5px;padding:.12em .38em}
.prose pre{margin:0 0 1.3rem;padding:15px 17px;border:1px solid var(--code-line);border-radius:11px;overflow:auto;font-size:13px;line-height:1.6}
.prose pre code{background:none;border:0;padding:0;font-size:inherit}
.prose pre.shiki{background:var(--code)!important}
.prose .shiki span{color:var(--shiki-light)}
@media (prefers-color-scheme:dark){.prose .shiki span{color:var(--shiki-dark)}}
.prose .table-wrap{overflow-x:auto;margin:0 0 1.3rem}
.prose table{border-collapse:collapse;width:100%;font-size:13.5px}
.prose th,.prose td{border:1px solid var(--line);padding:8px 11px;text-align:left;vertical-align:top}
.prose th{background:var(--accent-soft);font-weight:600}
.prose .task-list-item{list-style:none;margin-left:-1.1rem}
.prose .task-list-item input{margin-right:.5rem}
.prose .footnotes{margin-top:3rem;padding-top:1.4rem;border-top:1px solid var(--line);font-size:13.5px;color:var(--muted)}
.prose .footnotes hr{display:none}
.doc-foot{margin-top:4rem;padding-top:1.2rem;border-top:1px solid var(--line);color:var(--muted);font-size:12px;display:flex;gap:10px;flex-wrap:wrap}
.doc-foot .sep{opacity:.4}
.toc{position:sticky;top:28px;align-self:start;font-size:12.5px;max-height:calc(100vh - 56px);overflow:auto;display:none}
.toc-label{text-transform:uppercase;letter-spacing:.08em;font-size:10.5px;color:var(--muted);margin-bottom:10px}
.toc ul{list-style:none;margin:0;padding:0;border-left:1px solid var(--line)}
.toc li a{display:block;padding:4px 0 4px 11px;margin-left:-1px;border-left:1px solid transparent;color:var(--muted);line-height:1.4}
.toc li a:hover{color:var(--text);text-decoration:none}
.toc li.lvl-3 a{padding-left:22px;font-size:12px;opacity:.85}
.mobile-nav{display:none;margin-bottom:24px;border:1px solid var(--line);border-radius:10px;padding:10px 14px}
.mobile-nav summary{cursor:pointer;color:var(--muted);font-size:13px}
.mobile-nav ul{list-style:none;margin:10px 0 0;padding:0;font-size:13px}
.mobile-nav li{margin:6px 0}
@media (min-width:1240px){
  .toc{display:block}
  /* .side, main and .toc each need a track, or the TOC wraps under the prose. */
  .shell.with-toc{grid-template-columns:220px minmax(0,1fr) 200px;gap:44px;max-width:1320px}
}
@media (max-width:900px){
  .shell{grid-template-columns:1fr;gap:0;padding:24px 20px 72px}
  .side{display:none}
  .mobile-nav{display:block}
  .top{padding:12px 20px}
  .prose h1{font-size:1.7rem}
}
@media print{
  :root{--bg:#fff;--text:#000;--muted:#444;--line:#ccc}
  .top,.side,.toc,.mobile-nav{display:none!important}
  .shell{display:block;max-width:none;padding:0}
  .prose{max-width:none}
  a{color:#000;text-decoration:underline}
  pre{white-space:pre-wrap}
}
`;

function tocHtml(toc: TocEntry[]): string {
  if (!toc.length) return "";
  return `<ul>${toc
    .map(
      (entry) =>
        `<li class="lvl-${entry.level}"><a href="#${escapeHtml(entry.id)}">${escapeHtml(entry.text)}</a></li>`,
    )
    .join("")}</ul>`;
}

function pagesHtml(pages: DocPageLink[], stash: string, current: string): string {
  return pages
    .map((page) => {
      const currentAttr = page.path === current ? ' aria-current="page"' : "";
      return `<li><a href="${escapeHtml(pageHref(stash, page.path))}"${currentAttr}>${escapeHtml(page.title)}</a></li>`;
    })
    .join("");
}

export function renderDocHtml(options: DocRenderOptions): string {
  const {
    stash,
    siteTitle,
    description,
    pageTitle,
    content,
    toc,
    pages,
    currentPath,
    builtAt,
    commit,
  } = options;

  const title = pageTitle && pageTitle !== siteTitle ? `${pageTitle} · ${siteTitle}` : siteTitle;
  const nav = pagesHtml(pages, stash, currentPath);
  const commitBit = commit ? `<span class="sep">·</span><span>${escapeHtml(commit.slice(0, 7))}</span>` : "";

  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>${escapeHtml(title)}</title>
<meta name="description" content="${escapeHtml(description)}">
<style>${CSS}</style>
</head>
<body>
<div class="top">
  <a class="back" href="/">← all stashes</a>
  <span class="crumb">/s/${escapeHtml(stash)}/</span>
</div>
<div class="shell${toc.length ? " with-toc" : ""}">
  <aside class="side">
    <div class="site"><a href="${escapeHtml(pageHref(stash, "index.html"))}">${escapeHtml(siteTitle)}</a></div>
    ${description ? `<div class="desc">${escapeHtml(description)}</div>` : ""}
    <ul class="pages">${nav}</ul>
  </aside>
  <main>
    <details class="mobile-nav"><summary>Pages</summary><ul>${nav}</ul></details>
    <article class="prose">${content}</article>
    <footer class="doc-foot"><span>Built ${escapeHtml(builtAt.slice(0, 10))}</span>${commitBit}</footer>
  </main>
  ${toc.length ? `<aside class="toc"><div class="toc-label">On this page</div>${tocHtml(toc)}</aside>` : ""}
</div>
</body>
</html>`;
}
