---
name: stache-apps
description: Build zero-build, single-file interactive HTML + SQLite apps hosted on Stache (/s/<bucket>/<dir>/index.html) using Stache's same-origin SQLite, filesystem, and access APIs.
---

# Building Interactive HTML + SQLite Apps on Stache

Stache turns any folder containing a single `index.html` and a `*.sqlite` database into a live, authenticated, multi-user web app at `/s/<bucket>/<dir>/`. Both humans (in the browser) and AI agents (via MCP or HTTP) read and write the exact same SQLite file.

Use this guide whenever you build a CRM, tracker, directory, dashboard, editorial calendar, inventory, or interactive data viewer in Stache.

---

## 1. The Stache App Contract (Non-Negotiable Rules)

1. **Zero build step, zero external dependencies.** Put everything in one self-contained `index.html` (`<style>` + HTML + `<script>`) next to `data.sqlite` (or `<domain>.sqlite`). Do **not** pull React, Tailwind, Bootstrap, Google Fonts, or CDN scripts—nothing external can break under CSP or go stale.
2. **Self-discover `BUCKET` and `DIR` from `location.pathname`.** Never hardcode `/team/...` in JavaScript. Parse `/s/<bucket>/<dir>/` at runtime so the app keeps working if moved or copied to another folder or bucket.
3. **Use Stache's same-origin APIs directly.** Pages hosted on Stache's content origin automatically send the viewer's auth cookie to:
   - `POST /api/fs/sqlite/query` — read-only SQL (`{ bucket, path, sql, params, max_rows }`)
   - `POST /api/fs/sqlite/exec` — transactional writes (`{ bucket, path, sql, params, expected_sha256, foreign_keys? }`)
   - `POST /api/fs/sqlite/batch` — multiple parameterized statements in one atomic transaction (`{ bucket, path, statements: [{sql, params}], expected_sha256?, foreign_keys? }`); supports `RETURNING`
   - `GET /api/fs/sqlite/schema?bucket=<bucket>&path=<path>` — one-call schema metadata (tables, columns, PKs, FKs, indexes, row counts, `user_version`)
   - `GET /api/access?bucket=<bucket>&path=<dir>` — returns `{ canRead, canWrite, isAdmin }`
   - `GET /api/fs/list`, `GET|PUT /api/fs/file`, `DELETE /api/fs` — optional file/asset helpers (`GET /api/fs/file` streams exact raw bytes for downloads)
   - `GET /api/fs/watch?bucket=<bucket>&path=<dir>` — Server-Sent Events stream of file/SQLite changes under a path
4. **Send `X-Stache-CSRF: 1` on every mutating request** (`sqlite/exec`, `sqlite/batch`, `PUT`, `POST` mutations, `DELETE`). Read-only `sqlite/query`, `sqlite/schema`, and `GET` calls do not need it.
5. **Never send `BEGIN`, `COMMIT`, or `ROLLBACK` to `sqlite/exec` or `sqlite/batch`.** Stache already wraps every call in an automatic transaction.
6. **Use optimistic locking (`expected_sha256`) and prefer row-level locking with `sqlite/batch`.** Store the `sha256` returned by `sqlite/query` / `sqlite/exec` / `sqlite/batch`, pass it as `expected_sha256` on writes, and on `409 Conflict` reload fresh data and show a clear toast. For concurrent edits to different rows, prefer a batch with `UPDATE ... WHERE id = ? AND version = ? RETURNING *` and no whole-file `expected_sha256`: conflicting edits to the *same* row update 0 rows and can be surfaced cleanly without blocking unrelated edits.
7. **Degrade cleanly to read-only.** Call `/api/access` on boot. Hide add/edit/delete controls when `!state.canWrite` so read-only share viewers get a clean, polished experience with no broken buttons.
8. **Never use `alert()`, `confirm()`, or `prompt()`.** Use custom inline modals and bottom-right toast notifications (included in the starter kit below).
9. **Subscribe to live updates.** Open an `EventSource` on `/api/fs/watch` for your folder and refresh when an event's `sha256` differs from your local state (included in the starter kit below).

