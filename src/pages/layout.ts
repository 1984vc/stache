import { escapeHtml } from "../http";
import type { Identity } from "../../shared/types";

export const PAGE_STYLE = `
:root{
  color-scheme: dark;
  --bg:#08080b; --panel:#101015; --panel-2:#15151c; --line:#26262f;
  --text:#ececf1; --muted:#9a9aa8; --accent:#7c7bf7; --accent-soft:rgba(124,123,247,.14);
  --ok:#4ade80; --warn:#fbbf24;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
  --sans:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:var(--bg);color:var(--text);font-family:var(--sans);-webkit-font-smoothing:antialiased}
body{min-height:100vh;display:flex;flex-direction:column}
a{color:inherit}
.bar{display:flex;align-items:center;justify-content:space-between;gap:16px;padding:18px 28px;border-bottom:1px solid var(--line);background:rgba(8,8,11,.9);position:sticky;top:0;backdrop-filter:blur(8px);z-index:10}
.brand{display:flex;align-items:center;gap:10px;font-weight:650;letter-spacing:-.02em;text-decoration:none;font-size:15px}
.brand .dot{width:9px;height:9px;border-radius:3px;background:var(--accent);box-shadow:0 0 18px var(--accent)}
nav{display:flex;align-items:center;gap:18px;font-size:13px;color:var(--muted)}
nav a{text-decoration:none;color:var(--muted)}
nav a:hover{color:var(--text)}
.who{max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;color:var(--text)}
main{width:100%;max-width:1080px;margin:0 auto;padding:44px 28px 96px;flex:1}
main[data-embedded]{padding:28px 24px 64px}
h1{font-size:30px;letter-spacing:-.03em;margin:0 0 10px}
.lede{color:var(--muted);margin:0 0 28px;max-width:64ch;line-height:1.55}
.agent-hint{margin:-14px 0 28px;color:#71717f;font-size:12.5px}
.agent-hint a{color:var(--muted)}
.toolbar{display:flex;gap:12px;align-items:center;margin-bottom:24px}
input[type=search],input[type=text]{background:var(--panel);border:1px solid var(--line);color:var(--text);border-radius:9px;padding:10px 13px;font:inherit;font-size:14px;min-width:260px;outline:none}
input[type=search]:focus,input[type=text]:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.btn{display:inline-flex;align-items:center;gap:8px;background:var(--accent);color:#fff;border:0;border-radius:9px;padding:9px 14px;font:inherit;font-size:13px;font-weight:600;text-decoration:none;cursor:pointer}
.btn:hover{filter:brightness(1.08)}
.btn.ghost{background:transparent;border:1px solid var(--line);color:var(--text)}
.btn.danger{background:transparent;border:1px solid #4a2226;color:#f08a8a}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(300px,100%),1fr));gap:14px}
.grid[hidden]{display:none}
.card{position:relative;display:flex;flex-direction:column;gap:10px;padding:18px;border:1px solid var(--line);border-radius:13px;background:linear-gradient(180deg,var(--panel),#0d0d12);text-decoration:none;transition:border-color .15s,transform .15s}
.card:hover{border-color:#3a3a49;transform:translateY(-1px)}
.card[hidden]{display:none}
.card a{color:inherit;text-decoration:none}
.card-link::after{content:"";position:absolute;inset:0;border-radius:13px}
.card-link:focus-visible::after{outline:2px solid var(--accent);outline-offset:2px}
.card-top{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;flex-wrap:wrap}
.card h2{font-size:16px;margin:0;letter-spacing:-.01em;line-height:1.3}
.card p{margin:0;color:var(--muted);font-size:13px;line-height:1.5;flex:1}
.badges{display:flex;gap:6px;flex-wrap:wrap}
.badge{font-size:10.5px;letter-spacing:.06em;text-transform:uppercase;color:var(--muted);border:1px solid var(--line);border-radius:999px;padding:3px 8px;white-space:nowrap}
.badge.public{color:var(--ok);border-color:#1d3b2a}
.badge.private{color:var(--warn);border-color:#3d3320}
.meta{display:flex;gap:8px;align-items:center;color:#71717f;font-size:11.5px}
.sep{width:3px;height:3px;border-radius:50%;background:#3a3a45}
.empty{border:1px dashed var(--line);border-radius:13px;padding:36px;text-align:center;color:var(--muted)}
.empty code{font-family:var(--mono);font-size:12.5px;color:var(--text);background:var(--panel-2);padding:2px 6px;border-radius:5px}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:13px;padding:20px;margin-bottom:18px}
.panel[hidden]{display:none}
.panel h2{font-size:14px;margin:0 0 8px}
.panel p{margin:0;color:var(--muted);font-size:13px;line-height:1.55}
.notice{border:1px solid #2f2a55;background:#141226;border-radius:12px;padding:16px 18px;margin-bottom:22px}
.notice h2{margin:0 0 6px;font-size:14px}
.notice p{margin:0 0 12px;color:var(--muted);font-size:13px}
code,pre{font-family:var(--mono)}
.token{display:flex;gap:8px;align-items:center;background:#0b0b10;border:1px solid var(--line);border-radius:8px;padding:10px 12px;font-family:var(--mono);font-size:12.5px;word-break:break-all}
table{width:100%;border-collapse:collapse;font-size:13px}
th,td{text-align:left;padding:10px 8px;border-bottom:1px solid var(--line);vertical-align:middle}
th{color:var(--muted);font-weight:500;font-size:11.5px;text-transform:uppercase;letter-spacing:.05em}
td.mono{font-family:var(--mono);font-size:12px;color:var(--muted)}
.row{display:flex;gap:10px;align-items:flex-end;flex-wrap:wrap}
label{display:block;font-size:12px;color:var(--muted);margin-bottom:6px}
footer{border-top:1px solid var(--line);padding:18px 28px;color:#5f5f6c;font-size:12px;display:flex;justify-content:space-between;gap:16px;max-width:1080px;margin:0 auto;width:100%}
.err-status{font-family:var(--mono);font-size:13px;color:var(--accent);letter-spacing:.12em;text-transform:uppercase;margin-bottom:10px}
.crumbs{display:flex;align-items:center;gap:4px;flex-wrap:wrap;color:var(--muted);font-size:12.5px;margin-bottom:12px}
.crumbs a{color:var(--muted);text-decoration:none}
.crumbs a:hover{color:var(--text)}
.folder{color:var(--text);text-decoration:none;font-weight:550}
.folder:hover{text-decoration:underline;text-underline-offset:2px}
.status{font-size:12.5px;color:var(--muted);min-height:18px}
.status.err{color:#f08a8a}
.status.ok{color:var(--ok)}
dialog{background:var(--panel);color:var(--text);border:1px solid var(--line);border-radius:14px;padding:0;width:min(460px,calc(100vw - 32px));box-shadow:0 24px 64px rgba(0,0,0,.6)}
dialog::backdrop{background:rgba(4,4,8,.68);backdrop-filter:blur(4px)}
.modal-head{display:flex;align-items:center;justify-content:space-between;padding:16px 20px;border-bottom:1px solid var(--line)}
.modal-head h2{margin:0;font-size:15px;font-weight:600}
.modal-body{padding:18px 20px;display:flex;flex-direction:column;gap:14px}
.modal-foot{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:14px 20px;border-top:1px solid var(--line)}
.field label{display:block;font-size:12px;color:var(--muted);margin-bottom:6px}
.field input[type=text]{width:100%;min-width:0;background:#0b0b10;border:1px solid var(--line);color:var(--text);border-radius:8px;padding:8px 10px;font-family:var(--mono);font-size:12.5px;outline:none}
.field input[type=text]:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.spaces{display:flex;gap:8px;flex-wrap:wrap;margin-bottom:18px}
.space-chip{display:inline-flex;align-items:center;gap:7px;border:1px solid var(--line);border-radius:999px;padding:6px 12px;font-size:12.5px;color:var(--muted);text-decoration:none;background:var(--panel)}
.space-chip:hover{color:var(--text);border-color:#3c3c4c}
.space-chip.active{color:var(--text);border-color:var(--accent);background:var(--accent-soft)}
.space-chip .count{font-size:11px;color:var(--muted);font-variant-numeric:tabular-nums}
.space-group{margin-bottom:26px}
.space-heading{display:flex;align-items:baseline;gap:8px;font-size:14px;letter-spacing:.01em;margin:0 0 10px;color:var(--text)}
.space-heading a{color:inherit;text-decoration:none}
.space-heading a:hover{text-decoration:underline;text-underline-offset:3px}
.space-heading span{font-size:11.5px;color:var(--muted);font-weight:400}
.badge.space-badge{position:relative;z-index:1;text-decoration:none;color:var(--accent);border-color:#34346a}
.badge.space-badge:hover{color:#fff;border-color:var(--accent)}
details.panel summary{cursor:pointer;font-size:13px;font-weight:600;color:var(--text);list-style:none}
details.panel summary::-webkit-details-marker{display:none}
details.panel summary::before{content:"▸ ";color:var(--muted)}
details.panel[open] summary::before{content:"▾ "}
details.panel[open] summary{margin-bottom:14px}
td .mono{font-size:11px}
input[type=checkbox]{accent-color:var(--accent)}
.search-form{flex-wrap:wrap}
.search-form input[type=search]{flex:1;min-width:280px}
.search-form select{background:var(--panel);border:1px solid var(--line);color:var(--text);border-radius:9px;padding:10px 12px;font:inherit;font-size:13px;outline:none}
.search-form select:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.hits{display:flex;flex-direction:column;gap:12px}
.hit h2{font-size:15px}
.hit p{max-height:4.6em;overflow:hidden}
@media (max-width:640px){
  main{padding:26px 16px 64px}
  .bar{padding:14px 16px}
  nav{gap:12px}
  .who{display:none}
  h1{font-size:26px}
  .lede{font-size:14.5px}
  .toolbar{flex-wrap:wrap;gap:10px}
  .toolbar .btn{flex:1 1 auto;justify-content:center}
  .toolbar input[type=search]{flex:1 1 100%;min-width:0;order:1}
  input[type=text]{min-width:0}
  .panel{padding:16px;overflow-x:auto}
  details.panel>table{min-width:560px}
  [data-space-create] .field{flex:1 1 100%}
  [data-space-create] button{width:100%}
  .card{padding:16px}
  .card p{font-size:13.5px}
  .meta{flex-wrap:wrap}
  footer{padding:16px;flex-direction:column;gap:4px}
}
`;

