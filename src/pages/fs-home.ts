import type { Env } from "../env";
import type { Identity, StashShare } from "../../shared/types";
import { escapeHtml, html } from "../http";
import { accessAllows, describeAccess } from "../../shared/permissions";
import {
  fsListDir,
  listShares,
  normalizeFsPath,
  type FsEntry,
} from "../fs";
import { PAGE_CSP, page } from "./layout";

function fsHref(path: string): string {
  const clean = path ? `/${path.replace(/^\/+|\/+$/g, "")}` : "/";
  return clean === "/" ? "/" : `/?path=${encodeURIComponent(clean)}`;
}

function crumbs(path: string): string {
  const parts = path ? path.split("/") : [];
  const links = [`<a href="/">/</a>`];
  let current = "";
  for (const part of parts) {
    current = current ? `${current}/${part}` : part;
    links.push(`<span class="sep">/</span><a href="${fsHref(current)}">${escapeHtml(part)}</a>`);
  }
  return links.join(" ");
}

function formatSize(size?: number): string {
  if (size === undefined) return "";
  if (size < 1024) return `${size} B`;
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KiB`;
  return `${(size / 1024 / 1024).toFixed(1)} MiB`;
}

function shareLink(share: StashShare): string {
  return `<a class="badge public" href="/s/${encodeURIComponent(share.slug)}/" title="${escapeHtml(describeAccess(share.access))}">/s/${escapeHtml(share.slug)}/</a>`;
}

function shareForFile(path: string, shares: StashShare[]): { share: StashShare; relative: string } | null {
  const matches = shares.filter(
    (share) => share.path === "" || path === share.path || path.startsWith(`${share.path}/`),
  );
  matches.sort((a, b) => b.path.length - a.path.length);
  const share = matches[0];
  if (!share) return null;
  const relative = share.path ? path.slice(share.path.length + 1) : path;
  return { share, relative };
}

function renderRows(
  path: string,
  entries: FsEntry[],
  shares: StashShare[],
): string {
  const byPath = new Map(shares.map((share) => [share.path, share]));
  const dirs = entries.filter((entry) => entry.type === "dir");
  const files = entries.filter((entry) => entry.type === "file");
  const rows: string[] = [];
  for (const entry of dirs) {
    const share = byPath.get(entry.path);
    const name = escapeHtml(entry.name);
    const shareBadge = share ? ` ${shareLink(share)}` : "";
    const action = share
      ? `<button class="btn ghost" type="button" data-fs-unshare="${escapeHtml(entry.path)}">Unshare</button>`
      : `<button class="btn ghost" type="button" data-fs-share-dir="${escapeHtml(entry.path)}">Share</button>`;
    rows.push(`<tr>
  <td><a class="folder" href="${fsHref(entry.path)}">${name}/</a>${shareBadge}</td>
  <td class="mono">Folder</td>
  <td style="text-align:right;color:var(--muted)">—</td>
  <td style="text-align:right;white-space:nowrap">${action} <button class="btn ghost" type="button" data-fs-delete="${escapeHtml(entry.path)}" data-fs-kind="dir">Delete</button></td>
</tr>`);
  }
  for (const entry of files) {
    const inShare = shareForFile(entry.path, shares);
    const href = inShare
      ? `/s/${encodeURIComponent(inShare.share.slug)}/${inShare.relative.split("/").map(encodeURIComponent).join("/")}`
      : `/api/fs/file?path=${encodeURIComponent(`/${entry.path}`)}`;
    rows.push(`<tr>
  <td><a href="${escapeHtml(href)}">${escapeHtml(entry.name)}</a></td>
  <td class="mono">${escapeHtml(entry.contentType ?? "file")}</td>
  <td style="text-align:right;color:var(--muted)">${escapeHtml(formatSize(entry.size))}</td>
  <td style="text-align:right;white-space:nowrap"><button class="btn ghost" type="button" data-fs-delete="${escapeHtml(entry.path)}" data-fs-kind="file">Delete</button></td>
</tr>`);
  }
  void path;
  return rows.join("\n");
}

export async function renderFsHome(
  env: Env,
  session: Identity,
  admin: boolean,
  rawPath: string | null,
): Promise<Response> {
  const shares = await listShares(env);
  if (!admin) {
    const visible = shares.filter((share) => accessAllows(share.access, session));
    const body = `<h1>Shared staches</h1>
<p class="lede">Signed in as ${escapeHtml(session.email)}. The admin filesystem is available to admins only.</p>
${
  visible.length === 0
    ? `<div class="empty">No shared staches are available to your account yet.</div>`
    : `<div class="panel"><table><thead><tr><th>Stache</th><th>Path</th><th>Access</th></tr></thead><tbody>${visible
        .map(
          (share) =>
            `<tr><td><a class="folder" href="/s/${encodeURIComponent(share.slug)}/">${escapeHtml(share.title || share.slug)}</a></td><td class="mono">${escapeHtml(share.path ? `/${share.path}` : "/")}</td><td class="mono">${escapeHtml(describeAccess(share.access))}</td></tr>`,
        )
        .join("")}</tbody></table></div>`
}`;
    const response = html(page({ title: "Stache", body, session }), {
      headers: { "content-security-policy": PAGE_CSP },
    });
    response.headers.set("vary", "Accept");
    return response;
  }

  const path = normalizeFsPath(rawPath ?? "/", { allowRoot: true });
  if (path === null) {
    return html(page({ title: "Bad path · stache", body: `<h1>Bad path</h1><p class="lede">That filesystem path is not valid.</p>`, session }), {
      status: 400,
      headers: { "content-security-policy": PAGE_CSP },
    });
  }
  let entries: FsEntry[];
  try {
    entries = await fsListDir(env, path);
  } catch {
    return html(
      page({
        title: "Not found · stache",
        body: `<h1>Not found</h1><p class="lede">No directory at <code>${escapeHtml(fsHref(path))}</code>.</p>`,
        session,
      }),
      { status: 404, headers: { "content-security-policy": PAGE_CSP } },
    );
  }
  const currentShare = shares.find((share) => share.path === path) ?? null;
  const rows = renderRows(path, entries, shares);
  const displayPath = path ? `/${path}` : "/";
  const sharePanel = currentShare
    ? `<div class="panel">
  <h2>Shared as <a href="/s/${encodeURIComponent(currentShare.slug)}/">/s/${escapeHtml(currentShare.slug)}/</a></h2>
  <p>Path <code>${escapeHtml(displayPath)}</code> — ${escapeHtml(describeAccess(currentShare.access))}. Entire subtree is available to this share; subdirectories cannot be separately shared.</p>
  <div class="toolbar" style="margin:12px 0 0">
    <a class="btn" href="/s/${encodeURIComponent(currentShare.slug)}/">Open stache</a>
    ${currentShare.kind === "app" ? "" : `<span class="status">kind ${escapeHtml(currentShare.kind)}</span>`}
    <button class="btn ghost" type="button" data-fs-unshare="${escapeHtml(path)}">Unshare</button>
  </div>
</div>`
    : `<div class="panel">
  <h2>Share this directory as a stache</h2>
  <p>Sharing makes <code>${escapeHtml(displayPath)}</code> and everything beneath it available at <code>/s/&lt;slug&gt;/</code> with one access rule. Subdirectories inside a shared directory are not separate staches.</p>
  <form class="row" data-fs-share style="margin-top:12px;align-items:flex-end">
    <div class="field"><label for="share-slug">Slug (optional)</label><input id="share-slug" type="text" name="slug" maxlength="64" placeholder="q4-review"></div>
    <div class="field" style="flex:1;min-width:200px"><label for="share-title">Title</label><input id="share-title" type="text" name="title" maxlength="120" placeholder="${escapeHtml(path.split("/").pop() || "Files")}"></div>
    <label style="display:flex;align-items:center;gap:6px;margin:0 0 10px"><input type="checkbox" name="public"> public</label>
    <button class="btn" type="submit">Share</button>
    <span class="status" data-fs-share-status></span>
  </form>
</div>`;

  const body = `<div class="crumbs">${crumbs(path)}</div>
<h1>${escapeHtml(path ? (path.split("/").pop() ?? path) : "Filesystem")}</h1>
<p class="lede">Admin filesystem rooted at the bucket. Every admin has full access; share any directory to publish it and everything inside it as a stache.</p>
<div class="panel">
  <form class="row" data-fs-mkdir style="margin-bottom:14px;align-items:flex-end">
    <div class="field" style="flex:1;min-width:220px"><label for="fs-mkdir-path">New directory</label><input id="fs-mkdir-path" type="text" name="name" placeholder="reports/q4"></div>
    <button class="btn ghost" type="submit">Create folder</button>
    <span class="status" data-fs-mkdir-status></span>
  </form>
  <form class="row" data-fs-upload style="margin-bottom:14px;align-items:flex-end">
    <div class="field" style="flex:1;min-width:220px"><label for="fs-upload-file">Upload files</label><input id="fs-upload-file" type="file" name="files" multiple></div>
    <button class="btn ghost" type="submit">Upload</button>
    <span class="status" data-fs-upload-status></span>
  </form>
  <table>
    <thead><tr><th>Name</th><th>Type</th><th style="text-align:right">Size</th><th></th></tr></thead>
    <tbody>${rows || '<tr><td colspan="4" style="color:var(--muted)">Empty directory.</td></tr>'}</tbody>
  </table>
</div>
${sharePanel}
<p class="agent-hint">Agents: use MCP filesystem tools (<code>ls</code>, <code>read_file</code>, <code>write_file</code>, <code>mkdir</code>, <code>mv</code>, <code>cp</code>, <code>rm</code>) plus <code>share_directory</code>; CLI <code>stache ls /</code>, <code>stache share /path</code>. Guide: <a href="/llms.txt">/llms.txt</a>.</p>`;

  const response = html(page({ title: `${path ? `/${path}` : "/"} · files · stache`, body, session, wide: true }), {
    headers: { "content-security-policy": PAGE_CSP },
  });
  response.headers.set("vary", "Accept");
  return response;
}