### Raw file downloads

Files stored in a bucket can be downloaded raw, byte-for-byte over HTTP—don't try to reconstruct binary/large downloads from rendered viewer HTML or from MCP `read_file` text JSON.

- `GET /api/fs/file?bucket=<bucket>&path=<path>` (and `HEAD`) streams the exact file bytes with its `Content-Type`, `ETag`, `Range`, and conditional-request support. Include `Authorization: Bearer <token>` for private paths, or use the content-origin view/session cookie automatically inside a hosted app; public shares on the content origin need no auth.
- `GET /s/<bucket>/<path>?raw=1` also serves raw bytes for shared viewer paths on the content origin (read access rules apply; public shares require `?share=<token>` or the share cookie set by visiting the tokenized link). On split-origin deployments the shell origin's `/s/...?raw=1` redirects to the content origin; follow redirects or use `/api/fs/file`.
- For direct downloads in an app, link to `/api/fs/file?bucket=...&path=...` with an HTML `download` attribute (or `fetch()` it as a blob). URL-encode the path query parameter.
- For agents, prefer raw HTTP downloads for large or binary files; MCP `read_file` returns file content as JSON text and works best for text files or line pagination.

### Directory sync for agents

For editing a whole folder locally, use the zero-dependency Node helper served at `GET /cli` (save as `stache.mjs`): `stache clone <bucket>:/<path> ./dir`, edit files locally, `stache status`, and `stache push -m "message"`. If upstream changed, `push` fails (`409`) so you must `stache pull` to merge upstream first (same-file conflicts are saved as `<file>.remote` and block `push` until merged and deleted). Under the hood this uses `GET /api/fs/tree` (recursive file manifest + `revision`) and `POST /api/fs/sync` (atomic `put`/`delete` delta guarded by `expected_revision`). It respects shares, token bucket/path scopes, and read-only scopes just like other FS APIs.

---

## 2. Data Modeling Rules (Human + Agent Friendly)

- **SQLite is the single source of truth.** Do not maintain parallel CSV files that drift out of sync. Provide a client-side **Export CSV** button for the current filtered view instead.
- **No hardcoded domain lists in JS.** Put team members, statuses, or categories in a lookup table (e.g. `partners (name PRIMARY KEY, email, active INTEGER DEFAULT 1, sort_order INTEGER DEFAULT 0)`) so deactivating or adding someone never requires editing `index.html`.
- **Separate provenance from human notes.** Keep bulk-import metadata in `import_notes TEXT` and keep `notes` / `context` strictly for real human/agent notes.
- **Add SQL views and constraints.** Define clean `CREATE VIEW`s for common agent queries (automatically filtering `active = 1` where appropriate) and partial unique indexes (e.g. `CREATE UNIQUE INDEX ... ON contacts (org_id, lower(trim(email))) WHERE email IS NOT NULL AND trim(email) != ''`).
- **Foreign keys are enforced by default.** Declare `REFERENCES` constraints and let SQLite reject orphans. Only pass `foreign_keys: false` for an explicit table-rebuild migration, then re-enable and run `PRAGMA foreign_key_check`.
- **Audit actor attribution with triggers.** Stache exposes read-only SQL functions `stache_actor()` (verified email) and `stache_actor_via()` (`cookie`, `bearer`, `view`, `dev`) on every SQLite connection. Use an `AFTER INSERT/UPDATE/DELETE` trigger to write tamper-proof `audit_log` rows with the real human or agent identity.
- **Version migrations.** Store the schema version in `PRAGMA user_version` and apply numbered migrations transactionally (for example via `sqlite/batch` or one `sqlite/exec` call).
- **Load in parallel, filter in memory.** For apps with up to a few thousand rows, fetch the main tables in one `Promise.all([...])` and build `Map` indexes in memory so search, filter chips, sorting, and tab switches run at 0ms latency.