export interface PageOptions {
  title: string;
  body: string;
  session: Identity | null;
  wide?: boolean;
  /**
   * Render the shared site header and footer. Documents shown inside the
   * frame shell turn this off: the shell already has the bar, and a second
   * "stache / api / tokens / sign out" row under it is just noise.
   */
  chrome?: boolean;
}

export function page({
  title,
  body,
  session,
  wide = false,
  chrome = true,
}: PageOptions): string {
  const nav = session
    ? `<a href="/api/stashes">api</a>
       <a href="/settings/tokens">tokens</a>
       <span class="who" title="${escapeHtml(session.email)}">${escapeHtml(session.email)}</span>
       <a href="/auth/logout">sign out</a>`
    : `<a href="/api/stashes">api</a>
       <a class="btn" href="/auth/login">Sign in</a>`;

  const header = chrome
    ? `<header class="bar">
  <a class="brand" href="/"><span class="dot"></span>stache</a>
  <nav>${nav}</nav>
</header>
`
    : "";
  const footer = chrome
    ? `
<footer><span>stache</span><span>artifacts, docs and decks</span></footer>`
    : "";

  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>${escapeHtml(title)}</title>
<link rel="alternate" type="text/markdown" href="/llms.txt" title="stache agent guide">
<style>${PAGE_STYLE}</style>
<script src="/assets/app.js" defer></script>
</head>
<body>
${header}<main${wide ? ' style="max-width:1320px"' : ""}${chrome ? "" : " data-embedded"}>${body}</main>${footer}
</body>
</html>`;
}

export const PAGE_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; " +
  "script-src 'self'; connect-src 'self'; form-action 'self'; " +
  "base-uri 'none'; frame-ancestors 'none'";
