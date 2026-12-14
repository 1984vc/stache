import { escapeHtml, html } from "../http";
import { accessAllows, canRead } from "../../shared/permissions";
import type { Identity, IndexEntry, Space } from "../../shared/types";
import {
  childFolders,
  folderAncestors,
  folderName,
  summarizeFolders,
} from "../../shared/folders";
import { spaceSummary } from "../../shared/spaces";
import { PAGE_CSP, page } from "./layout";

export interface HomeOptions {
  /** Spaces the caller can see. When empty, the page falls back to a flat list. */
  spaces?: Space[];
  /** Currently selected space id, or null for "All spaces". */
  space?: string | null;
}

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

function homeHref(spaceId: string | null, folder = ""): string {
  const params = new URLSearchParams();
  if (spaceId) params.set("space", spaceId);
  if (folder) params.set("folder", folder);
  const value = params.toString();
  return value ? `/?${value}` : "/";
}

function spaceHref(spaceId: string | null): string {
  return spaceId ? `/?space=${encodeURIComponent(spaceId)}` : "/";
}

/**
 * Anonymous `/` is a sign-in page. Nothing is listed until the caller signs in;
 * public staches are still reachable by their direct `/s/<slug>/` URL.
 */
export function renderSignInPage(loginLabel: string): Response {
  const body = `<div class="empty" style="max-width:520px;margin:8vh auto 0;padding:44px">
  <h1 style="margin-bottom:8px">stache</h1>
  <p style="margin:0 0 22px">Artifacts, docs and decks for the team. Sign in to see your spaces.</p>
  <a class="btn" href="/auth/login">${escapeHtml(loginLabel)}</a>
</div>`;
  return html(page({ title: "Sign in · stache", body, session: null }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}

/**
 * The home page: all spaces, or one space's root/folder.
 *
 * Folders are only a view over the manifests, scoped to one space. Every
 * visible stache is rendered so the filter can search all folders at once;
 * cards outside the open folder stay hidden until the box has text. The folder
 * tree is derived from the visible set, so a folder that only holds private
 * staches never appears to an outsider.
 */
export function renderHome(
  index: IndexEntry[] | null,
  session: Identity | null,
  admin = false,
  folder = "",
  options: HomeOptions = {},
): Response {
  const all = index ?? [];
  const spaces = options.spaces ?? [];
  const currentSpace = options.space ? (spaces.find((space) => space.id === options.space) ?? null) : null;
  const scope = currentSpace?.id ?? null;

  const spaceById = new Map(spaces.map((space) => [space.id, space]));
  const spaceName = (id: string): string => spaceById.get(id)?.name ?? id;

  const visible = all
    .filter((stash) => {
      if (scope && stash.space !== scope) return false;
      const space = spaceById.get(stash.space);
      if (space) return canRead(stash, space, session, admin);
      // Tests and any pre-spaces caller get the old per-stache rule.
      return spaces.length === 0 && accessAllows(stash.access, session);
    })
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));

  const counts = new Map<string, number>();
  for (const stash of visible) counts.set(stash.space, (counts.get(stash.space) ?? 0) + 1);

  const summary = summarizeFolders(visible);
  const subfolders = childFolders(summary, folder);
  const here = visible.filter((stash) => (stash.folder ?? "") === folder);
  const elsewhere = visible.filter((stash) => (stash.folder ?? "") !== folder);

  const card = (stash: IndexEntry, nearby: boolean): string => {
    const stashFolder = stash.folder ?? "";
    const search = [stash.name, stash.title, stash.description, spaceName(stash.space), stashFolder, ...stash.tags]
      .join(" ")
      .toLowerCase();
    const spaceLink = `<a class="badge space-badge" href="${escapeHtml(spaceHref(stash.space))}">${escapeHtml(spaceName(stash.space))}</a>`;
    // A card is a div with one stretched title link, never an <a> wrapping
    // another <a>: the space badge is a link too, and nested anchors make the
    // HTML parser split the card into stray boxes (very visible on phones).
    return `<div class="card" data-stash data-space="${escapeHtml(stash.space)}" data-folder="${escapeHtml(stashFolder)}" data-search="${escapeHtml(search)}" data-near="${nearby ? "1" : "0"}"${nearby ? "" : " hidden"}>
  <div class="card-top">
    <h2><a class="card-link" href="/s/${encodeURIComponent(stash.name)}/">${escapeHtml(stash.title || stash.name)}</a></h2>
    <div class="badges">
      <span class="badge ${stash.access.public ? "public" : "private"}">${stash.access.public ? "public" : "private"}</span>
      ${spaceLink}
      <span class="badge">${escapeHtml(kindLabel(stash.kind))}</span>
    </div>
  </div>
  <p>${escapeHtml(stash.description || "No description.")}</p>
  <div class="meta">
    <span>${escapeHtml(folderPathFor(stash))}</span>
    <span class="sep"></span>
    <span>updated ${escapeHtml(relativeTime(stash.builtAt))}</span>
  </div>
</div>`;
  };

  let cards = "";
  if (scope) {
    cards = here.map((stash) => card(stash, true)).join("\n");
  } else if (spaces.length === 0) {
    cards = here.map((stash) => card(stash, true)).join("\n");
  } else {
    // "All spaces": group cards by space so the boundary stays obvious.
    cards = spaces
      .filter((space) => counts.get(space.id))
      .map((space) => {
        const group = visible.filter((stash) => stash.space === space.id);
        return `<section class="space-group">
  <h2 class="space-heading"><a href="${escapeHtml(spaceHref(space.id))}">${escapeHtml(space.name)}</a> <span>${group.length}</span></h2>
  <div class="grid">${group.map((stash) => card(stash, true)).join("\n")}</div>
</section>`;
      })
      .join("\n");
    // A space with no visible staches still deserves a way in.
    if (!cards && spaces.length > 0) cards = "";
  }

  const distantCards = scope || spaces.length === 0 ? elsewhere.map((stash) => card(stash, false)).join("\n") : "";

  const folderRows = subfolders
    .map(
      (sub) => `<tr data-folder-row data-path="${escapeHtml(sub.path)}">
  <td><a class="folder" href="${escapeHtml(homeHref(scope, sub.path))}">${escapeHtml(sub.name)}/</a></td>
  <td style="text-align:right;color:var(--muted)">${sub.count} stache${sub.count === 1 ? "" : "s"}</td>
  <td style="text-align:right">${
    admin
      ? `<button class="btn ghost" type="button" data-rename-folder data-folder="${escapeHtml(sub.path)}">Move…</button>`
      : ""
  }</td>
</tr>`,
    )
    .join("\n");

  const folderPanel =
    (scope || spaces.length === 0) && subfolders.length
      ? `<div class="panel" data-folder-panel>
  <table>
    <thead><tr><th>Folder</th><th style="text-align:right">Staches</th><th></th></tr></thead>
    <tbody>${folderRows}</tbody>
  </table>
</div>`
      : "";

  const crumbs = folder
    ? `<div class="crumbs"><a href="${escapeHtml(homeHref(scope))}">${
        currentSpace ? escapeHtml(currentSpace.name) : "Staches"
      }</a>${folderAncestors(folder)
        .map(
          (path) =>
            ` <span class="sep">/</span> <a href="${escapeHtml(homeHref(scope, path))}">${escapeHtml(folderName(path))}</a>`,
        )
        .join("")}</div>`
    : currentSpace
      ? `<div class="crumbs"><a href="/">All spaces</a> <span class="sep">/</span> <span>${escapeHtml(currentSpace.name)}</span></div>`
      : "";

  const heading = folder
    ? folderName(folder)
    : currentSpace
      ? currentSpace.name
      : spaces.length
        ? "All spaces"
        : "Staches";

  const empty = here.length || cards
    ? ""
    : `<div class="empty" data-empty>
  <p>${
    folder
      ? "No staches directly in this folder yet."
      : currentSpace
        ? subfolders.length
          ? "No staches at the root; open a folder above."
          : `No staches in ${escapeHtml(currentSpace.name)} yet.`
        : "No staches yet."
  }</p>
  <p style="margin-top:10px">Push one from a terminal with <code>stache push &lt;file&gt; --space ${escapeHtml(
    currentSpace?.id ?? "me",
  )}</code>.</p>
</div>`;

  const switcher =
    spaces.length > 0
      ? `<div class="spaces" data-spaces aria-label="Spaces">
  <a class="space-chip${currentSpace ? "" : " active"}" href="/">All spaces</a>
  ${spaces
    .map(
      (space) =>
        `<a class="space-chip${space.id === scope ? " active" : ""}" href="${escapeHtml(spaceHref(space.id))}" title="${escapeHtml(spaceSummary(space))}">${escapeHtml(space.name)} <span class="count">${counts.get(space.id) ?? 0}</span></a>`,
    )
    .join("\n  ")}
</div>`
      : "";

  const filter =
    visible.length > 3
      ? `<input type="search" placeholder="Filter all staches, any folder…" data-filter data-search="${admin ? "1" : "0"}" data-space="${escapeHtml(scope ?? "")}" aria-label="Filter staches">`
      : "";

  const newDoc = admin
    ? `<button class="btn" type="button" data-new-doc data-space="${escapeHtml(scope ?? "me")}" data-folder="${escapeHtml(folder)}">New doc</button>`
    : "";

  const searchLink = admin ? `<a class="btn ghost" href="/search${scope ? `?space=${encodeURIComponent(scope)}` : ""}">AI Search</a>` : "";

  const toolbar = newDoc || filter || searchLink ? `<div class="toolbar">${newDoc}${filter}${searchLink}</div>` : "";

  const spaceAdmin = admin ? renderSpaceAdmin(spaces, counts) : "";

  const folderDialog = admin
    ? `<dialog id="folder-dialog" data-space="${escapeHtml(scope ?? "")}">
  <form method="dialog" id="folder-form">
    <div class="modal-head">
      <h2>Move folder</h2>
      <button class="btn" type="button" data-close-folder>Close</button>
    </div>
    <div class="modal-body">
      <div class="field">
        <label for="folder-path">New path</label>
        <input id="folder-path" type="text" name="path" maxlength="256" placeholder="robots/vla" autocomplete="off">
      </div>
      <p style="margin:0;font-size:12px;color:var(--muted)">Renaming a folder moves every stache in it. Their URLs do not change, and a folder never leaves its space.</p>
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

  const body = `${switcher}
${crumbs}
<h1>${escapeHtml(heading)}</h1>
<p class="lede">Small artifacts, decks, PDFs and docs. Upload a file, get a URL. Every stache keeps a little state that a bot with a token can read.</p>
<p class="agent-hint">Agents: fetch <a href="/llms.txt">/llms.txt</a> for MCP, CLI, create/upload and auth, or connect MCP at <code>/mcp</code>; use <code>GET /api/spaces</code> then <code>GET /api/stashes?space=&lt;id&gt;</code> for the layout.</p>
${toolbar}
${folderPanel}
<div data-here>${cards}</div>
<div class="grid" data-search-results hidden>${distantCards}</div>
${empty}
${spaceAdmin}
${folderDialog}`;

  return html(page({ title: `${heading} · stache`, body, session }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
}

function renderSpaceAdmin(spaces: Space[], counts: Map<string, number>): string {
  if (spaces.length === 0) return "";
  const rows = spaces
    .map(
      (space) => `<tr data-space-row data-id="${escapeHtml(space.id)}" data-name="${escapeHtml(space.name)}" data-emails="${escapeHtml(space.access.emails.join(","))}" data-roles="${escapeHtml(space.access.roles.join(","))}" data-allow-public="${space.allowPublic ? "1" : "0"}" data-search-enabled="${space.search.enabled ? "1" : "0"}" data-search-status="${escapeHtml(space.search.status)}">
  <td><a href="${escapeHtml(spaceHref(space.id))}">${escapeHtml(space.name)}</a><br><span class="mono">${escapeHtml(space.id)}</span></td>
  <td>${escapeHtml(space.kind)}</td>
  <td>${escapeHtml(spaceSummary(space))}</td>
  <td style="text-align:right">${counts.get(space.id) ?? 0}</td>
  <td>${escapeHtml(space.search.enabled ? space.search.status : "off")}</td>
  <td style="text-align:right;white-space:nowrap">${
    space.kind === "personal"
      ? ""
      : `<button class="btn ghost" type="button" data-toggle-search="${escapeHtml(space.id)}" data-search-enabled="${space.search.enabled ? "1" : "0"}">${space.search.enabled ? "Disable search" : "Enable search"}</button>
         ${
           space.search.enabled
             ? `<button class="btn ghost" type="button" data-sync-search="${escapeHtml(space.id)}">Sync</button>`
             : ""
         }
         <button class="btn ghost" type="button" data-edit-space="${escapeHtml(space.id)}">Edit</button>
         <button class="btn danger" type="button" data-delete-space="${escapeHtml(space.id)}" data-count="${counts.get(space.id) ?? 0}">Delete</button>`
  }</td>
</tr>`,
    )
    .join("\n");

  return `<details class="panel" data-space-admin>
  <summary>Manage spaces</summary>
  <table>
    <thead><tr><th>Space</th><th>Kind</th><th>Access</th><th style="text-align:right">Staches</th><th>Search</th><th></th></tr></thead>
    <tbody>${rows}</tbody>
  </table>
  <form class="row" data-space-create style="margin-top:16px;align-items:flex-end">
    <div class="field"><label for="space-id">Slug (optional)</label><input id="space-id" type="text" name="id" maxlength="64" placeholder="1984" autocomplete="off"></div>
    <div class="field"><label for="space-name">Name</label><input id="space-name" type="text" name="name" maxlength="80" placeholder="Team" required></div>
    <div class="field" style="flex:1"><label for="space-emails">Emails / globs</label><input id="space-emails" type="text" name="emails" placeholder="*@example.com" autocomplete="off"></div>
    <label style="display:flex;align-items:center;gap:6px;margin-bottom:9px"><input type="checkbox" name="allowPublic" checked> public links</label>
    <button class="btn" type="submit">Create space</button>
    <span class="status" data-space-status></span>
  </form>
</details>

<dialog id="space-dialog">
  <form method="dialog" id="space-form">
    <div class="modal-head">
      <h2>Edit space</h2>
      <button class="btn" type="button" data-close-space>Close</button>
    </div>
    <div class="modal-body">
      <div class="field">
        <label for="space-edit-name">Name</label>
        <input id="space-edit-name" type="text" name="name" maxlength="80" autocomplete="off">
      </div>
      <div class="field">
        <label for="space-edit-emails">Emails / globs (comma separated)</label>
        <input id="space-edit-emails" type="text" name="emails" autocomplete="off">
      </div>
      <label style="display:flex;align-items:center;gap:6px"><input type="checkbox" name="allowPublic"> allow public links</label>
    </div>
    <div class="modal-foot">
      <span class="status" id="space-status"></span>
      <div style="display:flex;gap:8px">
        <button class="btn" type="button" data-close-space>Cancel</button>
        <button class="btn primary" type="submit">Save</button>
      </div>
    </div>
  </form>
</dialog>`;
}