---

## 3. UI & Design Principles

- **Commit to a tight `:root` token system** (3 dark neutral surface tiers, hairline borders, muted secondary text, 1 accent color, semantic status pills). Do not invent random hex codes mid-file.
- **Typography discipline:** System UI stack, `font-variant-numeric: tabular-nums` on every count/date/metric, uppercase tracked micro-labels (`11px`, `letter-spacing: 0.04em`) for table headers and section titles.
- **Product layout, not a vertical wall of divs:**
  1. Slim sticky `.topbar` with brand mark, segmented view tabs with live counts, read/write status pill, and primary action button.
  2. Compact `.toolbar` with search input (`/` shortcut), filter pill chips, select dropdowns, and CSV export.
  3. Sticky-header `.grid` table showing only the **4–5 highest-signal columns**.
  4. **Slide-over `.drawer`** on row click for full details, related records, inline edits, and secondary metadata.
  5. Custom `.modal-backdrop` / `.modal` for create/edit/delete flows and `.toast` for feedback.

---

## 4. Copy-Pasteable Starter Kit (`index.html`)

Adapt the schema, columns, tabs, and modals below to your domain. Keep the `:root` tokens, layout primitives, and Stache API harness intact.

```html
<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Stache App</title>
<style>
  :root {
    --bg: #0c0e13;
    --bg-elev: #12151d;
    --bg-card: #161a24;
    --bg-hover: #1c2130;
    --bg-input: #0f1219;
    --border: rgba(255, 255, 255, 0.08);
    --border-strong: rgba(255, 255, 255, 0.14);
    --text: #e7ebf3;
    --text-muted: #939db0;
    --text-dim: #667085;
    --accent: #6d8dff;
    --accent-soft: rgba(109, 141, 255, 0.14);
    --accent-border: rgba(109, 141, 255, 0.35);
    --green: #34d399;
    --green-soft: rgba(52, 211, 153, 0.13);
    --amber: #fbbf24;
    --amber-soft: rgba(251, 191, 36, 0.14);
    --red: #f87171;
    --red-soft: rgba(248, 113, 113, 0.14);
    --radius: 10px;
    --radius-sm: 7px;
    --font: -apple-system, BlinkMacSystemFont, "Inter", "Segoe UI", Roboto, sans-serif;
    --mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  }

  * { box-sizing: border-box; }
  html, body { height: 100%; margin: 0; background: var(--bg); color: var(--text); font-family: var(--font); font-size: 13.5px; line-height: 1.45; -webkit-font-smoothing: antialiased; }
  a { color: var(--accent); text-decoration: none; }
  a:hover { text-decoration: underline; }
  button, input, select, textarea { font: inherit; color: inherit; }

  .app { display: flex; flex-direction: column; height: 100vh; overflow: hidden; }

  /* Header */
  .topbar { display: flex; align-items: center; justify-content: space-between; gap: 14px; padding: 12px 20px; border-bottom: 1px solid var(--border); background: var(--bg-elev); flex-shrink: 0; flex-wrap: wrap; }
  .brand { display: flex; align-items: center; gap: 10px; }
  .brand-mark { width: 28px; height: 28px; border-radius: 8px; background: linear-gradient(135deg, #6d8dff 0%, #3b5bdb 100%); display: grid; place-items: center; font-weight: 700; font-size: 12px; color: #fff; }
  .brand-title { font-weight: 650; font-size: 15px; letter-spacing: -0.01em; }
  .top-actions { display: flex; align-items: center; gap: 8px; }

  /* Segmented tabs */
  .seg { display: inline-flex; background: var(--bg-input); border: 1px solid var(--border); border-radius: 9px; padding: 3px; gap: 2px; }
  .seg button { border: 0; background: transparent; color: var(--text-muted); padding: 5px 12px; border-radius: 6px; font-weight: 500; font-size: 12.5px; cursor: pointer; display: inline-flex; align-items: center; gap: 6px; }
  .seg button:hover { color: var(--text); }
  .seg button.active { background: var(--bg-hover); color: var(--text); box-shadow: 0 1px 2px rgba(0,0,0,0.3); }
  .seg .count { font-size: 11px; color: var(--text-dim); background: rgba(255,255,255,0.05); padding: 1px 6px; border-radius: 999px; font-variant-numeric: tabular-nums; }

  /* Buttons & badges */
  .pill-badge { font-size: 11.5px; padding: 4px 9px; border-radius: 999px; font-weight: 500; border: 1px solid var(--border); color: var(--text-muted); background: var(--bg-input); display: inline-flex; align-items: center; gap: 5px; }
  .pill-badge.rw { color: var(--green); border-color: rgba(52, 211, 153, 0.25); background: var(--green-soft); }
  .pill-badge .dot { width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
  .btn { border: 1px solid var(--border-strong); background: var(--bg-card); color: var(--text); padding: 6px 12px; border-radius: var(--radius-sm); font-size: 12.5px; font-weight: 500; cursor: pointer; display: inline-flex; align-items: center; gap: 6px; }
  .btn:hover { background: var(--bg-hover); border-color: rgba(255,255,255,0.2); }
  .btn.primary { background: var(--accent); border-color: var(--accent); color: #091020; font-weight: 600; }
  .btn.primary:hover { filter: brightness(1.08); }
  .btn.danger { color: var(--red); border-color: rgba(248, 113, 113, 0.28); background: var(--red-soft); }
  .btn.ghost { border-color: transparent; background: transparent; color: var(--text-muted); }
  .btn.ghost:hover { background: var(--bg-hover); color: var(--text); }
  .btn.sm { padding: 4px 9px; font-size: 12px; }

  /* Toolbar */
  .toolbar { display: flex; align-items: center; gap: 10px; padding: 10px 20px; border-bottom: 1px solid var(--border); background: var(--bg); flex-shrink: 0; flex-wrap: wrap; }
  .search-wrap { position: relative; flex: 1 1 240px; max-width: 360px; }
  .search-wrap input { width: 100%; background: var(--bg-input); border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 7px 10px; font-size: 13px; outline: none; }
  .search-wrap input:focus { border-color: var(--accent-border); }
  .chip { border: 1px solid var(--border); background: var(--bg-elev); color: var(--text-muted); padding: 5px 10px; border-radius: 999px; font-size: 12px; cursor: pointer; }
  .chip.active { background: var(--accent-soft); color: #b7c8ff; border-color: var(--accent-border); }
  .toolbar-meta { margin-left: auto; font-size: 12px; color: var(--text-dim); font-variant-numeric: tabular-nums; }

  /* Split layout: table + slide-over drawer */
  .main { display: flex; flex: 1; min-height: 0; overflow: hidden; }
  .content { flex: 1; min-width: 0; overflow: auto; }
  table.grid { width: 100%; border-collapse: collapse; }
  table.grid thead th { position: sticky; top: 0; z-index: 2; background: var(--bg-elev); text-align: left; font-size: 11.5px; font-weight: 600; color: var(--text-muted); text-transform: uppercase; letter-spacing: 0.04em; padding: 9px 14px; border-bottom: 1px solid var(--border); white-space: nowrap; }
  table.grid tbody tr { border-bottom: 1px solid rgba(255,255,255,0.045); cursor: pointer; }
  table.grid tbody tr:hover { background: var(--bg-hover); }
  table.grid tbody tr.selected { background: var(--accent-soft); }
  table.grid tbody td { padding: 10px 14px; vertical-align: middle; font-variant-numeric: tabular-nums; }

  .drawer { width: 440px; max-width: 100%; border-left: 1px solid var(--border); background: var(--bg-elev); display: flex; flex-direction: column; flex-shrink: 0; }
  .drawer.hidden { display: none; }
  .drawer-head { padding: 16px 18px 14px; border-bottom: 1px solid var(--border); display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
  .drawer-body { flex: 1; overflow: auto; padding: 16px 18px 28px; display: flex; flex-direction: column; gap: 16px; }
  .card { background: var(--bg-card); border: 1px solid var(--border); border-radius: var(--radius); padding: 12px; }

  /* Modal & Toast */
  .modal-backdrop { position: fixed; inset: 0; z-index: 40; background: rgba(0,0,0,0.62); display: none; align-items: center; justify-content: center; padding: 16px; }
  .modal-backdrop.open { display: flex; }
  .modal { width: 100%; max-width: 520px; background: var(--bg-elev); border: 1px solid var(--border-strong); border-radius: 12px; overflow: hidden; box-shadow: 0 20px 50px rgba(0,0,0,0.55); }
  .modal-head { padding: 14px 18px; border-bottom: 1px solid var(--border); display: flex; align-items: center; justify-content: space-between; font-weight: 600; }
  .modal-body { padding: 16px 18px; display: flex; flex-direction: column; gap: 12px; max-height: 70vh; overflow: auto; }
  .modal-foot { padding: 12px 18px; border-top: 1px solid var(--border); display: flex; justify-content: flex-end; gap: 8px; }
  .field { display: flex; flex-direction: column; gap: 4px; }
  .field label { font-size: 11.5px; color: var(--text-muted); font-weight: 500; }
  .field input, .field textarea, .field select { width: 100%; background: var(--bg-input); border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 7px 9px; font-size: 13px; outline: none; }
  .field input:focus, .field textarea:focus, .field select:focus { border-color: var(--accent-border); }

  .toast { position: fixed; right: 18px; bottom: 18px; z-index: 50; background: var(--bg-card); border: 1px solid var(--border-strong); color: var(--text); padding: 9px 14px; border-radius: 9px; font-size: 12.5px; box-shadow: 0 10px 30px rgba(0,0,0,0.45); opacity: 0; transform: translateY(8px); pointer-events: none; transition: all 0.16s ease; }
  .toast.show { opacity: 1; transform: translateY(0); }

  @media (max-width: 860px) { .drawer { position: absolute; inset: 0; width: 100%; z-index: 10; } }
</style>
</head>
<body>
<div class="app">
  <header class="topbar">
    <div class="brand">
      <div class="brand-mark">A</div>
      <div class="brand-title">My Stache App</div>
    </div>
    <div class="top-actions">
      <span class="pill-badge" id="modeBadge"><span class="dot"></span><span>Read-only</span></span>
      <button class="btn sm" id="btnExport">Export CSV</button>
      <button class="btn primary sm" id="btnNew" style="display:none">+ New</button>
    </div>
  </header>

  <div class="toolbar">
    <div class="search-wrap"><input id="searchInput" placeholder="Search… (press /)" /></div>
    <div class="toolbar-meta" id="metaCount">0 items</div>
  </div>

  <div class="main">
    <div class="content">
      <table class="grid">
        <thead><tr><th>Name</th><th>Status</th><th>Updated</th></tr></thead>
        <tbody id="tableBody"></tbody>
      </table>
    </div>
    <aside class="drawer hidden" id="drawer">
      <div class="drawer-head">
        <div id="drawerTitle" style="font-weight:650;font-size:16px"></div>
        <button class="btn ghost sm" id="btnCloseDrawer">✕</button>
      </div>
      <div class="drawer-body" id="drawerBody"></div>
    </aside>
  </div>
</div>

<div class="modal-backdrop" id="modalBackdrop">
  <div class="modal">
    <div class="modal-head"><span id="modalTitle"></span><button class="btn ghost sm" id="btnCloseModal">✕</button></div>
    <div class="modal-body" id="modalBody"></div>
    <div class="modal-foot" id="modalFoot"></div>
  </div>
</div>
<div class="toast" id="toast"></div>

<script>
(() => {
  // 1. Self-discover bucket and directory from /s/<bucket>/<dir>/
  const parts = location.pathname.replace(/^\/+|\/+$/g, "").split("/");
  const BUCKET = parts[0] === "s" && parts[1] ? decodeURIComponent(parts[1]) : "team";
  const segs = parts[0] === "s" ? parts.slice(2).map(decodeURIComponent) : [];
  if (segs.length && segs[segs.length - 1].endsWith(".html")) segs.pop();
  const DIR = segs.length ? "/" + segs.join("/") : "/";
  const DB_PATH = (DIR === "/" ? "" : DIR) + "/data.sqlite";

  const state = { canWrite: false, sha256: null, rows: [], search: "", selectedId: null };
  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

  let toastTimer = null;
  function toast(msg) {
    const t = $("toast");
    t.textContent = msg;
    t.classList.add("show");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.remove("show"), 2600);
  }

  // 2. Stache same-origin SQLite & Access helpers
  async function sqlQuery(sql, params = [], max_rows = 2500) {
    const res = await fetch("/api/fs/sqlite/query", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ bucket: BUCKET, path: DB_PATH, sql, params, max_rows }),
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.message || data.error || `Query failed (${res.status})`);
    if (data.sha256) state.sha256 = data.sha256;
    const cols = data.columns || [];
    return (data.rows || []).map((r) => Object.fromEntries(cols.map((c, i) => [c, r[i]])));
  }

  async function sqlExec(sql, params = []) {
    const res = await fetch("/api/fs/sqlite/exec", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Stache-CSRF": "1" },
      body: JSON.stringify({ bucket: BUCKET, path: DB_PATH, sql, params, expected_sha256: state.sha256 || undefined }),
    });
    const data = await res.json();
    if (res.status === 409) {
      toast("Data changed remotely — refreshing…");
      await loadAll();
      throw new Error("Conflict: database was updated elsewhere; refreshed.");
    }
    if (!res.ok) throw new Error(data.message || data.error || `Write failed (${res.status})`);
    if (data.sha256) state.sha256 = data.sha256;
    return data;
  }

  async function sqlBatch(statements, expectedSha = state.sha256) {
    const res = await fetch("/api/fs/sqlite/batch", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Stache-CSRF": "1" },
      body: JSON.stringify({ bucket: BUCKET, path: DB_PATH, statements, expected_sha256: expectedSha || undefined }),
    });
    const data = await res.json();
    if (res.status === 409) {
      toast("Data changed remotely — refreshing…");
      await loadAll();
      throw new Error("Conflict: database was updated elsewhere; refreshed.");
    }
    if (!res.ok) throw new Error(data.message || data.error || `Batch failed (${res.status})`);
    if (data.sha256) state.sha256 = data.sha256;
    return data;
  }

  async function checkAccess() {
    try {
      const res = await fetch(`/api/access?bucket=${encodeURIComponent(BUCKET)}&path=${encodeURIComponent(DIR)}`);
      if (!res.ok) return;
      const data = await res.json();
      state.canWrite = Boolean(data.canWrite);
      const badge = $("modeBadge");
      badge.className = "pill-badge" + (state.canWrite ? " rw" : "");
      badge.innerHTML = `<span class="dot"></span><span>${state.canWrite ? "Editable" : "Read-only"}</span>`;
      $("btnNew").style.display = state.canWrite ? "" : "none";
    } catch {}
  }

  function exportCSV(filename, cols, rows) {
    const csvCell = (v) => `"${String(v ?? "").replace(/"/g, '""')}"`;
    const lines = [cols.map(csvCell).join(","), ...rows.map((r) => cols.map((c) => csvCell(r[c])).join(","))];
    const blob = new Blob([lines.join("\n")], { type: "text/csv;charset=utf-8" });
    const a = Object.assign(document.createElement("a"), { href: URL.createObjectURL(blob), download: filename });
    a.click();
    URL.revokeObjectURL(a.href);
  }

  // 3. Replace loadAll() and render() with your domain tables and views
  async function loadAll() {
    state.rows = await sqlQuery("SELECT id, name, status, updated_at FROM items ORDER BY updated_at DESC");
    render();
  }

  function render() {
    const q = state.search.trim().toLowerCase();
    const visible = q ? state.rows.filter((r) => `${r.name} ${r.status}`.toLowerCase().includes(q)) : state.rows;
    $("metaCount").textContent = `${visible.length.toLocaleString()} items`;
    $("tableBody").innerHTML = visible.map((r) => `
      <tr data-id="${esc(r.id)}" class="${r.id === state.selectedId ? "selected" : ""}">
        <td><strong>${esc(r.name)}</strong></td>
        <td>${esc(r.status)}</td>
        <td>${esc(r.updated_at || "")}</td>
      </tr>
    `).join("") || `<tr><td colspan="3" style="color:var(--text-dim);padding:24px">No matching items.</td></tr>`;
  }

  // 4. Keyboard shortcuts & events
  $("searchInput").addEventListener("input", (e) => { state.search = e.target.value; render(); });
  $("btnCloseDrawer").addEventListener("click", () => { state.selectedId = null; $("drawer").classList.add("hidden"); render(); });
  $("btnCloseModal").addEventListener("click", () => $("modalBackdrop").classList.remove("open"));
  $("btnExport").addEventListener("click", () => exportCSV("export.csv", ["id", "name", "status", "updated_at"], state.rows));
  document.addEventListener("keydown", (e) => {
    if (e.key === "/" && !/INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName)) { e.preventDefault(); $("searchInput").focus(); }
    if (e.key === "Escape") { $("modalBackdrop").classList.remove("open"); $("drawer").classList.add("hidden"); }
  });

  // 5. Live multiplayer sync: refresh when a human or agent writes to this folder/DB
  let refreshTimer = null;
  const live = new EventSource(`/api/fs/watch?bucket=${encodeURIComponent(BUCKET)}&path=${encodeURIComponent(DIR)}`);
  live.addEventListener("change", (ev) => {
    try {
      const change = JSON.parse(ev.data);
      if (change.sha256 && change.sha256 === state.sha256) return;
      if (document.querySelector(".modal-backdrop.open")) return;
      clearTimeout(refreshTimer);
      refreshTimer = setTimeout(async () => {
        await loadAll().catch(() => {});
        toast("Updated live");
      }, 120);
    } catch {}
  });

  (async () => {
    await checkAccess();
    await loadAll().catch((err) => toast(err.message));
  })();
})();
</script>
</body>
</html>
```

---

## 5. Verification Checklist Before Sharing

1. Confirm the SQLite database exists at `<dir>/<name>.sqlite` and queries cleanly via `sqlite_query` (inspect it with `sqlite_schema` if unsure).
2. Confirm `index.html` contains **zero** hardcoded bucket/path strings, **zero** external CDN `<script>`/`<link>` tags, and **zero** `alert`/`confirm`/`prompt` calls.
3. Confirm every write sends `X-Stache-CSRF: 1` (plus `expected_sha256` for whole-file CAS or `WHERE version=?` row-level locking), contains no `BEGIN`/`COMMIT`/`ROLLBACK`, and listens to `/api/fs/watch` for live updates.
4. Share the folder via `share_directory` (setting `access.write: true` if non-admin viewers should edit) and give the user the canonical URL from the response `url` field (path-based; resolve against the server origin): `/s/<bucket>/<dir>/?share=<token>` for public shares (the 12-char base36 token prevents enumeration and sets a cookie for relative assets/API calls). To expose only one file (for example a standalone Markdown report), call `share_directory` with a file path or the `file` argument; siblings stay private. Shares are additive grants, so a single-file share and an overlapping folder share can coexist; to upgrade a file share to its containing folder without breaking its existing link/token, call `expand_share`. Omit `slug` — Stache auto-generates one with a 12-char base36 suffix; set it only if the user explicitly asks for a custom slug.
