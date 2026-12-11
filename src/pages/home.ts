import { escapeHtml, html } from "../http";
import { accessAllows } from "../../shared/permissions";
import type { Identity, IndexEntry } from "../../shared/types";
import {
  childFolders,
  folderAncestors,
  folderHref,
  folderName,
  summarizeFolders,
} from "../../shared/folders";
import { PAGE_CSP, page } from "./layout";

function kindLabel(kind: IndexEntry["kind"]): string {
  return kind === "collection" ? "files" : kind;
}

function relativeTime(iso: string): string {
  const then = Date.parse(iso);
  if (!Number.isFinite(then)) return "unknown";
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(then).toISOString().slice(0, 10);
}

function folderPathFor(stash: IndexEntry): string {
  const folder = stash.folder ?? "";
  return folder ? `${folder}/${stash.name}/` : `/${stash.name}/`;
}

/**
 * The home page: root or one virtual folder.
 *
 * Folders are only a view over the manifests. Every visible stache is rendered
 * so the filter can search all folders at once; cards outside the open folder
 * stay hidden until the box has text. The folder tree is derived from the
 * visible set, so a folder that only holds private staches never appears to an
 * outsider.
 */
export function renderHome(
  index: IndexEntry[] | null,
  session: Identity | null,
  admin = false,
  folder = "",
): Response {
  const all = index ?? [];
  const visible = all
    .filter((stash) => accessAllows(stash.access, session))
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));

  const hiddenCount = all.length - visible.length;
  const summary = summarizeFolders(visible);
  const subfolders = childFolders(summary, folder);
  const here = visible.filter((stash) => (stash.folder ?? "") === folder);
  const elsewhere = visible.filter((stash) => (stash.folder ?? "") !== folder);

  const card = (stash: IndexEntry, nearby: boolean): string => {
    const stashFolder = stash.folder ?? "";
    const search = [stash.name, stash.title, stash.description, stashFolder, ...stash.tags]
      .join(" ")
      .toLowerCase();
    return `<a class="card" href="/s/${encodeURIComponent(stash.name)}/" data-stash data-folder="${escapeHtml(stashFolder)}" data-search="${escapeHtml(search)}" data-near="${nearby ? "1" : "0"}"${nearby ? "" : " hidden"}>
  <div class="card-top">
    <h2>${escapeHtml(stash.title || stash.name)}</h2>
    <div class="badges">
      <span class="badge ${stash.access.public ? "public" : "private"}">${stash.access.public ? "public" : "private"}</span>
      <span class="badge">${escapeHtml(kindLabel(stash.kind))}</span>
    </div>
  </div>
  <p>${escapeHtml(stash.description || "No description.")}</p>
  <div class="meta">
    <span>${escapeHtml(folderPathFor(stash))}</span>
    <span class="sep"></span>
    <span>updated ${escapeHtml(relativeTime(stash.builtAt))}</span>
  </div>
</a>`;
  };

  const cards = here.map((stash) => card(stash, true)).join("\n");
  const distantCards = elsewhere.map((stash) => card(stash, false)).join("\n");

  const folderRows = subfolders
    .map(
      (sub) => `<tr data-folder-row data-path="${escapeHtml(sub.path)}">
  <td><a class="folder" href="${escapeHtml(folderHref(sub.path))}">${escapeHtml(sub.name)}/</a></td>
  <td style="text-align:right;color:var(--muted)">${sub.count} stache${sub.count === 1 ? "" : "s"}</td>
  <td style="text-align:right">${
    admin
      ? `<button class="btn ghost" type="button" data-rename-folder data-folder="${escapeHtml(sub.path)}">Move…</button>`
      : ""
  }</td>
</tr>`,
    )
    .join("\n");

  const folderPanel = subfolders.length
    ? `<div class="panel" data-folder-panel>
  <table>
    <thead><tr><th>Folder</th><th style="text-align:right">Staches</th><th></th></tr></thead>
    <tbody>${folderRows}</tbody>
  </table>
</div>`
    : "";

  const crumbs = folder
    ? `<div class="crumbs"><a href="/">Staches</a>${folderAncestors(folder)
        .map(
          (path) =>
            ` <span class="sep">/</span> <a href="${escapeHtml(folderHref(path))}">${escapeHtml(folderName(path))}</a>`,
        )
        .join("")}</div>`
    : "";

  const heading = folder ? folderName(folder) : "Staches";

  const empty = here.length
    ? ""
    : `<div class="empty" data-empty>
  <p>${
    folder
      ? "No staches directly in this folder yet."
      : subfolders.length
        ? "No staches at the root; open a folder above."
        : "No staches yet."
  }${session ? "" : " Private staches are hidden until you sign in."}</p>
  <p style="margin-top:10px">Push one from a terminal with <code>stache push &lt;file&gt;</code>.</p>
</div>`;

  const hint =
    !session && hiddenCount > 0
      ? `<div class="notice">
  <h2>${hiddenCount} private stache${hiddenCount === 1 ? "" : "s"}</h2>
  <p>Sign in to see ${hiddenCount === 1 ? "it" : "them"}.</p>
  <a class="btn" href="/auth/login">Sign in</a>
</div>`
      : "";

  const filter =
    visible.length > 3
      ? `<input type="search" placeholder="Filter all staches, any folder…" data-filter aria-label="Filter staches">`
      : "";

  const newDoc = admin
    ? `<button class="btn" type="button" data-new-doc data-folder="${escapeHtml(folder)}">New doc</button>`
    : "";

  const toolbar = newDoc || filter ? `<div class="toolbar">${newDoc}${filter}</div>` : "";

  const folderDialog = admin
    ? `<dialog id="folder-dialog">
  <form method="dialog" id="folder-form">
    <div class="modal-head">
      <h2>Move folder</h2>
      <button class="btn" type="button" data-close-folder>Close</button>
    </div>
    <div class="modal-body">
      <div class="field">
        <label for="folder-path">New path</label>
        <input id="folder-path" type="text" name="path" maxlength="256" placeholder="team/robots" autocomplete="off">
      </div>
      <p style="margin:0;font-size:12px;color:var(--muted)">Renaming a folder moves every stache in it. Their URLs do not change. Use four nested levels at most.</p>
    </div>
    <div class="modal-foot">
      <span class="status" id="folder-status"></span>
      <div style="display:flex;gap:8px">
        <button class="btn" type="button" data-close-folder>Cancel</button>
        <button class="btn primary" type="submit">Move</button>
      </div>
    </div>
  </form>
</dialog>`
    : "";

  const body = `${crumbs}
<h1>${escapeHtml(heading)}</h1>
<p class="lede">Small artifacts, decks, PDFs and docs. Upload a file, get a URL. Every stache keeps a little state that a bot with a token can read.</p>
<p class="agent-hint">Agents: fetch <a href="/llms.txt">/llms.txt</a> for the create, upload and auth commands, and <code>GET /api/stashes</code> for the folder tree.</p>
${hint}
${toolbar}
${folderPanel}
<div class="grid">${cards}</div>
<div class="grid" data-search-results hidden>${distantCards}</div>
${empty}
${folderDialog}`;

  return html(page({ title: `${heading} · stache`, body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}
