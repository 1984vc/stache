import { escapeHtml, html } from "../http";
import { describeAccess } from "../../shared/permissions";
import type { Identity, Space, StashManifest } from "../../shared/types";
import { EDITOR_HASH } from "../generated/editor-assets";

export interface FrameOptions {
  manifest: StashManifest;
  space?: Space;
  session: Identity | null;
  admin: boolean;
  iframeSrc: string;
  frameOrigin: string;
  directUrl: string;
  canonicalUrl: string;
  /** The iframe opens on the generated folder view, not a document. */
  listing?: boolean;
}

const FRAME_STYLE = `
:root{
  color-scheme:dark;
  --bg:#08080b; --panel:#101015; --panel-2:#16161f; --line:#26262f;
  --text:#ececf1; --muted:#9a9aa8; --accent:#7c7bf7; --accent-soft:rgba(124,123,247,.16);
  --ok:#4ade80; --warn:#fbbf24; --err:#f08a8a;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;
  --sans:ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;
}
*{box-sizing:border-box}
html,body{margin:0;padding:0;height:100%;background:var(--bg);color:var(--text);font-family:var(--sans);-webkit-font-smoothing:antialiased;overflow:hidden}
body{display:flex;flex-direction:column}
.bar{display:flex;align-items:center;justify-content:space-between;gap:12px;height:46px;padding:0 16px;border-bottom:1px solid var(--line);background:var(--panel);flex:0 0 auto}
.left,.right{display:flex;align-items:center;gap:10px;min-width:0}
.brand{display:inline-flex;align-items:center;gap:7px;color:var(--muted);text-decoration:none;font-size:13px;font-weight:600;white-space:nowrap}
.brand:hover{color:var(--text)}
.dot{width:8px;height:8px;border-radius:2.5px;background:var(--accent)}
.sep{color:#3c3c48;user-select:none}
.title{font-size:13.5px;font-weight:600;color:var(--text);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:34vw}
.title-button{border:0;background:transparent;padding:0 2px;margin:0;font:inherit;color:var(--text);cursor:pointer;border-radius:5px}
.title-button:hover{text-decoration:underline;text-underline-offset:2px;text-decoration-color:#4a4a5a}
.badge{font-size:11px;color:var(--muted);border:1px solid var(--line);border-radius:999px;padding:2px 9px;white-space:nowrap;max-width:220px;overflow:hidden;text-overflow:ellipsis}
.badge.public{color:var(--ok);border-color:#1d3b2a}
.badge.private{color:var(--warn);border-color:#3d3320}
.badge.folder-badge{text-decoration:none;color:var(--muted)}
.badge.folder-badge:hover{color:var(--text);border-color:#3c3c4c}
.btn{display:inline-flex;align-items:center;gap:6px;background:transparent;border:1px solid var(--line);color:var(--text);border-radius:7px;padding:5px 10px;font:inherit;font-size:12.5px;font-weight:500;text-decoration:none;cursor:pointer;white-space:nowrap}
.btn[hidden]{display:none}
.btn:hover{border-color:#3c3c4c;background:var(--panel-2)}
.btn.primary{background:var(--accent);border-color:var(--accent);color:#fff}
.btn.primary:hover{filter:brightness(1.08);background:var(--accent)}
.btn.danger{border-color:#4a2226;color:var(--err)}
.btn.danger:hover{background:#241114;border-color:#743139}
.btn.danger.solid{background:#b91c1c;border-color:#b91c1c;color:#fff}
.btn.danger.solid:hover{filter:brightness(1.1);background:#b91c1c}
.menu{position:relative}
.menu>summary{list-style:none}
.menu>summary::-webkit-details-marker{display:none}
.account-email{display:inline-block;max-width:150px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;vertical-align:middle}
.menu-list{position:absolute;right:0;top:calc(100% + 6px);min-width:210px;background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:5px;box-shadow:0 16px 40px rgba(0,0,0,.55);z-index:30;display:flex;flex-direction:column;gap:2px}
.menu-item{display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;text-align:left;background:transparent;border:0;color:var(--text);border-radius:7px;padding:7px 10px;font:inherit;font-size:12.5px;cursor:pointer;text-decoration:none}
.menu-item:hover{background:var(--panel-2)}
.menu-item small{color:var(--muted);font-size:11px}
.menu-sep{height:1px;background:var(--line);margin:4px 6px}
iframe.stage{flex:1 1 auto;width:100%;height:100%;border:0;background:#fff}
iframe.stage[hidden],.stache-editor-stage[hidden]{display:none}
.stache-editor-stage{flex:1 1 auto;min-height:0;display:flex;flex-direction:column}
.edit-status{font-size:12px;color:var(--muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;max-width:26vw}
.edit-status.err{color:var(--err)}
.edit-status.ok{color:var(--ok)}
dialog{background:var(--panel);color:var(--text);border:1px solid var(--line);border-radius:14px;padding:0;width:min(460px,calc(100vw - 32px));box-shadow:0 24px 64px rgba(0,0,0,.6)}
dialog::backdrop{background:rgba(4,4,8,.68);backdrop-filter:blur(4px)}
.modal-head{display:flex;align-items:center;justify-content:space-between;padding:16px 20px;border-bottom:1px solid var(--line)}
.modal-head h2{margin:0;font-size:15px;font-weight:600}
.modal-body{padding:18px 20px;display:flex;flex-direction:column;gap:14px}
.modal-foot{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:14px 20px;border-top:1px solid var(--line)}
.check{display:flex;align-items:flex-start;gap:10px;cursor:pointer;font-size:13.5px}
.check input{margin-top:3px;accent-color:var(--accent)}
.check span{color:var(--muted);display:block;font-size:12px;margin-top:2px}
.field label{display:block;font-size:12px;color:var(--muted);margin-bottom:6px}
.field input[type=text],.field textarea{width:100%;background:#0b0b10;border:1px solid var(--line);color:var(--text);border-radius:8px;padding:8px 10px;font-family:var(--mono);font-size:12.5px;outline:none}
.field input[type=text]:focus,.field textarea:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.field textarea{min-height:66px;resize:vertical}
.status{font-size:12.5px;color:var(--muted);min-height:18px}
.status.err{color:var(--err)}
.status.ok{color:var(--ok)}
.drawer{position:fixed;top:46px;right:0;bottom:0;width:min(360px,100vw);display:flex;flex-direction:column;background:var(--panel);border-left:1px solid var(--line);box-shadow:-18px 0 48px rgba(0,0,0,.4);z-index:25}
.drawer[hidden]{display:none}
.drawer-head{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:12px 14px;border-bottom:1px solid var(--line)}
.drawer-head h2{margin:0;font-size:13.5px;font-weight:600}
.drawer-body{flex:1 1 auto;overflow:auto;padding:12px 14px;display:flex;flex-direction:column;gap:10px}
.drawer-empty{margin:0;color:var(--muted);font-size:12.5px}
.comment{border:1px solid var(--line);border-radius:9px;padding:9px 10px;background:var(--panel-2);display:flex;flex-direction:column;gap:6px}
.comment.resolved{opacity:.62}
.comment-head{display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:11.5px;color:var(--muted)}
.comment-author{color:var(--text);font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.comment-file{font-family:var(--mono);font-size:10.5px;border:1px solid var(--line);border-radius:999px;padding:1px 7px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:190px}
.comment-body{margin:0;font-size:12.5px;line-height:1.45;white-space:pre-wrap;overflow-wrap:anywhere}
.comment-actions{display:flex;gap:6px;justify-content:flex-end}
.comment-actions .btn{padding:2px 8px;font-size:11.5px}
.drawer-form{flex:0 0 auto;border-top:1px solid var(--line);padding:10px 14px 12px;display:flex;flex-direction:column;gap:8px}
.drawer-form textarea{width:100%;min-height:64px;max-height:180px;resize:vertical;background:#0b0b10;border:1px solid var(--line);color:var(--text);border-radius:8px;padding:8px 10px;font:inherit;font-size:12.5px;outline:none}
.drawer-form textarea:focus{border-color:var(--accent);box-shadow:0 0 0 3px var(--accent-soft)}
.drawer-form-foot{display:flex;align-items:center;justify-content:space-between;gap:10px}
.history-list{display:flex;flex-direction:column;gap:8px;max-height:52vh;overflow:auto}
.history-item{border:1px solid var(--line);border-radius:9px;padding:9px 10px;background:var(--panel-2);display:flex;flex-direction:column;gap:4px}
.history-item .top{display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:12px}
.history-meta{color:var(--muted);font-size:11.5px;overflow-wrap:anywhere}
.history-item .btn{padding:2px 8px;font-size:11.5px}
@keyframes drawer-in{from{transform:translateX(12px);opacity:0}to{transform:none;opacity:1}}
.drawer:not([hidden]){animation:drawer-in .16s ease-out}
@media (max-width:640px){
  .bar{height:auto;min-height:46px;flex-wrap:wrap;gap:8px;padding:8px 12px}
  .left{flex:1 1 100%;min-width:0}
  .right{flex:1 1 100%;flex-wrap:wrap;justify-content:flex-end;gap:6px;min-width:0}
  .title{max-width:none}
  .badge{display:none}
  .btn{padding:4px 8px;font-size:12px}
  .account-email{max-width:110px}
  .drawer{top:0}
}
`;

export function renderStashFrame(options: FrameOptions): Response {
  const { manifest, space, admin, iframeSrc, frameOrigin, directUrl, canonicalUrl } = options;
  // Edit, History and Files only make sense on a document. On the folder
  // view they are hidden (also by the client when the iframe navigates).
  const listing = Boolean(options.listing);
  const summary = describeAccess(manifest.access);
  const visibilityClass = manifest.access.public ? "public" : "private";
  const title = manifest.title || manifest.name;
  const folder = manifest.folder ?? "";
  const spaceHref = space ? `/?space=${encodeURIComponent(space.id)}` : "/";
  const folderHref = space
    ? `/?space=${encodeURIComponent(space.id)}${folder ? `&folder=${encodeURIComponent(folder)}` : ""}`
    : `/?${folder ? `folder=${encodeURIComponent(folder)}` : ""}`;
  const mdFiles = manifest.files.filter((f) => /\.(md|markdown)$/i.test(f.path));
  const defaultMd =
    mdFiles.find((file) => /^(readme|index)\.(md|markdown)$/i.test(file.path)) ?? mdFiles[0];
  const filesUrl = `${canonicalUrl}${canonicalUrl.includes("?") ? "&" : "?"}view=files`;

  const manageShareItem = admin
    ? `<div class="menu-sep"></div>
      <button class="btn-reset menu-item" type="button" data-open-share><span>Manage sharing…</span></button>`
    : "";

  const editDetailsItem = admin
    ? `<button class="menu-item" type="button" data-open-details><span>Edit details…</span></button>`
    : "";

  // For admins the title itself is the rename button; for everyone else it is
  // plain text.
  const titleMarkup = admin
    ? `<button class="title title-button" type="button" id="stash-title" data-open-details title="Rename this stache">${escapeHtml(title)}</button>`
    : `<span class="title" id="stash-title" title="${escapeHtml(title)}">${escapeHtml(title)}</span>`;

  const deleteButton = admin
    ? `<button class="btn danger" type="button" data-open-delete>Delete</button>`
    : "";

  // The account links live in the shell's own bar. This is the top-right
  // corner of every /s/... page, so it replaces the separate "api / tokens /
  // email / sign out" row the framed listing used to draw underneath it.
  const accountMenu = options.session
    ? `<details class="menu account" id="account-menu">
      <summary class="btn" title="${escapeHtml(options.session.email)}"><span class="account-email">${escapeHtml(options.session.email)}</span> ▾</summary>
      <div class="menu-list">
        <a class="menu-item" href="/api/stashes"><span>api</span><small>stashes</small></a>
        <a class="menu-item" href="/settings/tokens"><span>tokens</span><small>CLI</small></a>
        <div class="menu-sep"></div>
        <a class="menu-item" href="/auth/logout"><span>sign out</span></a>
      </div>
    </details>`
    : `<a class="btn" href="/auth/login">Sign in</a>`;

  // Admins can edit any Markdown file. The shell learns which file the iframe
  // is showing from a small script injected into served HTML, then maps the
  // rendered `.html` back to its `.md` source.
  const editable = Boolean(
    admin && mdFiles.length > 0 && defaultMd && (manifest.kind === "markdown" || manifest.kind === "collection"),
  );

  const editButton = editable
    ? `<button class="btn" type="button" id="edit-toggle" data-edit-toggle disabled title="Open a Markdown page to edit"${listing ? " hidden" : ""}>Edit</button>`
    : "";

  // Review notes are for signed-in readers; the drawer is empty and closed
  // until someone opens it, so reading is unchanged.
  const commentsButton = options.session
    ? `<button class="btn" type="button" id="comments-btn" aria-expanded="false" aria-controls="comments-drawer" title="Review notes on this stache">Comments</button>`
    : "";

  const historyButton = admin
    ? `<button class="btn" type="button" id="history-btn" title="Saved versions of this stache"${listing ? " hidden" : ""}>History</button>`
    : "";

  const filesButton = `<a class="btn" data-files-link href="${escapeHtml(filesUrl)}" title="Browse every file in this stache"${listing ? " hidden" : ""}>Files</a>`;

  const commentsDrawer = options.session
    ? `<aside class="drawer" id="comments-drawer" hidden aria-label="Review notes">
  <div class="drawer-head">
    <h2>Comments</h2>
    <button class="btn" type="button" data-close-comments>Close</button>
  </div>
  <div class="drawer-body" id="comments-list"></div>
  <form class="drawer-form" id="comment-form">
    <textarea id="comment-body" maxlength="4000" placeholder="Add a review note for this page…" aria-label="Add a review note" required></textarea>
    <div class="drawer-form-foot">
      <span class="status" id="comment-status"></span>
      <button class="btn primary" type="submit">Add note</button>
    </div>
  </form>
</aside>`
    : "";

  const historyDialog = admin
    ? `<dialog id="history-dialog">
  <div class="modal-head">
    <h2>Version history</h2>
    <button class="btn" type="button" data-close-history>Close</button>
  </div>
  <div class="modal-body">
    <div class="history-list" id="history-list"></div>
  </div>
  <div class="modal-foot">
    <span class="status" id="history-status"></span>
    <div style="display:flex;gap:8px">
      <button class="btn" type="button" id="snapshot-btn" title="Snapshot the current file (never per keystroke)">Save version</button>
      <button class="btn" type="button" data-close-history>Close</button>
    </div>
  </div>
</dialog>`
    : "";

  const editorStage = editable
    ? `<section class="stache-editor-stage" id="editor-stage" hidden>
  <div class="ed-toolbar" id="ed-toolbar"></div>
  <div class="ed-scroll"><div class="ed-canvas"><div id="editor-root"></div></div></div>
  <div class="ed-raw" id="ed-raw" hidden><textarea readonly spellcheck="false" aria-label="Markdown source"></textarea></div>
</section>`
    : "";

  const deleteDialog = admin
    ? `<dialog id="delete-dialog">
  <div class="modal-head">
    <h2>Delete stache</h2>
    <button class="btn" type="button" data-close-delete>Close</button>
  </div>
  <div class="modal-body">
    <p style="margin:0;font-size:13.5px;line-height:1.5;color:var(--muted)">Permanently delete <strong style="color:var(--text)">${escapeHtml(title)}</strong> (<code>${escapeHtml(manifest.name)}</code>) and all of its files? This cannot be undone.</p>
  </div>
  <div class="modal-foot">
    <span class="status" id="delete-status"></span>
    <div style="display:flex;gap:8px">
      <button class="btn" type="button" data-close-delete>Cancel</button>
      <button class="btn danger solid" type="button" id="confirm-delete">Delete stache</button>
    </div>
  </div>
</dialog>`
    : "";

  const detailsDialog = admin
    ? `<dialog id="details-dialog">
  <form method="dialog" id="details-form">
    <div class="modal-head">
      <h2>Title &amp; description</h2>
      <button class="btn" type="button" data-close-details>Close</button>
    </div>
    <div class="modal-body">
      <div class="field">
        <label for="details-title">Title</label>
        <input id="details-title" type="text" name="title" maxlength="120" placeholder="${escapeHtml(manifest.name)}">
      </div>
      <div class="field">
        <label for="details-description">Description (optional)</label>
        <textarea id="details-description" name="description" maxlength="1000" placeholder="What is this stache?"></textarea>
      </div>
      <div class="field">
        <label for="details-folder">Folder (optional)</label>
        <input id="details-folder" type="text" name="folder" maxlength="256" placeholder="team/robots" autocomplete="off">
      </div>
      <p style="margin:0;font-size:12px;color:var(--muted)">A folder only changes where this appears in the index; the URL <code>/s/${escapeHtml(manifest.name)}/</code> never changes.</p>
    </div>
    <div class="modal-foot">
      <span class="status" id="details-status"></span>
      <div style="display:flex;gap:8px">
        <button class="btn" type="button" data-close-details>Cancel</button>
        <button class="btn primary" type="submit">Save</button>
      </div>
    </div>
  </form>
</dialog>`
    : "";

  const sharingDialog = admin
    ? `<dialog id="share-dialog">
  <form method="dialog" id="share-form">
    <div class="modal-head">
      <h2>Sharing · ${escapeHtml(title)}</h2>
      <button class="btn" type="button" data-close-share>Close</button>
    </div>
    <div class="modal-body">
      <label class="check">
        <input type="checkbox" name="public">
        <div><strong>Public</strong><span>Anyone with the link can view without signing in.</span></div>
      </label>
      <label class="check">
        <input type="checkbox" name="members">
        <div><strong>Any signed-in member</strong><span>Anyone this server lets sign in.</span></div>
      </label>
      <div class="field">
        <label for="share-emails">Allowed emails (one per line or comma-separated; globs like *@example.com work)</label>
        <textarea id="share-emails" name="emails" placeholder="*@example.com"></textarea>
      </div>
      <div class="field">
        <label for="share-roles">Allowed roles (comma-separated, e.g. isAdmin, isLp)</label>
        <input id="share-roles" type="text" name="roles" placeholder="isAdmin">
      </div>
    </div>
    <div class="modal-foot">
      <span class="status" id="share-status"></span>
      <div style="display:flex;gap:8px">
        <button class="btn" type="button" data-close-share>Cancel</button>
        <button class="btn primary" type="submit">Save</button>
      </div>
    </div>
  </form>
</dialog>`
    : "";

  const csp = [
    "default-src 'none'",
    "style-src 'self' 'unsafe-inline'",
    // Markdown docs routinely embed remote images; the editor previews them.
    "img-src 'self' data: https:",
    "font-src 'self' data:",
    "script-src 'self'",
    "connect-src 'self'",
    `frame-src 'self' ${frameOrigin}`,
    "form-action 'self'",
    "base-uri 'none'",
    "frame-ancestors 'none'",
  ].join("; ");

  const accessJson = JSON.stringify(manifest.access);
  const viewerJson = JSON.stringify(
    options.session
      ? {
          email: options.session.email,
          name: options.session.name ?? null,
          picture: options.session.picture ?? null,
          roles: options.session.roles ?? {},
        }
      : null,
  );
  const origin = new URL(canonicalUrl).origin;
  const rawMdUrl = defaultMd
    ? `${origin}/s/${encodeURIComponent(manifest.name)}/${defaultMd.path
        .split("/")
        .map(encodeURIComponent)
        .join("/")}`
    : "";

  const body = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex,nofollow">
<title>${escapeHtml(title)} · stache</title>
<style>${FRAME_STYLE}</style>
<script src="/assets/frame.js" defer></script>
</head>
<body
  data-stash="${escapeHtml(manifest.name)}"
  data-space="${escapeHtml(manifest.space)}"
  data-folder="${escapeHtml(folder)}"
  data-title="${escapeHtml(title)}"
  data-description="${escapeHtml(manifest.description)}"
  data-origin="${escapeHtml(origin)}"
  data-canonical-url="${escapeHtml(canonicalUrl)}"
  data-raw-md-url="${escapeHtml(rawMdUrl)}"
  data-frame-origin="${escapeHtml(frameOrigin)}"
  data-access="${escapeHtml(accessJson)}"
  data-access-summary="${escapeHtml(summary)}"
  data-viewer="${escapeHtml(viewerJson)}"
  data-editor-hash="${escapeHtml(editable ? EDITOR_HASH : "")}"
  data-md-paths="${escapeHtml(JSON.stringify(mdFiles.map((file) => file.path)))}"
  data-entry="${escapeHtml(manifest.entry)}"
  data-editor-email="${escapeHtml(options.session?.email ?? "")}"
  data-editor-user="${escapeHtml(options.session?.name || options.session?.email || "")}"
  data-iframe-src="${escapeHtml(iframeSrc)}"
>
<header class="bar">
  <div class="left">
    <a class="brand" href="/"><span class="dot"></span>stache</a>
    <span class="sep">/</span>
    ${
      space
        ? `<a class="badge folder-badge" href="${escapeHtml(spaceHref)}" title="Open this space">${escapeHtml(space.name)}</a>
    <span class="sep">/</span>`
        : ""
    }
    ${
      folder
        ? `<a class="badge folder-badge" href="${escapeHtml(folderHref)}" title="Open this folder">${escapeHtml(folder)}</a>
    <span class="sep">/</span>`
        : ""
    }
    ${titleMarkup}
    <span class="badge ${visibilityClass}" id="access-badge" title="${escapeHtml(summary)}">${escapeHtml(summary)}</span>
    <span class="edit-status" id="edit-status" role="status" aria-live="polite"></span>
  </div>
  <div class="right">
    ${editButton}
    ${historyButton}
    ${filesButton}
    ${commentsButton}
    <button class="btn" type="button" id="copy-agent-btn" data-copy-prompt title="Copy a ready-to-paste prompt for Claude, Codex, OpenCode or Cursor">Copy for agent</button>
    <details class="menu" id="share-menu">
      <summary class="btn" id="share-summary">Share ▾</summary>
      <div class="menu-list">
        <button class="menu-item" type="button" data-copy-link="${escapeHtml(canonicalUrl)}"><span>Copy link</span><small>URL</small></button>
        <button class="menu-item" type="button" data-copy-prompt><span>Copy agent prompt</span><small>for AI</small></button>
        ${editDetailsItem}
        ${manageShareItem}
      </div>
    </details>
    ${deleteButton}
    <a class="btn" href="${escapeHtml(directUrl)}" target="_blank" rel="noopener">Open ↗</a>
    ${accountMenu}
  </div>
</header>
<iframe class="stage" id="stash-frame" src="${escapeHtml(iframeSrc)}" title="${escapeHtml(title)}"></iframe>
${editorStage}
${commentsDrawer}
${historyDialog}
${detailsDialog}
${sharingDialog}
${deleteDialog}
</body>
</html>`;

  return html(body, { headers: { "content-security-policy": csp } });
}

/**
 * Client script for the framed stash shell (/assets/frame.js):
 *  - Bridges `Stache.*` state calls from the iframe over `postMessage`, pinning
 *    the stash name to this shell so the framed document can only touch its own
 *    state.
 *  - Wires the Copy link button and the admin Sharing modal.
 */
export const FRAME_JS = String.raw`(() => {
  const root = document.body;
  const stashName = root.dataset.stash || "";
  const stashSpace = root.dataset.space || "";
  let stashTitle = root.dataset.title || stashName;
  const siteOrigin = root.dataset.origin || window.location.origin;
  const canonicalUrl = root.dataset.canonicalUrl || window.location.href;
  const rawMdUrl = root.dataset.rawMdUrl || "";
  const frameOrigin = root.dataset.frameOrigin || window.location.origin;
  const viewer = (() => {
    try { return JSON.parse(root.dataset.viewer || "null"); } catch (_) { return null; }
  })();
  const iframe = document.getElementById("stash-frame");
  const shareMenu = document.getElementById("share-menu");
  const shareSummary = document.getElementById("share-summary");
  const copyAgentBtn = document.getElementById("copy-agent-btn");
  let currentFileRel = "";
  let openCommentCount = 0;

  function flashButtonLabel(el, label) {
    if (!el) return;
    const prev = el.dataset.origLabel || el.textContent;
    el.dataset.origLabel = prev;
    el.textContent = label;
    clearTimeout(Number(el.dataset.flashTimer || "0"));
    el.dataset.flashTimer = String(setTimeout(() => { el.textContent = prev; }, 1600));
  }

  function flashShareLabel(label) {
    flashButtonLabel(shareSummary, label);
  }

  function closeShareMenu() {
    if (shareMenu && shareMenu.open) shareMenu.open = false;
  }

  document.addEventListener("click", (event) => {
    if (shareMenu && shareMenu.open && !shareMenu.contains(event.target)) {
      shareMenu.open = false;
    }
  });
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape") closeShareMenu();
  });

  function buildAgentPrompt() {
    let access = { public: false };
    try { access = JSON.parse(root.dataset.access || "{}"); } catch (_) {}
    const summary = root.dataset.accessSummary || (access.public ? "public" : "members");
    const activeFile = editorPath || currentFileRel;
    const targetUrl = activeFile
      ? siteOrigin + "/s/" + encodeURIComponent(stashName) + "/" + activeFile.split("/").map(encodeURIComponent).join("/")
      : (rawMdUrl || canonicalUrl);
    const getCmd = activeFile ? "stache get " + stashName + " " + activeFile : "stache get " + stashName;
    const pushCmd = "stache push <file> --to " + stashName;
    const header =
      'Stache: "' + stashTitle + '" (slug: ' + stashName +
      (stashSpace ? ', space: ' + stashSpace : '') +
      (activeFile ? ', file: ' + activeFile : '') + ')\n' +
      'URL: ' + targetUrl + (targetUrl !== canonicalUrl ? ' (web: ' + canonicalUrl + ')' : '');
    const mcpLine = '\nMCP: ' + siteOrigin + '/mcp (Streamable HTTP; OAuth 2.1 or Bearer; coding-agent file/CSV tools).';
    const commentsLine = openCommentCount > 0
      ? '\nOpen comments: ' + openCommentCount + ' (run "stache comments ' + stashName + '")'
      : '';
    if (access.public) {
      return (
        header + '\n' +
        'Read: fetch ' + targetUrl + ' or run "' + getCmd + '".\n' +
        'Update: "' + pushCmd + '" (see ' + siteOrigin + '/llms.txt).' +
        mcpLine +
        commentsLine
      );
    }
    return (
      header + '\n' +
      'Access: ' + summary + ' (private).\n' +
      'Read: "' + getCmd + '" · Update: "' + pushCmd + '".\n' +
      'Auth: check $STACHE_TOKEN or ~/.config/stache/token first; if missing, install CLI ("curl -fsSL ' +
      siteOrigin + '/cli -o ~/.local/bin/stache && chmod +x ~/.local/bin/stache"), run "stache login", or see ' +
      siteOrigin + '/llms.txt.' +
      mcpLine +
      commentsLine
    );
  }

  // 1. Copy link & Copy for agent
  const copyBtn = document.querySelector("[data-copy-link]");
  if (copyBtn) {
    copyBtn.addEventListener("click", () => {
      const value = copyBtn.getAttribute("data-copy-link") || canonicalUrl;
      navigator.clipboard?.writeText(value).then(
        () => {
          closeShareMenu();
          flashShareLabel("Copied link");
        },
        () => {},
      );
    });
  }

  for (const promptBtn of document.querySelectorAll("[data-copy-prompt]")) {
    promptBtn.addEventListener("click", () => {
      navigator.clipboard?.writeText(buildAgentPrompt()).then(
        () => {
          closeShareMenu();
          if (promptBtn === copyAgentBtn) flashButtonLabel(copyAgentBtn, "Copied!");
          else flashShareLabel("Copied prompt");
        },
        () => {},
      );
    });
  }

  // 2. postMessage bridge: Stache.me(), Stache.get/put/patch/reset/audit,
  //    and real-time Stache.subscribe() over a shell-owned WebSocket.
  const ALLOWED_METHODS = new Set(["GET", "PUT", "PATCH", "DELETE"]);
  function safeSuffix(raw) {
    if (!raw || typeof raw !== "string") return "";
    if (/^\/audit(\?limit=\d{1,3})?$/.test(raw)) return raw;
    return null;
  }

  let stateWs = null;
  let stateSubscribed = false;
  let stateReconnectTimer = null;
  let stateReconnectDelay = 1000;

  function stateWsUrl() {
    const proto = window.location.protocol === "https:" ? "wss://" : "ws://";
    return proto + window.location.host + "/api/stashes/" + encodeURIComponent(stashName) + "/state/ws";
  }

  function closeStateWs() {
    stateSubscribed = false;
    if (stateReconnectTimer) {
      clearTimeout(stateReconnectTimer);
      stateReconnectTimer = null;
    }
    if (stateWs) {
      try { stateWs.close(); } catch (_) {}
      stateWs = null;
    }
  }

  function openStateWs() {
    if (!stateSubscribed || stateWs) return;
    try {
      const ws = new WebSocket(stateWsUrl());
      stateWs = ws;
      ws.addEventListener("open", () => {
        stateReconnectDelay = 1000;
      });
      ws.addEventListener("message", (ev) => {
        if (typeof ev.data !== "string") return;
        let parsed = null;
        try { parsed = JSON.parse(ev.data); } catch (_) { return; }
        if (parsed && parsed.type === "state" && parsed.doc && iframe && iframe.contentWindow) {
          try {
            iframe.contentWindow.postMessage({ type: "stache:state:update", doc: parsed.doc }, frameOrigin);
          } catch (_) {}
        }
      });
      ws.addEventListener("close", () => {
        if (stateWs === ws) stateWs = null;
        if (!stateSubscribed) return;
        const delay = stateReconnectDelay;
        stateReconnectDelay = Math.min(stateReconnectDelay * 2, 10000);
        stateReconnectTimer = setTimeout(() => {
          stateReconnectTimer = null;
          if (stateSubscribed && !document.hidden) openStateWs();
        }, delay);
      });
      ws.addEventListener("error", () => {
        try { ws.close(); } catch (_) {}
      });
    } catch (_) {
      stateWs = null;
    }
  }

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden && stateSubscribed && !stateWs) openStateWs();
  });
  window.addEventListener("beforeunload", closeStateWs);

  window.addEventListener("message", async (event) => {
    if (!iframe || event.source !== iframe.contentWindow) return;
    if (event.origin !== frameOrigin) return;
    const msg = event.data;
    if (!msg || typeof msg.type !== "string") return;

    if (msg.type === "stache:me" && typeof msg.id === "string") {
      try {
        iframe.contentWindow.postMessage({ type: "stache:me:result", id: msg.id, ok: true, data: viewer }, frameOrigin);
      } catch (_) {}
      return;
    }

    if (msg.type === "stache:state:subscribe") {
      stateSubscribed = true;
      openStateWs();
      return;
    }

    if (msg.type === "stache:state:unsubscribe") {
      closeStateWs();
      return;
    }

    if (msg.type !== "stache:state" || typeof msg.id !== "string") return;

    const reply = (payload) => {
      try {
        iframe.contentWindow.postMessage({ type: "stache:state:result", id: msg.id, ...payload }, frameOrigin);
      } catch (_) {}
    };

    const method = String(msg.method || "GET").toUpperCase();
    if (!ALLOWED_METHODS.has(method)) {
      reply({ ok: false, status: 405, data: null, message: "Method not allowed" });
      return;
    }
    const suffix = safeSuffix(msg.suffix);
    if (suffix === null) {
      reply({ ok: false, status: 400, data: null, message: "Invalid state suffix" });
      return;
    }

    const headers = { "x-stache-csrf": "1", accept: "application/json" };
    if (msg.body !== undefined) headers["content-type"] = "application/json";
    if (msg.ifMatch !== undefined && msg.ifMatch !== null) {
      headers["if-match"] = '"v' + msg.ifMatch + '"';
    }

    try {
      const res = await fetch("/api/stashes/" + encodeURIComponent(stashName) + "/state" + suffix, {
        method,
        credentials: "same-origin",
        headers,
        body: msg.body === undefined ? undefined : JSON.stringify(msg.body),
      });
      const text = await res.text();
      let data = null;
      if (text) {
        try { data = JSON.parse(text); } catch (_) { data = null; }
      }
      reply({
        ok: res.ok,
        status: res.status,
        data,
        message: (data && data.message) || undefined,
      });
    } catch (_) {
      reply({ ok: false, status: 502, data: null, message: "Network error" });
    }
  });

  // 3. Admin delete modal
  const deleteDialog = document.getElementById("delete-dialog");
  const openDeleteBtn = document.querySelector("[data-open-delete]");
  const confirmDeleteBtn = document.getElementById("confirm-delete");
  const deleteStatusEl = document.getElementById("delete-status");
  if (deleteDialog && openDeleteBtn && confirmDeleteBtn) {
    openDeleteBtn.addEventListener("click", () => {
      if (deleteStatusEl) {
        deleteStatusEl.textContent = "";
        deleteStatusEl.className = "status";
      }
      confirmDeleteBtn.disabled = false;
      deleteDialog.showModal();
    });
    for (const closeBtn of deleteDialog.querySelectorAll("[data-close-delete]")) {
      closeBtn.addEventListener("click", () => deleteDialog.close());
    }
    confirmDeleteBtn.addEventListener("click", async () => {
      confirmDeleteBtn.disabled = true;
      if (deleteStatusEl) {
        deleteStatusEl.textContent = "Deleting…";
        deleteStatusEl.className = "status";
      }
      try {
        const res = await fetch("/api/stashes/" + encodeURIComponent(stashName), {
          method: "DELETE",
          credentials: "same-origin",
          headers: { "x-stache-csrf": "1" },
        });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          if (deleteStatusEl) {
            deleteStatusEl.textContent = data.message || ("Delete failed (" + res.status + ")");
            deleteStatusEl.className = "status err";
          }
          confirmDeleteBtn.disabled = false;
          return;
        }
        window.location.href = "/";
      } catch (_) {
        if (deleteStatusEl) {
          deleteStatusEl.textContent = "Network error while deleting.";
          deleteStatusEl.className = "status err";
        }
        confirmDeleteBtn.disabled = false;
      }
    });
  }

  // 4. Markdown editor (admins, markdown staches)
  const editBtn = document.querySelector("[data-edit-toggle]");
  const editorStage = document.getElementById("editor-stage");
  const editorRoot = document.getElementById("editor-root");
  const editorToolbar = document.getElementById("ed-toolbar");
  const editStatus = document.getElementById("edit-status");
  const editorHash = root.dataset.editorHash || "";
  const mdPaths = (() => {
    try {
      const parsed = JSON.parse(root.dataset.mdPaths || "[]");
      return Array.isArray(parsed) ? parsed : [];
    } catch (_) {
      return [];
    }
  })();
  const entryPath = root.dataset.entry || "";
  const stashPrefix = "/s/" + stashName + "/";
  let editorPath = "";
  let editOnLoad = false;

  function decodePath(pathname) {
    return String(pathname || "")
      .split("/")
      .map((part) => {
        try {
          return decodeURIComponent(part);
        } catch (_) {
          return part;
        }
      })
      .join("/");
  }

  // Map the iframe's URL back to the Markdown source it was rendered from.
  function mdForLocation(pathname) {
    const decoded = decodePath(pathname);
    let rel = "";
    if (decoded === "/s/" + stashName || decoded === stashPrefix) rel = "";
    else if (decoded.indexOf(stashPrefix) === 0) rel = decoded.slice(stashPrefix.length);
    else return "";
    if (!rel) rel = entryPath;
    if (!rel) return "";
    if (/\.(md|markdown)$/i.test(rel)) return mdPaths.indexOf(rel) >= 0 ? rel : "";
    if (/\.html?$/i.test(rel)) {
      const base = rel.replace(/\.html?$/i, "");
      for (const ext of [".md", ".markdown"]) {
        if (mdPaths.indexOf(base + ext) >= 0) return base + ext;
      }
    }
    return "";
  }

  function setEditorPath(path) {
    editorPath = path;
    if (!editBtn) return;
    editBtn.disabled = !path;
    editBtn.title = path ? "Edit this Markdown file" : "Open a Markdown page to edit";
  }

  setEditorPath("");

  // Edit, History and Files are document actions. The folder view hides them;
  // a file replacing the folder view (even a PDF, which runs no script) brings
  // them back.
  function setListingView(listing) {
    for (const selector of ["[data-edit-toggle]", "[data-files-link]", "#history-btn"]) {
      const node = document.querySelector(selector);
      if (node) node.hidden = Boolean(listing);
    }
  }

  // The served document reports its own path; the shell validates it against
  // this stache's file list before enabling Edit.
  window.addEventListener("message", (event) => {
    if (frameOrigin && event.origin !== frameOrigin) return;
    if (!event.data) return;
    if (event.data.type === "stache:listing-end") {
      setListingView(false);
      return;
    }
    if (event.data.type !== "stache:location") return;
    if (iframe && event.source !== iframe.contentWindow) return;
    const listing = Boolean(event.data.listing);
    setListingView(listing);
    if (listing) {
      currentFileRel = "";
      setEditorPath("");
      return;
    }
    const decoded = decodePath(event.data.path);
    if (decoded.indexOf(stashPrefix) === 0) currentFileRel = decoded.slice(stashPrefix.length);
    else currentFileRel = "";
    const path = mdForLocation(event.data.path);
    setEditorPath(path);
    if (path && editOnLoad && !editing) {
      editOnLoad = false;
      setTimeout(enterEdit, 50);
    }
  });

  // The iframe may finish loading before this deferred script runs. Ask it for
  // its location once, and again after every navigation or editor reload.
  function requestLocation() {
    if (!iframe || !iframe.contentWindow) return;
    try {
      iframe.contentWindow.postMessage(
        { type: "stache:request-location" },
        frameOrigin || "*",
      );
    } catch (_) {}
  }
  if (iframe) {
    iframe.addEventListener("load", requestLocation);
    requestLocation();
  }

  const editorEmail = root.dataset.editorEmail || "";
  const editorUser = root.dataset.editorUser || editorEmail;
  const originalSrc = root.dataset.iframeSrc || (iframe ? iframe.src : "");

  const STATUS_TEXT = {
    connecting: "Connecting…",
    synced: "Synced",
    offline: "Reconnecting…",
    saved: "Saved",
    dirty: "Saving…",
  };

  function setEditStatus(text, kind) {
    if (!editStatus) return;
    editStatus.textContent = text || "";
    editStatus.className = "edit-status" + (kind ? " " + kind : "");
  }

  let editing = false;
  let editorHandle = null;

  async function loadEditorModule() {
    if (!window.__stacheEditor) {
      if (!document.getElementById("editor-css")) {
        const link = document.createElement("link");
        link.id = "editor-css";
        link.rel = "stylesheet";
        link.href = "/assets/editor." + editorHash + ".css";
        document.head.appendChild(link);
      }
      window.__stacheEditor = await import("/assets/editor." + editorHash + ".js");
    }
    return window.__stacheEditor;
  }

  async function enterEdit() {
    if (editing || !editBtn || !editorPath) return;
    editBtn.disabled = true;
    setEditStatus("Starting editor…");
    try {
      const mod = await loadEditorModule();
      if (iframe) iframe.hidden = true;
      editorStage.hidden = false;
      editorHandle = await mod.startEditor({
        mount: editorRoot,
        toolbar: editorToolbar,
        stash: stashName,
        path: editorPath,
        user: { email: editorEmail, name: editorUser },
        onStatus: (status, detail) => {
          const kind = status === "error" ? "err" : status === "synced" || status === "saved" ? "ok" : "";
          setEditStatus(STATUS_TEXT[status] || detail || "", kind);
        },
      });
      editing = true;
      editBtn.textContent = "Done";
      editBtn.title = "Save and close the editor";
    } catch (err) {
      if (iframe) iframe.hidden = false;
      editorStage.hidden = true;
      setEditStatus(
        "Could not start the editor: " + (err && err.message ? err.message : String(err)),
        "err",
      );
    } finally {
      editBtn.disabled = !!editing ? false : !editorPath;
    }
  }

  async function leaveEdit() {
    if (!editing || !editorHandle) return;
    editBtn.disabled = true;
    editBtn.textContent = "Saving…";
    setEditStatus("Saving…");
    try {
      await editorHandle.flush();
      await fetch("/api/stashes/" + encodeURIComponent(stashName) + "/collab/flush", {
        method: "POST",
        credentials: "same-origin",
        headers: { "x-stache-csrf": "1" },
      });
    } catch (_) {}
    try { editorHandle.destroy(); } catch (_) {}
    editorHandle = null;
    editing = false;
    editorStage.hidden = true;
    if (iframe) {
      iframe.hidden = false;
      try {
        const next = new URL(originalSrc, window.location.href);
        next.searchParams.set("_", String(Date.now()));
        iframe.src = next.toString();
      } catch (_) {
        iframe.src = iframe.src;
      }
    }
    editBtn.textContent = "Edit";
    editBtn.title = "Edit this Markdown file";
    editBtn.disabled = !editorPath;
    setEditStatus("Saved", "ok");
    setTimeout(() => setEditStatus(""), 2500);
  }

  if (editBtn && editorStage && editorRoot && editorHash) {
    editBtn.addEventListener("click", () => {
      if (editing) leaveEdit();
      else enterEdit();
    });
    // "New doc" lands here with ?edit=1 so the editor opens once the iframe
    // reports which Markdown file it is showing.
    try {
      if (new URLSearchParams(window.location.search).get("edit") === "1") {
        editOnLoad = true;
      }
    } catch (_) {}
  }

  window.addEventListener("stache:external-update", () => {
    if (!editing) return;
    setEditStatus("This document changed outside the editor — reloading…", "err");
    try { if (editorHandle) editorHandle.destroy(); } catch (_) {}
    editorHandle = null;
    editing = false;
    if (editorStage) editorStage.hidden = true;
    setTimeout(() => window.location.reload(), 900);
  });

  // 5. Admin title & description dialog
  const detailsDialog = document.getElementById("details-dialog");
  const detailsForm = document.getElementById("details-form");
  const detailsStatus = document.getElementById("details-status");
  const titleEl = document.getElementById("stash-title");
  const currentFolder = root.dataset.folder || "";
  if (detailsDialog && detailsForm && titleEl) {
    const openDetails = () => {
      // An unnamed stache shows its slug; keep the field empty so the
      // placeholder keeps the slug visible until the admin types a title.
      detailsForm.elements.title.value = stashTitle === stashName ? "" : stashTitle;
      detailsForm.elements.description.value = root.dataset.description || "";
      detailsForm.elements.folder.value = currentFolder;
      if (detailsStatus) {
        detailsStatus.textContent = "";
        detailsStatus.className = "status";
      }
      closeShareMenu();
      detailsDialog.showModal();
    };
    for (const opener of document.querySelectorAll("[data-open-details]")) {
      opener.addEventListener("click", openDetails);
    }
    for (const closeBtn of detailsDialog.querySelectorAll("[data-close-details]")) {
      closeBtn.addEventListener("click", () => detailsDialog.close());
    }
    detailsForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const nextTitle = detailsForm.elements.title.value.trim();
      const nextDescription = detailsForm.elements.description.value.trim();
      const nextFolder = detailsForm.elements.folder.value.trim();
      if (detailsStatus) {
        detailsStatus.textContent = "Saving…";
        detailsStatus.className = "status";
      }
      try {
        const res = await fetch("/api/stashes/" + encodeURIComponent(stashName), {
          method: "PATCH",
          credentials: "same-origin",
          headers: { "content-type": "application/json", "x-stache-csrf": "1" },
          body: JSON.stringify({ title: nextTitle, description: nextDescription, folder: nextFolder }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          if (detailsStatus) {
            detailsStatus.textContent = data.message || ("Save failed (" + res.status + ")");
            detailsStatus.className = "status err";
          }
          return;
        }
        // A folder change moves the breadcrumb, so re-render the shell.
        if ((data.folder || "") !== currentFolder) {
          window.location.reload();
          return;
        }
        stashTitle = data.title || data.name || stashName;
        root.dataset.title = stashTitle;
        root.dataset.description = data.description || "";
        titleEl.textContent = stashTitle;
        if (titleEl.tagName === "SPAN") titleEl.title = stashTitle;
        document.title = stashTitle + " · stache";
        if (detailsStatus) {
          detailsStatus.textContent = "Saved";
          detailsStatus.className = "status ok";
        }
        setTimeout(() => detailsDialog.close(), 350);
      } catch (_) {
        if (detailsStatus) {
          detailsStatus.textContent = "Network error while saving.";
          detailsStatus.className = "status err";
        }
      }
    });
  }

  // 6. Review notes (comments) — a slim drawer, closed until asked for.
  const commentsBtn = document.getElementById("comments-btn");
  const commentsDrawer = document.getElementById("comments-drawer");
  const commentsList = document.getElementById("comments-list");
  const commentForm = document.getElementById("comment-form");
  const commentBody = document.getElementById("comment-body");
  const commentStatus = document.getElementById("comment-status");

  function commentRequest(suffix, options) {
    options = options || {};
    const method = options.method || "GET";
    const headers = { accept: "application/json" };
    if (method !== "GET") headers["x-stache-csrf"] = "1";
    if (options.body !== undefined) headers["content-type"] = "application/json";
    return fetch("/api/stashes/" + encodeURIComponent(stashName) + "/comments" + (suffix || ""), {
      method: method,
      credentials: "same-origin",
      headers: headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    });
  }

  let allComments = [];

  function renderComments() {
    if (!commentsList) return;
    commentsList.textContent = "";
    if (allComments.length === 0) {
      const empty = document.createElement("p");
      empty.className = "drawer-empty";
      empty.textContent = "No notes yet. Add one below to start a review thread.";
      commentsList.appendChild(empty);
      return;
    }
    for (const comment of allComments) {
      const item = document.createElement("article");
      item.className = "comment" + (comment.resolvedAt ? " resolved" : "");

      const head = document.createElement("div");
      head.className = "comment-head";
      const author = document.createElement("span");
      author.className = "comment-author";
      author.textContent = comment.authorName || comment.authorEmail || "someone";
      head.appendChild(author);
      const when = document.createElement("span");
      when.textContent = String(comment.createdAt || "").slice(0, 10);
      head.appendChild(when);
      item.appendChild(head);

      if (comment.file) {
        const file = document.createElement("span");
        file.className = "comment-file";
        file.textContent = comment.file;
        file.title = comment.anchor || comment.file;
        item.appendChild(file);
      }

      const body = document.createElement("p");
      body.className = "comment-body";
      body.textContent = comment.body;
      item.appendChild(body);

      const actions = document.createElement("div");
      actions.className = "comment-actions";
      const toggle = document.createElement("button");
      toggle.className = "btn";
      toggle.type = "button";
      toggle.textContent = comment.resolvedAt ? "Reopen" : "Resolve";
      toggle.addEventListener("click", () => toggleComment(comment));
      actions.appendChild(toggle);
      if (viewer && (viewer.email === comment.authorEmail || (viewer.roles && viewer.roles.isAdmin))) {
        const remove = document.createElement("button");
        remove.className = "btn danger";
        remove.type = "button";
        remove.textContent = "Delete";
        remove.addEventListener("click", () => removeComment(comment));
        actions.appendChild(remove);
      }
      item.appendChild(actions);
      commentsList.appendChild(item);
    }
  }

  function applyComments(data) {
    allComments = data && Array.isArray(data.comments) ? data.comments : [];
    const open = data && typeof data.open === "number"
      ? data.open
      : allComments.filter((comment) => !comment.resolvedAt).length;
    openCommentCount = open;
    if (commentsBtn) commentsBtn.textContent = open > 0 ? "Comments (" + open + ")" : "Comments";
    renderComments();
  }

  async function loadComments() {
    if (!commentsBtn) return;
    try {
      const res = await commentRequest("");
      if (res.status === 401 || res.status === 403) {
        commentsBtn.hidden = true;
        return;
      }
      const data = await res.json().catch(() => null);
      if (res.ok && data) applyComments(data);
    } catch (_) {}
  }

  async function toggleComment(comment) {
    try {
      const res = await commentRequest("/" + encodeURIComponent(comment.id), {
        method: "PATCH",
        body: { resolved: !comment.resolvedAt },
      });
      const data = await res.json().catch(() => null);
      if (res.ok && data) applyComments(data);
    } catch (_) {}
  }

  async function removeComment(comment) {
    try {
      const res = await commentRequest("/" + encodeURIComponent(comment.id), { method: "DELETE" });
      const data = await res.json().catch(() => null);
      if (res.ok && data) applyComments(data);
    } catch (_) {}
  }

  function setCommentsOpen(open) {
    if (!commentsDrawer || !commentsBtn) return;
    commentsDrawer.hidden = !open;
    commentsBtn.setAttribute("aria-expanded", open ? "true" : "false");
    if (open && commentBody) commentBody.focus();
  }

  if (commentsBtn && commentsDrawer) {
    commentsBtn.addEventListener("click", () => {
      const open = commentsDrawer.hidden;
      setCommentsOpen(open);
      if (open) loadComments();
    });
    for (const closeBtn of commentsDrawer.querySelectorAll("[data-close-comments]")) {
      closeBtn.addEventListener("click", () => setCommentsOpen(false));
    }
    document.addEventListener("keydown", (event) => {
      if (event.key === "Escape" && !commentsDrawer.hidden) setCommentsOpen(false);
    });
    loadComments();
  }

  if (commentForm && commentBody) {
    commentForm.addEventListener("submit", async (event) => {
      event.preventDefault();
      const body = commentBody.value.trim();
      if (!body) return;
      if (commentStatus) {
        commentStatus.textContent = "Adding…";
        commentStatus.className = "status";
      }
      try {
        const res = await commentRequest("", {
          method: "POST",
          body: { body: body, file: currentFileRel || editorPath || "" },
        });
        const data = await res.json().catch(() => null);
        if (!res.ok) {
          if (commentStatus) {
            commentStatus.textContent = (data && data.message) || ("Could not add the note (" + res.status + ")");
            commentStatus.className = "status err";
          }
          return;
        }
        commentBody.value = "";
        applyComments(data);
        if (commentStatus) {
          commentStatus.textContent = "Added";
          commentStatus.className = "status ok";
          setTimeout(() => {
            commentStatus.textContent = "";
            commentStatus.className = "status";
          }, 1800);
        }
      } catch (_) {
        if (commentStatus) {
          commentStatus.textContent = "Network error while adding the note.";
          commentStatus.className = "status err";
        }
      }
    });
  }

  // 7. Version history (admins) — bounded snapshots, never per keystroke.
  const historyBtn = document.getElementById("history-btn");
  const historyDialog = document.getElementById("history-dialog");
  const historyList = document.getElementById("history-list");
  const historyStatus = document.getElementById("history-status");
  const snapshotBtn = document.getElementById("snapshot-btn");

  function versionRequest(suffix, options) {
    options = options || {};
    const method = options.method || "GET";
    const headers = { accept: "application/json" };
    if (method !== "GET") headers["x-stache-csrf"] = "1";
    if (options.body !== undefined) headers["content-type"] = "application/json";
    return fetch("/api/stashes/" + encodeURIComponent(stashName) + "/versions" + (suffix || ""), {
      method: method,
      credentials: "same-origin",
      headers: headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    });
  }

  const REASON_TEXT = {
    overwrite: "before overwrite",
    delete: "before delete",
    manual: "saved",
    restore: "before restore",
  };

  function renderVersions(versions) {
    if (!historyList) return;
    historyList.textContent = "";
    if (!versions || versions.length === 0) {
      const empty = document.createElement("p");
      empty.className = "drawer-empty";
      empty.textContent = "No versions yet. They appear automatically before an overwrite or delete, or when you click Save version.";
      historyList.appendChild(empty);
      return;
    }
    for (const version of versions) {
      const item = document.createElement("div");
      item.className = "history-item";
      const top = document.createElement("div");
      top.className = "top";
      const when = document.createElement("span");
      when.textContent = String(version.createdAt || "").replace("T", " ").slice(0, 19);
      top.appendChild(when);
      const restore = document.createElement("button");
      restore.className = "btn";
      restore.type = "button";
      restore.textContent = "Restore";
      restore.addEventListener("click", () => restoreVersion(version));
      top.appendChild(restore);
      item.appendChild(top);
      const meta = document.createElement("div");
      meta.className = "history-meta";
      const files = (version.files || []).map((file) => file.path).join(", ");
      meta.textContent =
        (version.label || REASON_TEXT[version.reason] || version.reason || "snapshot") +
        " · " + (version.createdBy || "someone") +
        (files ? " · " + files : "");
      item.appendChild(meta);
      historyList.appendChild(item);
    }
  }

  async function loadVersions() {
    if (!historyList) return;
    try {
      const res = await versionRequest("");
      const data = await res.json().catch(() => null);
      if (!res.ok || !data) {
        if (historyStatus) {
          historyStatus.textContent = (data && data.message) || ("Could not load versions (" + res.status + ")");
          historyStatus.className = "status err";
        }
        return;
      }
      renderVersions(data.versions || []);
    } catch (_) {}
  }

  async function restoreVersion(version) {
    if (historyStatus) {
      historyStatus.textContent = "Restoring…";
      historyStatus.className = "status";
    }
    try {
      const res = await versionRequest("/" + encodeURIComponent(version.id) + "/restore", {
        method: "POST",
        body: {},
      });
      const data = await res.json().catch(() => null);
      if (!res.ok) {
        if (historyStatus) {
          historyStatus.textContent = (data && data.message) || ("Restore failed (" + res.status + ")");
          historyStatus.className = "status err";
        }
        return;
      }
      if (historyStatus) {
        historyStatus.textContent = "Restored — reloading…";
        historyStatus.className = "status ok";
      }
      setTimeout(() => window.location.reload(), 500);
    } catch (_) {
      if (historyStatus) {
        historyStatus.textContent = "Network error while restoring.";
        historyStatus.className = "status err";
      }
    }
  }

  if (historyBtn && historyDialog) {
    historyBtn.addEventListener("click", () => {
      if (historyStatus) {
        historyStatus.textContent = "";
        historyStatus.className = "status";
      }
      renderVersions([]);
      if (!historyDialog.open) historyDialog.showModal();
      loadVersions();
    });
    for (const closeBtn of historyDialog.querySelectorAll("[data-close-history]")) {
      closeBtn.addEventListener("click", () => historyDialog.close());
    }
    if (snapshotBtn) {
      snapshotBtn.addEventListener("click", async () => {
        snapshotBtn.disabled = true;
        if (historyStatus) {
          historyStatus.textContent = "Saving version…";
          historyStatus.className = "status";
        }
        try {
          const path = editorPath || currentFileRel || "";
          const res = await versionRequest("", {
            method: "POST",
            body: { path: path || undefined, label: "Browser checkpoint" },
          });
          const data = await res.json().catch(() => null);
          if (!res.ok) {
            if (historyStatus) {
              historyStatus.textContent = (data && data.message) || ("Could not save a version (" + res.status + ")");
              historyStatus.className = "status err";
            }
            return;
          }
          renderVersions((data && data.versions) || []);
          if (historyStatus) {
            historyStatus.textContent = "Saved";
            historyStatus.className = "status ok";
          }
        } catch (_) {
          if (historyStatus) {
            historyStatus.textContent = "Network error while saving the version.";
            historyStatus.className = "status err";
          }
        } finally {
          snapshotBtn.disabled = false;
        }
      });
    }
  }

  // 8. Admin sharing modal
  const dialog = document.getElementById("share-dialog");
  const openBtn = document.querySelector("[data-open-share]");
  const form = document.getElementById("share-form");
  const statusEl = document.getElementById("share-status");
  const badge = document.getElementById("access-badge");
  if (!dialog || !openBtn || !form) return;

  let currentAccess = { public: false, members: true, emails: [], roles: [] };
  try {
    currentAccess = JSON.parse(root.dataset.access || "{}");
  } catch (_) {}

  function populate() {
    form.elements.public.checked = Boolean(currentAccess.public);
    form.elements.members.checked = Boolean(currentAccess.members);
    form.elements.emails.value = (currentAccess.emails || []).join("\n");
    form.elements.roles.value = (currentAccess.roles || []).join(", ");
    if (statusEl) {
      statusEl.textContent = "";
      statusEl.className = "status";
    }
  }

  openBtn.addEventListener("click", () => {
    closeShareMenu();
    populate();
    dialog.showModal();
  });

  for (const closeBtn of dialog.querySelectorAll("[data-close-share]")) {
    closeBtn.addEventListener("click", () => dialog.close());
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const emails = form.elements.emails.value
      .split(/[\n,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const roles = form.elements.roles.value
      .split(/[\n,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const nextAccess = {
      public: form.elements.public.checked,
      members: form.elements.members.checked,
      emails,
      roles,
    };

    if (statusEl) {
      statusEl.textContent = "Saving…";
      statusEl.className = "status";
    }

    try {
      const res = await fetch("/api/stashes/" + encodeURIComponent(stashName), {
        method: "PATCH",
        credentials: "same-origin",
        headers: {
          "content-type": "application/json",
          "x-stache-csrf": "1",
        },
        body: JSON.stringify({ access: nextAccess }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        if (statusEl) {
          statusEl.textContent = data.message || ("Save failed (" + res.status + ")");
          statusEl.className = "status err";
        }
        return;
      }
      currentAccess = data.access || nextAccess;
      root.dataset.access = JSON.stringify(currentAccess);
      const label = data.accessSummary || (currentAccess.public ? "public" : "private");
      root.dataset.accessSummary = label;
      if (badge) {
        badge.textContent = label;
        badge.title = label;
        badge.className = "badge " + (currentAccess.public ? "public" : "private");
      }
      if (statusEl) {
        statusEl.textContent = "Saved";
        statusEl.className = "status ok";
      }
      setTimeout(() => dialog.close(), 350);
    } catch (_) {
      if (statusEl) {
        statusEl.textContent = "Network error while saving.";
        statusEl.className = "status err";
      }
    }
  });
})();
`;
