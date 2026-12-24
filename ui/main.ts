import "./styles.css";
import { createUnlockedAudio, createUnlockedAudioContext, openTTSPlayer, type TTSPlayerHandle } from "./tts-player";

interface User {
  email: string;
  name: string;
}

interface Entry {
  name: string;
  path: string;
  type: "dir" | "file";
  size?: number;
  share?: string;
  hasShares?: boolean;
}

interface Share {
  slug: string;
  token?: string;
  bucket?: string;
  bucketTitle?: string;
  path: string;
  file?: string;
  title: string;
  description?: string;
  url: string;
  accessSummary: string;
  access: { public: boolean; members?: boolean; emails?: string[]; roles?: string[]; write?: boolean };
  createdAt?: string;
  updatedAt?: string;
}

interface Bucket {
  slug: string;
  title: string;
  description: string;
  admins: { emails: string[]; roles: string[] };
  isAdmin: boolean;
}

interface GitBranchInfo {
  name: string;
  sha: string;
  current: boolean;
  updatedAt?: string;
}

interface GitRepoInfo {
  enabled: boolean;
  isRepo: boolean;
  bucket?: string;
  path?: string;
  repoPath?: string;
  cloneUrl?: string;
  headBranch?: string;
  headSha?: string;
  dirty?: boolean;
  branches?: GitBranchInfo[];
}

interface EditorHandle {
  destroy(): void;
  flush(): Promise<void>;
  markdown(): string;
}

interface EditorModule {
  startEditor(opts: {
    mount: HTMLElement;
    toolbar: HTMLElement;
    stash: string;
    path: string;
    filePath?: string;
    user: { email: string; name: string };
    onStatus?: (status: string, detail?: string) => void;
  }): Promise<EditorHandle>;
  startLocalMarkdownEditor(opts: {
    mount: HTMLElement;
    toolbar: HTMLElement;
    initialMarkdown: string;
    filePath?: string;
    onSave: (markdown: string) => Promise<void>;
    onStatus?: (status: string, detail?: string) => void;
  }): Promise<EditorHandle>;
}

const CSRF_HEADERS = { "X-Stache-CSRF": "1" };

const TEXT_EXTS = new Set([
  "html", "htm", "css", "js", "mjs", "cjs", "ts", "tsx", "jsx",
  "json", "txt", "csv", "tsv", "yml", "yaml", "xml", "svg",
  "sh", "bash", "zsh", "py", "go", "rs", "rb", "sql", "toml",
  "ini", "env", "conf", "lua", "dockerfile", "makefile",
]);

async function api<T = any>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {
    ...(init?.method && init.method !== "GET" ? CSRF_HEADERS : {}),
    ...((init?.headers as Record<string, string>) || {}),
  };
  const res = await fetch(path, { ...init, headers });
  const text = await res.text();
  let data: any = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch {
    data = { message: text };
  }
  if (!res.ok) {
    throw new Error(data?.message || data?.error || `HTTP ${res.status}`);
  }
  return data as T;
}

async function apiText(path: string): Promise<string> {
  const res = await fetch(path);
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.text();
}

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: Record<string, any> = {},
  ...children: (Node | string | null | undefined)[]
): HTMLElementTagNameMap[K] {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on") && typeof v === "function") {
      node.addEventListener(k.slice(2).toLowerCase(), v);
    } else if (k === "class") {
      node.className = String(v);
    } else if (k === "html") {
      node.innerHTML = String(v);
    } else {
      node.setAttribute(k, String(v));
    }
  }
  for (const child of children) {
    if (child === null || child === undefined) continue;
    node.append(typeof child === "string" ? document.createTextNode(child) : child);
  }
  return node;
}

function toast(msg: string) {
  const t = el("div", { class: "toast" }, msg);
  document.body.append(t);
  window.setTimeout(() => t.remove(), 2200);
}

function copyText(text: string, label = "Copied link") {
  navigator.clipboard?.writeText(text).then(() => toast(label)).catch(() => toast(text));
}

function formatSize(bytes?: number): string {
  if (!bytes) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

function normalizeFsPath(p: string): string {
  const clean = p.replace(/^\/+|\/+$/g, "");
  return clean ? "/" + clean : "/";
}

function parentFsPath(p: string): string {
  const parts = normalizeFsPath(p).split("/").filter(Boolean);
  if (parts.length <= 1) return "/";
  return "/" + parts.slice(0, -1).join("/");
}

function joinFsPath(dir: string, name: string): string {
  const base = dir === "/" ? "" : dir.replace(/\/+$/, "");
  return `${base}/${name}`;
}

function encodeFsPath(p: string): string {
  return p.split("/").filter(Boolean).map(encodeURIComponent).join("/");
}

function extOf(p: string): string {
  const name = p.split("/").pop() || "";
  const idx = name.lastIndexOf(".");
  return idx > 0 ? name.slice(idx + 1).toLowerCase() : "";
}

function isMarkdownPath(p: string): boolean {
  const ext = extOf(p);
  return ext === "md" || ext === "markdown";
}

function isEditableTextPath(p: string): boolean {
  return TEXT_EXTS.has(extOf(p));
}

function isSQLitePath(p: string): boolean {
  const ext = extOf(p);
  return ext === "sqlite" || ext === "sqlite3" || ext === "db";
}

function viewerUrl(bucket: string, rel: string, isDir = false): string {
  const enc = encodeFsPath(rel);
  return `/s/${encodeURIComponent(bucket)}${enc ? "/" + enc : ""}${isDir ? "/" : ""}`;
}

function shareCapabilityUrl(share: Share, targetPath: string, isDir: boolean): string {
  const code = encodeURIComponent(share.token || "");
  if (share.file) {
    return `${location.origin}/share/${code}`;
  }
  const relIn = relWithinShare(share.path, targetPath);
  const enc = encodeFsPath(relIn);
  return `${location.origin}/share/${code}${enc ? "/" + enc : ""}${isDir ? "/" : ""}`;
}

function shareUrlWithToken(bucket: string, rel: string, isDir: boolean, share: Share | null | undefined): string {
  if (share?.access?.public && share.token) {
    return shareCapabilityUrl(share, rel, isDir);
  }
  return `${location.origin}${viewerUrl(bucket, rel === "/" ? "" : rel, isDir)}`;
}

function absoluteShareUrl(raw: string): string {
  if (/^https?:\/\//i.test(raw)) return raw;
  return `${location.origin}${raw.startsWith("/") ? "" : "/"}${raw}`;
}

function workspaceUrl(bucket: string, rel = "/"): string {
  const enc = encodeFsPath(rel);
  return `/${encodeURIComponent(bucket)}${enc ? "/" + enc : ""}`;
}

function parseViewerPathname(pathname: string): { bucket: string; rel: string; isDir: boolean } | null {
  const raw = pathname.replace(/^\/+/, "");
  const parts = raw.split("/");
  if (parts[0] !== "s" || !parts[1]) return null;
  let bucket = "";
  try {
    bucket = decodeURIComponent(parts[1]);
  } catch {
    return null;
  }
  const rest = parts.slice(2).filter((x, i, arr) => !(i === arr.length - 1 && x === ""));
  let relParts: string[];
  try {
    relParts = rest.map(decodeURIComponent);
  } catch {
    return null;
  }
  return {
    bucket,
    rel: relParts.length ? "/" + relParts.join("/") : "/",
    isDir: pathname.endsWith("/"),
  };
}

function parseWorkspaceLocation(buckets: Bucket[]): { bucket: string; rel: string } | null {
  // Support legacy /?bucket=team&path=/foo and upgrade it cleanly.
  const params = new URLSearchParams(location.search);
  const qBucket = params.get("bucket");
  if (qBucket) {
    const found = buckets.find((b) => b.slug.toLowerCase() === qBucket.toLowerCase());
    if (found) {
      const rel = normalizeFsPath(params.get("path") || "/");
      history.replaceState(null, "", workspaceUrl(found.slug, rel));
      return { bucket: found.slug, rel };
    }
  }
  const raw = location.pathname.replace(/^\/+|\/+$/g, "");
  if (!raw) return null;
  const parts = raw.split("/");
  let seg = "";
  try {
    seg = decodeURIComponent(parts[0] || "");
  } catch {
    return null;
  }
  const found = buckets.find((b) => b.slug.toLowerCase() === seg.toLowerCase() || b.title.toLowerCase() === seg.toLowerCase());
  if (!found) return null;
  let relParts: string[] = [];
  try {
    relParts = parts.slice(1).filter(Boolean).map(decodeURIComponent);
  } catch {
    relParts = [];
  }
  return {
    bucket: found.slug,
    rel: relParts.length ? "/" + relParts.join("/") : "/",
  };
}

// ── Icons ────────────────────────────────────────────────────────────────

const ICON_FOLDER = `<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z"/></svg>`;
const ICON_FILE = `<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M7 3h7l4 4v14H7z"/><path d="M14 3v4h4"/></svg>`;
const ICON_CHEV = `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 18 6-6-6-6"/></svg>`;
const ICON_SIDEBAR = `<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/></svg>`;
const ICON_MORE = `<svg viewBox="0 0 24 24" width="16" height="16" fill="currentColor"><circle cx="5" cy="12" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="19" cy="12" r="1.7"/></svg>`;
const ICON_LOCK = `<svg viewBox="0 0 24 24" width="27" height="27" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="11" width="16" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 8 0v3"/><path d="M12 15v2"/></svg>`;

// ── Lazy Editor Loader ───────────────────────────────────────────────────

let editorModPromise: Promise<EditorModule> | null = null;

function loadEditorModule(): Promise<EditorModule> {
  if (editorModPromise) return editorModPromise;
  const meta = (window as any).__STACHE_EDITOR__ || { js: "/assets/editor.js", css: "/assets/editor.css" };
  if (!document.querySelector('link[data-stache-editor-css="1"]')) {
    const link = document.createElement("link");
    link.rel = "stylesheet";
    link.href = meta.css;
    link.dataset.stacheEditorCss = "1";
    document.head.appendChild(link);
  }
  const url: string = meta.js;
  editorModPromise = import(url) as Promise<EditorModule>;
  return editorModPromise;
}

// ── Modals (zero browser alert/confirm/prompt) ───────────────────────────

function mountModal(card: HTMLElement, onDismiss?: () => void): { close: () => void } {
  const backdrop = el("div", { class: "modal-backdrop" });
  backdrop.append(card);
  let closed = false;
  const close = () => {
    if (closed) return;
    closed = true;
    document.removeEventListener("keydown", onKey);
    backdrop.remove();
    onDismiss?.();
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") close();
  };
  document.addEventListener("keydown", onKey);
  backdrop.addEventListener("mousedown", (e) => {
    if (e.target === backdrop) close();
  });
  document.body.append(backdrop);
  return { close };
}

function confirmModal(title: string, message: string, confirmLabel: string, danger = false): Promise<boolean> {
  return new Promise((resolve) => {
    let result = false;
    const yes = () => {
      result = true;
      m.close();
    };
    const cancel = el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Cancel");
    const card = el(
      "div",
      { class: "modal-card modal-sm" },
      el("div", { class: "modal-head" }, el("h3", {}, title)),
      el("div", { class: "modal-body" }, el("p", { class: "modal-text" }, message)),
      el(
        "div",
        { class: "modal-foot" },
        cancel,
        el("button", { class: `btn ${danger ? "danger-fill" : "primary"}`, type: "button", onClick: yes }, confirmLabel),
      ),
    );
    const m = mountModal(card, () => resolve(result));
    cancel.focus();
  });
}

interface ActionMenuItem {
  label: string;
  danger?: boolean;
  onClick?: () => void | Promise<void>;
  href?: string;
  target?: string;
}

let closeActiveMenu: (() => void) | null = null;
let activeMenuAnchor: HTMLElement | null = null;

function closeActionMenu() {
  closeActiveMenu?.();
}

function openActionMenu(anchor: HTMLElement, items: ActionMenuItem[]) {
  if (activeMenuAnchor === anchor) {
    closeActionMenu();
    return;
  }
  closeActionMenu();

  const menu = el("div", { class: "action-menu", role: "menu" });
  const close = () => {
    if (!menu.isConnected) return;
    menu.remove();
    document.removeEventListener("mousedown", onDocDown, true);
    document.removeEventListener("keydown", onKey, true);
    window.removeEventListener("resize", close);
    document.removeEventListener("scroll", close, true);
    anchor.setAttribute("aria-expanded", "false");
    if (closeActiveMenu === close) closeActiveMenu = null;
    if (activeMenuAnchor === anchor) activeMenuAnchor = null;
  };

  for (const item of items) {
    if (item.label === "-") {
      menu.append(el("div", { class: "menu-sep", role: "separator" }));
      continue;
    }
    if (item.href) {
      menu.append(
        el(
          "a",
          {
            class: `action-menu-item${item.danger ? " danger" : ""}`,
            href: item.href,
            target: item.target || "_blank",
            rel: "noopener",
            role: "menuitem",
            onClick: () => {
              window.setTimeout(close, 0);
            },
          },
          item.label,
        ),
      );
    } else {
      menu.append(
        el(
          "button",
          {
            class: `action-menu-item${item.danger ? " danger" : ""}`,
            type: "button",
            role: "menuitem",
            onClick: () => {
              close();
              void item.onClick?.();
            },
          },
          item.label,
        ),
      );
    }
  }

  menu.style.visibility = "hidden";
  document.body.append(menu);
  anchor.setAttribute("aria-expanded", "true");
  activeMenuAnchor = anchor;
  closeActiveMenu = close;

  const rect = anchor.getBoundingClientRect();
  const mw = menu.offsetWidth;
  const mh = menu.offsetHeight;
  let left = rect.right - mw;
  if (left < 8) left = Math.min(rect.left, window.innerWidth - mw - 8);
  if (left < 8) left = 8;
  let top = rect.bottom + 6;
  if (top + mh > window.innerHeight - 8) top = Math.max(8, rect.top - mh - 6);
  menu.style.left = `${Math.round(left)}px`;
  menu.style.top = `${Math.round(top)}px`;
  menu.style.visibility = "";

  const onDocDown = (e: Event) => {
    const target = e.target as Node;
    if (menu.contains(target) || anchor.contains(target)) return;
    close();
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape") {
      e.preventDefault();
      close();
      anchor.focus();
    }
  };
  document.addEventListener("mousedown", onDocDown, true);
  document.addEventListener("keydown", onKey, true);
  window.addEventListener("resize", close);
  document.addEventListener("scroll", close, true);
}

function deleteConfirmModal(kind: "file" | "folder", targetPath: string, name: string): Promise<boolean> {
  return new Promise((resolve) => {
    let result = false;
    const input = el("input", {
      class: "input modal-input",
      placeholder: name,
      autocomplete: "off",
      autocapitalize: "off",
      spellcheck: "false",
    }) as HTMLInputElement;
    const deleteBtn = el(
      "button",
      { class: "btn danger-fill", type: "submit", disabled: true },
      kind === "folder" ? "Delete folder" : "Delete file",
    ) as HTMLButtonElement;
    const title = kind === "folder" ? "Delete folder?" : "Delete file?";
    const form = el(
      "form",
      {
        class: "modal-card modal-sm",
        onSubmit: (e: Event) => {
          e.preventDefault();
          if (input.value !== name) return;
          result = true;
          m.close();
        },
      },
      el("div", { class: "modal-head" }, el("h3", {}, title)),
      el(
        "div",
        { class: "modal-body" },
        el(
          "p",
          { class: "modal-text" },
          "This permanently deletes ",
          el("span", { class: "mono" }, targetPath),
          kind === "folder" ? " and everything inside it. This cannot be undone." : ". This cannot be undone.",
        ),
        el(
          "label",
          { class: "field" },
          el(
            "span",
            { class: "field-label" },
            "Type ",
            el("strong", { class: "mono delete-confirm-name" }, name),
            " to confirm",
          ),
          input,
        ),
      ),
      el(
        "div",
        { class: "modal-foot" },
        el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Cancel"),
        deleteBtn,
      ),
    );
    const m = mountModal(form, () => resolve(result));
    input.addEventListener("input", () => {
      deleteBtn.disabled = input.value !== name;
    });
    input.focus();
  });
}

function promptModal(title: string, placeholder: string, initial = "", submitLabel = "Create"): Promise<string | null> {
  return new Promise((resolve) => {
    let result: string | null = null;
    const input = el("input", { class: "input modal-input", placeholder }) as HTMLInputElement;
    input.value = initial;
    const submit = (e?: Event) => {
      e?.preventDefault();
      const v = input.value.trim();
      if (!v) return;
      result = v;
      m.close();
    };
    const form = el(
      "form",
      { class: "modal-card modal-sm", onSubmit: submit },
      el("div", { class: "modal-head" }, el("h3", {}, title)),
      el("div", { class: "modal-body" }, input),
      el(
        "div",
        { class: "modal-foot" },
        el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Cancel"),
        el("button", { class: "btn primary", type: "submit" }, submitLabel),
      ),
    );
    const m = mountModal(form, () => resolve(result));
    input.focus();
    input.select();
  });
}

function newSpaceModal(onCreated: (slug: string) => void) {
  const errSlot = el("div");
  const slugInput = el("input", { class: "input modal-input", placeholder: "e.g. team" }) as HTMLInputElement;
  const titleInput = el("input", { class: "input modal-input", placeholder: "e.g. Team" }) as HTMLInputElement;
  const adminsInput = el("input", { class: "input modal-input", placeholder: "e.g. *@1984.vc (defaults to you)" }) as HTMLInputElement;

  const form = el(
    "form",
    {
      class: "modal-card",
      onSubmit: async (e: Event) => {
        e.preventDefault();
        const slug = slugInput.value.trim();
        if (!slug) return;
        const emails = adminsInput.value.split(",").map((x) => x.trim()).filter(Boolean);
        try {
          await api("/api/buckets", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              slug,
              title: titleInput.value.trim() || slug,
              admins: emails.length ? { emails } : undefined,
            }),
          });
          m.close();
          onCreated(slug);
        } catch (err: any) {
          errSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
        }
      },
    },
    el("div", { class: "modal-head" }, el("h3", {}, "New space")),
    el(
      "div",
      { class: "modal-body" },
      errSlot,
      el("label", { class: "field" }, el("span", { class: "field-label" }, "Slug"), slugInput),
      el("label", { class: "field" }, el("span", { class: "field-label" }, "Title"), titleInput),
      el("label", { class: "field" }, el("span", { class: "field-label" }, "Admin emails or globs"), adminsInput),
    ),
    el(
      "div",
      { class: "modal-foot" },
      el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Cancel"),
      el("button", { class: "btn primary", type: "submit" }, "Create space"),
    ),
  );
  const m = mountModal(form);
  slugInput.focus();
}

function shareModal(
  bucket: Bucket,
  dirPath: string,
  existing: Share | null,
  user: User | null,
  onChanged: () => void,
  opts: { initialFile?: string; forceNew?: boolean } = {},
) {
  const errSlot = el("div");
  const existingFile = existing?.file || "";
  let targetMode: "folder" | "file" = existing ? (existingFile ? "file" : "folder") : opts.initialFile ? "file" : "folder";
  const fileInput = el("input", { class: "input mono", placeholder: "report.md or notes/plan.md" }) as HTMLInputElement;
  fileInput.value = existing ? existingFile : opts.initialFile || "";

  const currentTarget = (): { path: string; isDir: boolean } => {
    if (existing) return { path: existing.path, isDir: !existing.file };
    if (targetMode === "file") {
      const rel = fileInput.value.trim().replace(/^\/+/, "");
      if (rel) return { path: joinFsPath(dirPath, rel), isDir: false };
    }
    return { path: dirPath, isDir: true };
  };
  const currentWebUrl = (): string => {
    const target = currentTarget();
    if (existing?.access?.public && existing.token) {
      return shareCapabilityUrl(existing, target.path, target.isDir);
    }
    return `${location.origin}${viewerUrl(bucket.slug, target.path === "/" ? "" : target.path, target.isDir)}`;
  };
  const copyInput = el("input", { class: "input mono", readonly: "readonly", value: currentWebUrl() }) as HTMLInputElement;
  const copyBtn = el("button", { class: "btn", type: "button", onClick: () => copyText(currentWebUrl()) }, "Copy");

  let isPublic = existing ? Boolean(existing.access.public) : false;
  let allowWrite = existing ? Boolean(existing.access.write) : false;
  const defaultDomain = user?.email.includes("@") ? `*@${user.email.split("@")[1]}` : "";
  const initialEmails = existing ? (existing.access.emails || []).join(", ") : defaultDomain;
  const initialRoles = existing ? (existing.access.roles || []).join(", ") : "";
  const initialMembers = existing ? Boolean(existing.access.members) : false;

  const pubRadio = el("input", { type: "radio", name: "share-mode" }) as HTMLInputElement;
  const privRadio = el("input", { type: "radio", name: "share-mode" }) as HTMLInputElement;
  pubRadio.checked = isPublic;
  privRadio.checked = !isPublic;

  const pubCard = el(
    "label",
    { class: `radio-card ${isPublic ? "selected" : ""}` },
    pubRadio,
    el("div", {}, el("strong", {}, "Public"), el("small", {}, "Anyone with the link can access.")),
  );
  const privCard = el(
    "label",
    { class: `radio-card ${!isPublic ? "selected" : ""}` },
    privRadio,
    el("div", {}, el("strong", {}, "Restricted"), el("small", {}, "Only people matching the rules below.")),
  );

  const roRadio = el("input", { type: "radio", name: "share-perm" }) as HTMLInputElement;
  const rwRadio = el("input", { type: "radio", name: "share-perm" }) as HTMLInputElement;
  roRadio.checked = !allowWrite;
  rwRadio.checked = allowWrite;

  const roCard = el(
    "label",
    { class: `radio-card ${!allowWrite ? "selected" : ""}` },
    roRadio,
    el("div", {}, el("strong", {}, "Read-only"), el("small", {}, "View files and query SQLite DBs.")),
  );
  const rwCard = el(
    "label",
    { class: `radio-card ${allowWrite ? "selected" : ""}` },
    rwRadio,
    el("div", {}, el("strong", {}, "Read & write"), el("small", {}, "Edit docs, upload/delete files, and write SQLite DBs.")),
  );

  const syncPerm = () => {
    allowWrite = rwRadio.checked;
    roCard.classList.toggle("selected", !allowWrite);
    rwCard.classList.toggle("selected", allowWrite);
  };
  roRadio.addEventListener("change", syncPerm);
  rwRadio.addEventListener("change", syncPerm);
  syncPerm();

  const membersCheck = el("input", { type: "checkbox" }) as HTMLInputElement;
  membersCheck.checked = initialMembers;
  const emailsInput = el("input", { class: "input", placeholder: "*@1984.vc, alice@example.com" }) as HTMLInputElement;
  emailsInput.value = initialEmails;
  const rolesInput = el("input", { class: "input", placeholder: "e.g. team, investor" }) as HTMLInputElement;
  rolesInput.value = initialRoles;

  const restrictBox = el(
    "div",
    { style: "display:flex;flex-direction:column;gap:12px" },
    el("label", { class: "check-row" }, membersCheck, el("span", {}, "Any signed-in user")),
    el(
      "label",
      { class: "field" },
      el("span", { class: "field-label" }, "Allowed emails or domain globs"),
      emailsInput,
      el("span", { class: "field-hint" }, "Comma-separated, e.g. *@1984.vc, friend@gmail.com"),
    ),
    el("label", { class: "field" }, el("span", { class: "field-label" }, "Allowed roles (optional)"), rolesInput),
  );

  const syncMode = () => {
    isPublic = pubRadio.checked;
    pubCard.classList.toggle("selected", isPublic);
    privCard.classList.toggle("selected", !isPublic);
    restrictBox.style.display = isPublic ? "none" : "flex";
  };
  pubRadio.addEventListener("change", syncMode);
  privRadio.addEventListener("change", syncMode);
  syncMode();

  const folderRadio = el("input", { type: "radio", name: "share-target" }) as HTMLInputElement;
  const fileRadio = el("input", { type: "radio", name: "share-target" }) as HTMLInputElement;
  folderRadio.checked = targetMode === "folder";
  fileRadio.checked = targetMode === "file";
  const folderCard = el(
    "label",
    { class: `radio-card ${targetMode === "folder" ? "selected" : ""}` },
    folderRadio,
    el("div", {}, el("strong", {}, "Entire folder"), el("small", {}, "Share this folder and everything inside it.")),
  );
  const fileCard = el(
    "label",
    { class: `radio-card ${targetMode === "file" ? "selected" : ""}` },
    fileRadio,
    el("div", {}, el("strong", {}, "Single file"), el("small", {}, "Share only the specified file; siblings stay private.")),
  );
  const fileField = el(
    "label",
    { class: "field" },
    el("span", { class: "field-label" }, "File to share"),
    fileInput,
    el("span", { class: "field-hint" }, "Relative to this folder. Only this file is readable."),
  );
  const targetBox = existing
    ? el(
        "div",
        { class: "field" },
        el("span", { class: "field-label" }, existing.file ? "Shared file" : "Shared folder"),
        el("div", { class: "input mono", style: "padding:8px 10px;overflow-wrap:anywhere" }, existing.path),
      )
    : el(
        "div",
        { class: "field" },
        el("span", { class: "field-label" }, "What to share"),
        el("div", { class: "radio-group" }, folderCard, fileCard),
        fileField,
      );

  const slugInput = el("input", { class: "input mono", placeholder: existing ? existing.slug : "Auto-generated (leave blank)" }) as HTMLInputElement;
  slugInput.value = existing ? existing.slug : "";
  const slugField = el(
    "label",
    { class: "field" },
    el("span", { class: "field-label" }, "Slug (optional)"),
    slugInput,
    el(
      "span",
      { class: "field-hint" },
      existing
        ? "Internal API key. Admins can override it; leave blank to keep the current slug."
        : "Internal API key. Leave blank to auto-generate; admins can override it.",
    ),
  );

  const previewTitleInput = el("input", {
    class: "input",
    placeholder: "Auto from first heading or filename",
  }) as HTMLInputElement;
  previewTitleInput.value = existing?.title || "";
  const previewDescInput = el("input", {
    class: "input",
    placeholder: "Auto from first paragraph (used in link previews)",
  }) as HTMLInputElement;
  previewDescInput.value = existing?.description || "";
  const previewField = el(
    "div",
    { class: "field" },
    el("span", { class: "field-label" }, "Link preview"),
    el(
      "label",
      { class: "field" },
      el("span", { class: "field-hint" }, "Preview title"),
      previewTitleInput,
    ),
    el(
      "label",
      { class: "field" },
      el("span", { class: "field-hint" }, "Preview description"),
      previewDescInput,
    ),
    el(
      "span",
      { class: "field-hint" },
      "For Markdown, leave title blank to use the first heading. Used for WhatsApp, Slack, Telegram, and other link previews.",
    ),
  );

  const modalTitle = el("h3", {}, existing ? "Share settings" : "Share folder");
  const targetLabel = el("span", { class: "mono muted", style: "font-size:12px" });
  const saveBtn = el("button", { class: "btn primary", type: "submit" }, existing ? "Save sharing" : "Share folder") as HTMLButtonElement;

  const refreshTargetUI = () => {
    if (!existing) {
      targetMode = fileRadio.checked ? "file" : "folder";
      folderCard.classList.toggle("selected", targetMode === "folder");
      fileCard.classList.toggle("selected", targetMode === "file");
      fileField.style.display = targetMode === "file" ? "flex" : "none";
      modalTitle.textContent = targetMode === "file" ? "Share file" : "Share folder";
      saveBtn.textContent = targetMode === "file" ? "Share file" : "Share folder";
    }
    copyInput.value = currentWebUrl();
    const target = currentTarget();
    targetLabel.textContent = `${bucket.title || bucket.slug}${target.path === "/" ? "" : target.path}`;
  };
  folderRadio.addEventListener("change", refreshTargetUI);
  fileRadio.addEventListener("change", refreshTargetUI);
  fileInput.addEventListener("input", refreshTargetUI);
  refreshTargetUI();

  const leftFoot = el("div", { class: "row", style: "gap:8px;flex-wrap:wrap" });
  if (existing) {
    if (existing.file) {
      leftFoot.append(
        el(
          "button",
          {
            class: "btn",
            type: "button",
            onClick: async () => {
              const folder = shareFolderFor(existing) || "/";
              const ok = await confirmModal(
                "Expand to folder?",
                `Old links for ${existing.path} will keep working, but will now grant access to the entire folder ${folder}.`,
                "Expand to folder",
              );
              if (!ok) return;
              try {
                await api(`/api/shares/${encodeURIComponent(existing.slug)}/expand`, { method: "POST" });
                m.close();
                toast("Share expanded to folder");
                onChanged();
              } catch (err: any) {
                errSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
              }
            },
          },
          "Expand to folder",
        ),
      );
    }
    leftFoot.append(
      el(
        "button",
        {
          class: "btn danger",
          type: "button",
          onClick: async () => {
            const ok = await confirmModal(
              "Stop sharing?",
              `Remove this share for ${existing.path}? Existing links to this share will stop working. Files and any other shares stay intact.`,
              "Remove share",
              true,
            );
            if (!ok) return;
            try {
              await api(`/api/shares/${encodeURIComponent(existing.slug)}`, { method: "DELETE" });
              m.close();
              toast("Share removed");
              onChanged();
            } catch (err: any) {
              errSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
            }
          },
        },
        "Remove share",
      ),
    );
  }

  const form = el(
    "form",
    {
      class: "modal-card",
      onSubmit: async (e: Event) => {
        e.preventDefault();
        errSlot.replaceChildren();
        const relFile = fileInput.value.trim().replace(/^\/+/, "");
        if (!existing && targetMode === "file" && !relFile) {
          errSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, "Specify the file to share, e.g. report.md."));
          return;
        }
        const emails = emailsInput.value.split(",").map((x) => x.trim()).filter(Boolean);
        const roles = rolesInput.value.split(",").map((x) => x.trim()).filter(Boolean);
        const access = isPublic
          ? { public: true, members: false, emails: [], roles: [], write: allowWrite }
          : { public: false, members: membersCheck.checked, emails, roles, write: allowWrite };
        if (!access.public && !access.members && access.emails.length === 0 && access.roles.length === 0) {
          errSlot.replaceChildren(
            el("div", { class: "error", style: "margin:0" }, "Choose Public, allow any signed-in user, or add at least one email/role."),
          );
          return;
        }
        saveBtn.disabled = true;
        try {
          const slugValue = slugInput.value.trim();
          const previewTitle = previewTitleInput.value.trim();
          const previewDesc = previewDescInput.value.trim();
          let createdShare: Share | null = null;
          if (existing) {
            const patch: Record<string, unknown> = { access };
            if (slugValue && slugValue !== existing.slug) patch.slug = slugValue;
            if (previewTitle !== (existing.title || "")) patch.title = previewTitle;
            if (previewDesc !== (existing.description || "")) patch.description = previewDesc;
            await api(`/api/shares/${encodeURIComponent(existing.slug)}`, {
              method: "PATCH",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify(patch),
            });
          } else {
            const body: Record<string, unknown> = { bucket: bucket.slug, path: dirPath, access };
            if (targetMode === "file") body.file = relFile;
            if (slugValue) body.slug = slugValue;
            if (previewTitle) body.title = previewTitle;
            if (previewDesc) body.description = previewDesc;
            if (opts.forceNew) body.new = true;
            const res = await api<{ share: Share }>("/api/shares", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify(body),
            });
            createdShare = res.share || null;
          }
          m.close();
          onChanged();
          if (createdShare?.url) {
            copyText(absoluteShareUrl(createdShare.url), "Share link copied");
          } else {
            toast("Sharing updated");
          }
        } catch (err: any) {
          saveBtn.disabled = false;
          errSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
        }
      },
    },
    el("div", { class: "modal-head" }, modalTitle, targetLabel),
    el(
      "div",
      { class: "modal-body" },
      errSlot,
      targetBox,
      previewField,
      slugField,
      el(
        "div",
        { class: "field" },
        el("span", { class: "field-label" }, "Web link"),
        el("div", { class: "copy-row" }, copyInput, copyBtn),
        el("span", { class: "field-hint" }, "Public links include a random 12-character token to prevent enumeration."),
      ),
      el("div", { class: "field" }, el("span", { class: "field-label" }, "Who can access"), el("div", { class: "radio-group" }, pubCard, privCard)),
      restrictBox,
      el("div", { class: "field" }, el("span", { class: "field-label" }, "Permission"), el("div", { class: "radio-group" }, roCard, rwCard)),
    ),
    el(
      "div",
      { class: "modal-foot modal-foot-split" },
      leftFoot,
      el("div", { class: "row" }, el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Cancel"), saveBtn),
    ),
  );
  const m = mountModal(form);
}

// ── Shared helpers for Shares lookup ─────────────────────────────────────

async function listBucketShares(bucketSlug: string): Promise<Share[]> {
  try {
    const res = await api<{ shares: Share[] }>(`/api/shares?bucket=${encodeURIComponent(bucketSlug)}`);
    return res.shares || [];
  } catch {
    return [];
  }
}

function exactSharesFor(shares: Share[], dirPath: string): Share[] {
  const want = normalizeFsPath(dirPath);
  return shares.filter((s) => normalizeFsPath(s.path) === want);
}

function coveringSharesFor(shares: Share[], targetPath: string): Share[] {
  const want = normalizeFsPath(targetPath);
  return shares
    .filter((s) => {
      const sp = normalizeFsPath(s.path);
      if (s.file) return want === sp;
      return sp === "/" || want === sp || want.startsWith(sp + "/");
    })
    .sort((a, b) => normalizeFsPath(b.path).length - normalizeFsPath(a.path).length || a.slug.localeCompare(b.slug));
}

function findExactShare(shares: Share[], dirPath: string): Share | null {
  return exactSharesFor(shares, dirPath)[0] || null;
}

function findContainingShare(shares: Share[], targetPath: string): Share | null {
  return coveringSharesFor(shares, targetPath)[0] || null;
}

function shareLinkFor(bucketSlug: string, targetPath: string, isDir: boolean, shares: Share[]): string {
  const covering = coveringSharesFor(shares, targetPath);
  const chosen = covering.find((s) => s.access?.public) || covering[0] || null;
  return shareUrlWithToken(bucketSlug, targetPath, isDir, chosen);
}

function relWithinShare(sharePath: string, filePath: string): string {
  const sp = normalizeFsPath(sharePath);
  const fp = normalizeFsPath(filePath);
  if (sp === "/") return fp.replace(/^\/+/, "");
  return fp.slice(sp.length).replace(/^\/+/, "");
}

function shareFolderFor(share: Share): string {
  return share.file ? parentFsPath(share.path) : normalizeFsPath(share.path);
}

function shareBadges(sh: Share): HTMLElement[] {
  const out: HTMLElement[] = [];
  out.push(el("span", { class: "badge" }, sh.file ? "File" : "Folder"));
  out.push(el("span", { class: `badge ${sh.access?.public ? "pub" : ""}` }, sh.access?.public ? "Public" : sh.access?.members ? "Members" : "Restricted"));
  if (sh.access?.write) out.push(el("span", { class: "badge" }, "Read & write"));
  return out;
}

// Context-aware share manager for a folder or file: shows inherited shares,
// shares on this path, and (for folders) shares nested inside it.
async function openShareManager(
  bucket: Bucket,
  targetPath: string,
  isDir: boolean,
  user: User | null,
  onChanged: () => void | Promise<void>,
) {
  const path = normalizeFsPath(targetPath);
  const shares = await listBucketShares(bucket.slug);
  const covering = coveringSharesFor(shares, path);
  const exact = exactSharesFor(shares, path);
  const inherited = covering.filter((sh) => normalizeFsPath(sh.path) !== path);
  const nested = isDir
    ? shares
        .filter((sh) => {
          const sp = normalizeFsPath(sh.path);
          return path === "/" ? sp !== "/" : sp.startsWith(path + "/");
        })
        .sort((a, b) => a.path.localeCompare(b.path))
    : [];

  const body = el("div", { class: "modal-body share-manager-body" });
  const reopen = async () => {
    await Promise.resolve(onChanged());
    m.close();
    await openShareManager(bucket, path, isDir, user, onChanged);
  };
  const removeShare = async (sh: Share) => {
    const ok = await confirmModal(
      "Remove share?",
      `Remove this share for ${sh.path}? Existing links to this share will stop working. Files and other shares stay intact.`,
      "Remove share",
      true,
    );
    if (!ok) return;
    try {
      await api(`/api/shares/${encodeURIComponent(sh.slug)}`, { method: "DELETE" });
      toast("Share removed");
      await reopen();
    } catch (err: any) {
      toast(err.message);
    }
  };
  const expandShare = async (sh: Share) => {
    const folder = shareFolderFor(sh) || "/";
    const ok = await confirmModal(
      "Expand to folder?",
      `Old links for ${sh.path} will keep working, but will now grant access to the entire folder ${folder}.`,
      "Expand to folder",
    );
    if (!ok) return;
    try {
      await api(`/api/shares/${encodeURIComponent(sh.slug)}/expand`, { method: "POST" });
      toast(`Share now covers ${folder}`);
      await reopen();
    } catch (err: any) {
      toast(err.message);
    }
  };
  const editShare = (sh: Share) => {
    m.close();
    shareModal(bucket, shareFolderFor(sh), sh, user, async () => {
      await reopen();
    });
  };
  const shareRow = (sh: Share, options: { inherited?: boolean } = {}) => {
    const link = shareUrlWithToken(bucket.slug, sh.path, !sh.file, sh);
    const actions = el(
      "div",
      { class: "share-row-actions" },
      el("button", { class: "btn ghost sm", type: "button", onClick: () => copyText(link, "Share link copied") }, "Copy link"),
      el("button", { class: "btn ghost sm", type: "button", onClick: () => editShare(sh) }, "Edit"),
    );
    if (sh.file && !options.inherited) {
      actions.append(el("button", { class: "btn ghost sm", type: "button", onClick: () => void expandShare(sh) }, "Expand to folder"));
    }
    if (!options.inherited) {
      actions.append(el("button", { class: "btn ghost sm danger", type: "button", onClick: () => void removeShare(sh) }, "Remove"));
    }
    return el(
      "div",
      { class: "share-row" },
      el(
        "div",
        { class: "share-row-main" },
        el("div", { class: "mono share-row-path" }, sh.path),
        el("div", { class: "share-row-badges" }, ...shareBadges(sh)),
      ),
      actions,
    );
  };
  const addSection = (title: string, hint: string, list: Share[], options: { inherited?: boolean } = {}) => {
    if (list.length === 0) return;
    body.append(
      el(
        "section",
        { class: "share-manager-section" },
        el("div", { class: "share-manager-section-head" }, el("strong", {}, title), el("span", { class: "muted" }, hint)),
        ...list.map((sh) => shareRow(sh, options)),
      ),
    );
  };

  if (inherited.length > 0) {
    addSection("Inherited from parent", "Edits affect everything covered by the parent share.", inherited, { inherited: true });
  }
  if (exact.length > 0) {
    addSection(isDir ? "This folder" : "This file", "Shares attached directly here.", exact);
  }
  if (isDir && nested.length > 0) {
    addSection("Shares inside this folder", "Direct and nested shares below this path.", nested);
  }
  if (inherited.length === 0 && exact.length === 0 && nested.length === 0) {
    body.append(el("div", { class: "muted", style: "padding:8px 0" }, "Nothing here is shared yet."));
  }

  const addBtn = el(
    "button",
    {
      class: "btn primary sm",
      type: "button",
      onClick: () => {
        m.close();
        const afterChange = async () => {
          await Promise.resolve(onChanged());
          void openShareManager(bucket, path, isDir, user, onChanged);
        };
        if (isDir) {
          shareModal(bucket, path, null, user, afterChange, { forceNew: exact.length > 0 });
        } else {
          shareModal(bucket, parentFsPath(path), null, user, afterChange, {
            initialFile: path.split("/").pop() || "",
            forceNew: exact.length > 0,
          });
        }
      },
    },
    isDir ? "Share this folder" : "Share this file",
  );

  const card = el(
    "div",
    { class: "modal-card share-manager" },
    el(
      "div",
      { class: "modal-head" },
      el("div", {}, el("h3", {}, "Sharing"), el("div", { class: "mono muted share-manager-target" }, path || "/")),
    ),
    body,
    el(
      "div",
      { class: "modal-foot modal-foot-split" },
      el("span", { class: "muted", style: "font-size:12px" }, covering.length ? `${covering.length} active covering share${covering.length === 1 ? "" : "s"}` : "Not shared"),
      el("div", { class: "row" }, el("button", { class: "btn", type: "button", onClick: () => m.close() }, "Close"), addBtn),
    ),
  );
  const m = mountModal(card);
}

// ── Mount TipTap Markdown Editor (collab if shared, local save otherwise) ─

async function mountMarkdownEditor(opts: {
  container: HTMLElement;
  bucket: Bucket;
  filePath: string;
  user: User;
  shares: Share[];
  onStatus: (status: string, detail?: string) => void;
}): Promise<EditorHandle> {
  const { container, bucket, filePath, user, shares, onStatus } = opts;
  const toolbar = el("div", { class: "ed-toolbar" });
  const canvas = el("div", { class: "ed-canvas" });
  const scroll = el("div", { class: "ed-scroll" }, canvas);
  const rawPanel = el("div", { class: "ed-raw", id: "ed-raw", hidden: "hidden" }, el("textarea", { spellcheck: "false" }));
  const body = el("div", { class: "ed-body" }, scroll, rawPanel);
  const stage = el("div", { class: "stache-editor-stage" }, toolbar, body);
  container.replaceChildren(stage);

  onStatus("connecting", "Loading editor...");
  const mod = await loadEditorModule();
  const containing = findContainingShare(shares, filePath);

  if (containing) {
    const relSub = relWithinShare(containing.path, filePath);
    return mod.startEditor({
      mount: canvas,
      toolbar,
      stash: containing.slug,
      path: relSub,
      filePath,
      user,
      onStatus,
    });
  }

  const initialMarkdown = await apiText(
    `/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(filePath)}`,
  );
  return mod.startLocalMarkdownEditor({
    mount: canvas,
    toolbar,
    initialMarkdown,
    filePath,
    onSave: async (markdown: string) => {
      await api(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(filePath)}`, {
        method: "PUT",
        headers: { "Content-Type": "text/markdown; charset=utf-8" },
        body: markdown,
      });
    },
    onStatus,
  });
}

// ── Auth / Gate Screen ───────────────────────────────────────────────────

function authCard(opts: {
  title: string;
  message: string;
  next: string;
  pathLabel?: string;
  user?: User | null;
  iconHtml?: string;
}): HTMLElement {
  const actions = el("div", { class: "auth-actions" });
  if (!opts.user) {
    actions.append(
      el("a", { class: "btn primary", href: `/auth/login?next=${encodeURIComponent(opts.next)}` }, "Sign in to continue"),
    );
  } else {
    actions.append(el("a", { class: "btn primary", href: "/" }, "Open workspace"));
    actions.append(
      el(
        "button",
        {
          class: "btn",
          type: "button",
          onClick: async () => {
            try {
              await api("/auth/logout", { method: "POST" });
            } catch {}
            location.href = `/auth/login?next=${encodeURIComponent(opts.next)}`;
          },
        },
        "Switch account",
      ),
    );
  }
  return el(
    "div",
    { class: "auth-page" },
    el(
      "div",
      { class: "auth-card" },
      el("div", { class: "auth-mark", html: opts.iconHtml || ICON_LOCK }),
      el("div", { class: "auth-eyebrow" }, "stache"),
      el("h1", {}, opts.title),
      el("p", {}, opts.message),
      actions,
      opts.pathLabel ? el("div", { class: "auth-path mono" }, opts.pathLabel) : null,
      el("div", { class: "auth-foot" }, "Private files, shared deliberately."),
    ),
  );
}

// ── Standalone Topbar (Tokens / Activate / Signed-out) ───────────────────

function simpleTopbar(user: User | null): HTMLElement {
  const right = el("div", { class: "row" });
  if (user) {
    right.append(
      el("span", { class: "muted", style: "font-size:12.5px" }, user.email),
      el("a", { class: "btn sm", href: "/settings/tokens" }, "Tokens"),
      el(
        "button",
        {
          class: "btn sm",
          onClick: async () => {
            await api("/auth/logout", { method: "POST" });
            location.href = "/";
          },
        },
        "Sign out",
      ),
    );
  } else {
    right.append(el("a", { class: "btn primary sm", href: `/auth/login?next=${encodeURIComponent(location.pathname + location.search)}` }, "Sign in"));
  }
  return el(
    "header",
    { class: "topbar" },
    el("a", { class: "brand", href: "/" }, el("span", { class: "dot" }), "stache"),
    right,
  );
}

// ── Workspace (Spaces + Artifacts) ───────────────────────────────────────

async function renderWorkspace(root: HTMLElement, user: User | null) {
  if (!user) {
    root.replaceChildren(
      simpleTopbar(null),
      authCard({
        title: "Welcome to Stache",
        message: "Your shared workspace for docs, files, and small apps. Sign in to browse spaces, edit docs, and share artifacts.",
        next: location.pathname + location.search,
        iconHtml: ICON_LOCK,
      }),
    );
    return;
  }

  let bucketRes: { buckets: Bucket[]; canCreate: boolean };
  try {
    bucketRes = await api("/api/buckets");
  } catch (err: any) {
    root.replaceChildren(simpleTopbar(user), el("div", { class: "error" }, err.message));
    return;
  }
  const buckets = bucketRes.buckets || [];

  let ttsEnabled = false;
  try {
    const aiStatus = await api<{ tts?: boolean }>("/api/ai/status");
    ttsEnabled = Boolean(aiStatus?.tts);
  } catch {
    ttsEnabled = false;
  }
  let ttsHandle: TTSPlayerHandle | null = null;

  // State
  let activeBucket: Bucket | null = null;
  let activePath = "/";
  let activeIsDir = true;
  let activeMode: "preview" | "edit" | "raw" | "history" = "preview";
  let activeEditor: EditorHandle | null = null;
  let activeCodeDirty = false;
  let activeCodeSave: (() => Promise<void>) | null = null;
  let sharesCache: Share[] = [];
  let activeGitInfo: GitRepoInfo | null = null;
  let activeBranch: string | null = null;
  const treeCache = new Map<string, Entry[]>();
  const expandedDirs = new Set<string>(["/"]);
  let searchQuery = "";
  let searchHits: { path: string; line: number; text: string }[] | null = null;

  // Resolve initial bucket + path from URL
  const parsed = parseWorkspaceLocation(buckets);
  if (parsed) {
    activeBucket = buckets.find((b) => b.slug === parsed.bucket) || null;
    activePath = parsed.rel;
  } else if (buckets.length > 0) {
    activeBucket = buckets[0] ?? null;
    if (activeBucket) {
      activePath = "/";
      history.replaceState(null, "", workspaceUrl(activeBucket.slug, "/"));
    }
  }

  // DOM skeleton
  const wsEl = el("div", { class: "ws" });
  if (window.innerWidth <= 780) wsEl.classList.add("sidebar-collapsed");
  const sidebarEl = el("aside", { class: "ws-sidebar" });
  const mainEl = el("section", { class: "ws-main" });
  const barEl = el("header", { class: "canvas-bar" });
  const errSlot = el("div");
  const bodyEl = el("div", { class: "canvas-body" });
  const dropOverlay = el("div", { class: "drop-overlay" }, "Drop files to upload to this folder");
  const sbBackdrop = el("div", {
    class: "sb-backdrop",
    onClick: () => {
      wsEl.classList.add("sidebar-collapsed");
      renderHeader();
    },
  });
  mainEl.append(barEl, errSlot, bodyEl);
  wsEl.append(sidebarEl, sbBackdrop, mainEl);
  root.replaceChildren(wsEl);

  const showError = (msg: string) => {
    errSlot.replaceChildren(msg ? el("div", { class: "error" }, msg) : "");
  };

  const openListen = async (bucketSlug: string, filePath: string, audio: HTMLAudioElement, audioContext: AudioContext | null) => {
    try {
      const text = await apiText(`/api/fs/file?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(filePath)}`);
      ttsHandle?.close();
      ttsHandle = openTTSPlayer({
        bucket: bucketSlug,
        path: filePath,
        markdown: text,
        title: filePath.split("/").filter(Boolean).pop() || "Document",
        audio,
        audioContext,
        onClose: () => {
          ttsHandle = null;
        },
      });
    } catch (err: any) {
      audio.remove();
      if (audioContext) void audioContext.close().catch(() => {});
      showError(`Listen failed: ${err.message}`);
    }
  };

  const cleanupEditor = async () => {
    if (activeEditor) {
      try {
        await activeEditor.flush();
      } catch {
        // best effort
      }
      activeEditor.destroy();
      activeEditor = null;
    }
    if (activeCodeDirty && activeCodeSave) {
      try {
        await activeCodeSave();
      } catch {
        // best effort
      }
    }
    activeCodeDirty = false;
    activeCodeSave = null;
  };

  async function deleteEntry(bucket: Bucket, targetPath: string, isDir: boolean) {
    const norm = normalizeFsPath(targetPath);
    const name = norm.split("/").filter(Boolean).pop() || norm;
    const ok = await deleteConfirmModal(isDir ? "folder" : "file", norm, name);
    if (!ok) return;
    try {
      if (activePath === norm) await cleanupEditor();
      await api(
        `/api/fs?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(norm)}${isDir ? "&recursive=1" : ""}`,
        { method: "DELETE" },
      );
      if (activePath === norm) {
        const parent = parentFsPath(norm);
        await fetchDirEntries(bucket.slug, parent, true).catch(() => {});
        toast("Deleted");
        await navigate(bucket.slug, parent);
      } else {
        await fetchDirEntries(bucket.slug, activePath, true).catch(() => {});
        toast("Deleted");
        renderTree();
        await renderCanvas();
      }
    } catch (err: any) {
      showError(err.message);
    }
  }

  const cacheKey = (bucketSlug: string, dirPath: string) => `${bucketSlug}:${normalizeFsPath(dirPath)}`;

  async function fetchDirEntries(bucketSlug: string, dirPath: string, force = false): Promise<Entry[]> {
    const key = cacheKey(bucketSlug, dirPath);
    if (!force && treeCache.has(key)) return treeCache.get(key)!;
    const res = await api<{ entries: Entry[] }>(
      `/api/fs/list?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(normalizeFsPath(dirPath))}`,
    );
    const entries = res.entries || [];
    treeCache.set(key, entries);
    return entries;
  }

  async function expandAncestors(bucketSlug: string, targetPath: string) {
    expandedDirs.add("/");
    const parts = normalizeFsPath(targetPath).split("/").filter(Boolean);
    let acc = "";
    const toFetch = ["/"];
    for (let i = 0; i < parts.length; i++) {
      acc += "/" + parts[i];
      if (i < parts.length - 1) {
        expandedDirs.add(acc);
        toFetch.push(acc);
      }
    }
    await Promise.all(toFetch.map((d) => fetchDirEntries(bucketSlug, d).catch(() => [])));
  }

  // Sidebar elements
  const spacesWrap = el("div", { class: "sb-spaces" });
  const searchInput = el("input", { class: "sb-search", placeholder: "Search space... (Enter)" }) as HTMLInputElement;
  const treeWrap = el("div", { class: "sb-tree" });

  const toggleSidebar = () => {
    wsEl.classList.toggle("sidebar-collapsed");
    renderHeader();
  };

  sidebarEl.append(
    el(
      "div",
      { class: "sb-head" },
      el("a", { class: "brand", href: "/", onClick: (e: Event) => { e.preventDefault(); if (activeBucket) void navigate(activeBucket.slug, "/"); } }, el("span", { class: "dot" }), "stache"),
      el("button", { class: "btn ghost icon-only", title: "Collapse sidebar", html: ICON_SIDEBAR, onClick: toggleSidebar }),
    ),
    el(
      "div",
      { class: "sb-section" },
      el(
        "div",
        { class: "sb-label" },
        el("span", {}, "Spaces"),
        bucketRes.canCreate
          ? el(
              "button",
              {
                class: "btn ghost sm",
                style: "padding:1px 6px;font-size:11px",
                onClick: () =>
                  newSpaceModal((slug) => {
                    location.href = workspaceUrl(slug, "/");
                  }),
              },
              "+ New",
            )
          : null,
      ),
      spacesWrap,
    ),
    el("div", { class: "sb-search-wrap" }, searchInput),
    treeWrap,
    el(
      "div",
      { class: "sb-foot" },
      el("div", { class: "sb-user", title: user.email }, user.email),
      el(
        "div",
        { class: "sb-foot-links" },
        el("a", { class: "btn sm", href: "/shares", style: "flex:1" }, "Shares"),
        el("a", { class: "btn sm", href: "/settings/tokens", style: "flex:1" }, "Tokens"),
        el(
          "button",
          {
            class: "btn sm",
            style: "flex:1",
            onClick: async () => {
              await api("/auth/logout", { method: "POST" });
              location.href = "/";
            },
          },
          "Sign out",
        ),
      ),
    ),
  );

  searchInput.addEventListener("keydown", async (e) => {
    if (e.key === "Escape") {
      searchInput.value = "";
      searchQuery = "";
      searchHits = null;
      renderTree();
      return;
    }
    if (e.key !== "Enter" || !activeBucket) return;
    const q = searchInput.value.trim();
    searchQuery = q;
    if (!q) {
      searchHits = null;
      renderTree();
      return;
    }
    try {
      const res = await api<{ matches: { path: string; line: number; text: string }[] }>(
        `/api/search?bucket=${encodeURIComponent(activeBucket.slug)}&q=${encodeURIComponent(q)}&path=/`,
      );
      searchHits = res.matches || [];
      renderTree();
    } catch (err: any) {
      showError(err.message);
    }
  });
  searchInput.addEventListener("input", () => {
    if (!searchInput.value.trim() && searchHits !== null) {
      searchQuery = "";
      searchHits = null;
      renderTree();
    }
  });

  function renderSpacesList() {
    spacesWrap.replaceChildren();
    for (const b of buckets) {
      const letter = (b.title || b.slug).slice(0, 1).toUpperCase();
      const isActive = activeBucket?.slug === b.slug;
      const btn = el(
        "button",
        {
          class: `sb-space ${isActive ? "active" : ""}`,
          onClick: () => {
            searchInput.value = "";
            searchQuery = "";
            searchHits = null;
            void navigate(b.slug, "/");
          },
        },
        el("span", { class: "sb-space-icon" }, letter),
        el("span", { style: "overflow:hidden;text-overflow:ellipsis;white-space:nowrap" }, b.title || b.slug),
      );
      const more = el(
        "a",
        {
          class: "sb-space-more",
          href: `/settings/buckets/${encodeURIComponent(b.slug)}`,
          title: `${b.title || b.slug} settings`,
          "aria-label": `${b.title || b.slug} settings`,
        },
        "⋯",
      );
      spacesWrap.append(el("div", { class: `sb-space-row ${isActive ? "active" : ""}` }, btn, more));
    }
  }

  function renderTree() {
    treeWrap.replaceChildren();
    if (!activeBucket) return;

    if (searchHits !== null) {
      if (searchHits.length === 0) {
        treeWrap.append(el("div", { class: "muted", style: "padding:14px 8px;font-size:12.5px" }, `No matches for "${searchQuery}"`));
        return;
      }
      for (const m of searchHits) {
        const hitPath = normalizeFsPath(m.path);
        treeWrap.append(
          el(
            "a",
            {
              class: "sb-search-hit",
              href: workspaceUrl(activeBucket.slug, hitPath),
              onClick: (e: Event) => {
                e.preventDefault();
                void navigate(activeBucket!.slug, hitPath);
              },
            },
            el("div", { class: "hit-path" }, `${hitPath}:${m.line}`),
            el("div", { class: "hit-text" }, m.text.trim()),
          ),
        );
      }
      return;
    }

    const bucketSlug = activeBucket.slug;
    const renderLevel = (dirPath: string, depth: number) => {
      const entries = treeCache.get(cacheKey(bucketSlug, dirPath)) || [];
      for (const entry of entries) {
        const isDir = entry.type === "dir";
        const norm = normalizeFsPath(entry.path);
        const isOpen = isDir && expandedDirs.has(norm);
        const isActive = normalizeFsPath(activePath) === norm;
        const pad = 8 + depth * 14;

        const chev = isDir
          ? el("span", {
              class: `tree-chev ${isOpen ? "open" : ""}`,
              html: ICON_CHEV,
              onClick: async (e: Event) => {
                e.preventDefault();
                e.stopPropagation();
                if (expandedDirs.has(norm)) {
                  expandedDirs.delete(norm);
                  renderTree();
                } else {
                  expandedDirs.add(norm);
                  await fetchDirEntries(bucketSlug, norm).catch(() => []);
                  renderTree();
                }
              },
            })
          : el("span", { class: "tree-chev" });

        const item = el(
          "a",
          {
            class: `tree-item ${isDir ? "is-dir" : ""} ${isActive ? "active" : ""}`,
            style: `padding-left:${pad}px`,
            href: workspaceUrl(bucketSlug, norm),
            onClick: (e: Event) => {
              e.preventDefault();
              if (isDir) expandedDirs.add(norm);
              void navigate(bucketSlug, norm);
            },
          },
          chev,
          el("span", { class: "tree-icon", html: isDir ? ICON_FOLDER : ICON_FILE }),
          el("span", { class: "tree-name" }, entry.name),
          entry.share || entry.hasShares ? el("span", { class: "tree-dot", title: entry.hasShares ? "Shared (this item or inside)" : "Shared" }) : null,
        );
        treeWrap.append(item);
        if (isOpen) {
          renderLevel(norm, depth + 1);
        }
      }
    };
    renderLevel("/", 0);
  }

  // Upload helper
  async function uploadFilesToDir(bucket: Bucket, dirPath: string, files: File[]) {
    for (const f of files) {
      const dest = joinFsPath(dirPath, f.name);
      try {
        await api(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(dest)}`, {
          method: "PUT",
          headers: { "Content-Type": f.type || "application/octet-stream" },
          body: await f.arrayBuffer(),
        });
      } catch (err: any) {
        showError(`Upload ${f.name}: ${err.message}`);
        return;
      }
    }
    toast(`Uploaded ${files.length} file${files.length === 1 ? "" : "s"}`);
    await fetchDirEntries(bucket.slug, dirPath, true);
    renderTree();
    await renderCanvas();
  }

  const hiddenUploadInput = el("input", { type: "file", multiple: true, style: "display:none" }) as HTMLInputElement;
  hiddenUploadInput.addEventListener("change", async () => {
    if (!activeBucket) return;
    const files = Array.from(hiddenUploadInput.files || []);
    hiddenUploadInput.value = "";
    if (!files.length) return;
    const targetDir = activeIsDir ? activePath : parentFsPath(activePath);
    await uploadFilesToDir(activeBucket, targetDir, files);
  });
  wsEl.append(hiddenUploadInput);

  // Drag & drop upload on canvas body
  bodyEl.addEventListener("dragover", (e) => {
    if (!activeBucket || !activeIsDir) return;
    e.preventDefault();
    bodyEl.classList.add("drag-over");
  });
  bodyEl.addEventListener("dragleave", (e) => {
    if (e.target === bodyEl) bodyEl.classList.remove("drag-over");
  });
  bodyEl.addEventListener("drop", async (e) => {
    e.preventDefault();
    bodyEl.classList.remove("drag-over");
    if (!activeBucket || !activeIsDir) return;
    const files = Array.from(e.dataTransfer?.files || []);
    if (files.length) await uploadFilesToDir(activeBucket, activePath, files);
  });

  // Status pill reference for editor
  let statusPill: HTMLElement | null = null;
  function updateEditorStatus(status: string, detail?: string) {
    if (!statusPill) return;
    statusPill.className = "status-pill";
    if (status === "saved" || status === "synced") {
      statusPill.classList.add("ok");
      statusPill.textContent = status === "synced" ? "Synced" : "Saved";
    } else if (status === "error" || status === "offline") {
      statusPill.classList.add("err");
      statusPill.textContent = detail || status;
    } else if (status === "dirty") {
      statusPill.textContent = detail || "Unsaved...";
    } else {
      statusPill.textContent = detail || "Connecting...";
    }
  }

  function isViewingOtherBranch(): boolean {
    return Boolean(activeGitInfo?.isRepo && activeBranch && activeBranch !== activeGitInfo.headBranch);
  }

  async function refreshGitInfo(bucketSlug: string, path: string) {
    const prevRepo = activeGitInfo?.repoPath || null;
    try {
      const info = await api<GitRepoInfo>(
        `/api/git/info?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(path)}`,
      );
      activeGitInfo = info;
      if (!info.isRepo || info.repoPath !== prevRepo) {
        activeBranch = null;
      } else if (activeBranch && !(info.branches || []).some((b) => b.name === activeBranch)) {
        activeBranch = null;
      }
    } catch {
      activeGitInfo = null;
      activeBranch = null;
    }
  }

  function openGitCloneModal(info: GitRepoInfo) {
    const cloneUrl = info.cloneUrl || "";
    const cloneCmd = `git -c credential.helper= clone ${cloneUrl}`;
    const repoPath = normalizeFsPath(info.repoPath || "/");
    const pubShare = coveringSharesFor(sharesCache, repoPath).find((s) => s.access?.public && s.token && !s.file) || null;
    let publicCloneCmd = "";
    if (pubShare && pubShare.token) {
      const relIn = relWithinShare(pubShare.path, repoPath);
      const enc = encodeFsPath(relIn);
      const pubUrl = `${location.origin}/share/${encodeURIComponent(pubShare.token)}${enc ? "/" + enc : ""}.git`;
      publicCloneCmd = `git clone ${pubUrl}`;
    }
    const backdrop = el("div", { class: "modal-backdrop" });
    const close = () => backdrop.remove();
    const modal = el(
      "div",
      { class: "modal", style: "max-width:540px" },
      el("h3", {}, "Clone Git repository"),
      el("p", { class: "muted", style: "margin:0 0 10px;font-size:13px" }, `Authenticated clone & push (${info.repoPath || "/"}):`),
      el(
        "div",
        { class: "row", style: "gap:8px;margin-bottom:10px" },
        el(
          "code",
          {
            class: "mono",
            style: "flex:1;padding:8px 10px;background:var(--panel2);border:1px solid var(--line);border-radius:6px;font-size:12.5px;overflow-x:auto;white-space:nowrap",
          },
          cloneCmd,
        ),
        el("button", { class: "btn primary sm", onClick: () => copyText(cloneCmd) }, "Copy"),
      ),
      el(
        "p",
        { class: "muted", style: "margin:0 0 14px;font-size:12.5px;line-height:1.5" },
        "When prompted for credentials, enter any username (e.g. ",
        el("code", { class: "mono" }, "x-token"),
        ") and a Stache personal token as the password. ",
        el("a", { href: "/settings/tokens", style: "color:var(--accent)" }, "Manage tokens →"),
      ),
      el(
        "p",
        { class: "muted", style: "margin:0 0 14px;font-size:12.5px;line-height:1.5" },
        "Pushing to the default branch updates this folder live; other branches (and the public share clone) are read-only.",
      ),
      publicCloneCmd
        ? el(
            "div",
            { style: "padding-top:12px;border-top:1px solid var(--line);margin-bottom:14px" },
            el("p", { class: "muted", style: "margin:0 0 8px;font-size:13px" }, "Public share link (anonymous read-only clone):"),
            el(
              "div",
              { class: "row", style: "gap:8px" },
              el(
                "code",
                {
                  class: "mono",
                  style: "flex:1;padding:8px 10px;background:var(--panel2);border:1px solid var(--line);border-radius:6px;font-size:12.5px;overflow-x:auto;white-space:nowrap",
                },
                publicCloneCmd,
              ),
              el("button", { class: "btn sm", onClick: () => copyText(publicCloneCmd) }, "Copy"),
            ),
          )
        : null,
      el("div", { class: "modal-foot" }, el("button", { class: "btn sm", onClick: close }, "Close")),
    );
    backdrop.addEventListener("click", (e) => {
      if (e.target === backdrop) close();
    });
    backdrop.append(modal);
    document.body.append(backdrop);
  }

  function renderGitRepoBar(bucket: Bucket): HTMLElement | null {
    if (!activeGitInfo?.isRepo) return null;
    const info = activeGitInfo;
    const currentRef = activeBranch || info.headBranch || "main";
    const branches = info.branches || [];
    const onOtherBranch = isViewingOtherBranch();

    const select = el("select", {
      class: "git-branch-select mono",
      "aria-label": "Git branch",
      title: "Switch branch to browse",
    }) as HTMLSelectElement;

    if (branches.length === 0 && info.headBranch) {
      select.append(el("option", { value: info.headBranch }, `${info.headBranch} (empty)`));
    } else {
      for (const b of branches) {
        const opt = el(
          "option",
          { value: b.name },
          b.name === info.headBranch ? `${b.name} (default)` : b.name,
        ) as HTMLOptionElement;
        if (b.name === currentRef) opt.selected = true;
        select.append(opt);
      }
    }
    select.addEventListener("change", () => {
      const chosen = select.value;
      activeBranch = chosen === info.headBranch ? null : chosen;
      // If we're on a file that might not exist on the newly chosen branch, jump to repo root on switch.
      if (!activeIsDir && info.repoPath) {
        void navigate(bucket.slug, info.repoPath, "preview", true, true);
      } else {
        renderHeader();
        void renderCanvas();
      }
    });

    const bar = el(
      "div",
      { class: `git-repo-bar${onOtherBranch ? " is-branch-view" : ""}` },
      el(
        "div",
        { class: "git-repo-left" },
        el("span", { class: "badge git-badge" }, "git"),
        select,
        onOtherBranch
          ? el("span", { class: "muted", style: "font-size:12px" }, "Read-only branch view")
          : null,
      ),
      el(
        "div",
        { class: "git-repo-right" },
        onOtherBranch
          ? el(
              "button",
              {
                class: "btn sm",
                onClick: () => {
                  activeBranch = null;
                  if (info.repoPath) {
                    void navigate(bucket.slug, info.repoPath, "preview", true, true);
                  } else {
                    renderHeader();
                    void renderCanvas();
                  }
                },
              },
              `Back to ${info.headBranch || "main"}`,
            )
          : null,
        el("button", { class: "btn sm", onClick: () => openGitCloneModal(info) }, "Clone"),
      ),
    );
    return bar;
  }

  function renderHeader() {
    barEl.replaceChildren();
    statusPill = null;
    if (!activeBucket) {
      barEl.append(el("div", { class: "bar-left" }, el("span", { class: "muted" }, "No spaces yet")));
      return;
    }
    const bucket = activeBucket;
    const left = el("div", { class: "bar-left" });
    if (wsEl.classList.contains("sidebar-collapsed") || window.innerWidth <= 780) {
      left.append(el("button", { class: "btn ghost icon-only", title: "Show sidebar", html: ICON_SIDEBAR, onClick: toggleSidebar }));
    }

    // Breadcrumbs
    const crumbs = el("nav", { class: "crumbs" });
    const parts = activePath === "/" ? [] : activePath.replace(/^\/+|\/+$/g, "").split("/");
    if (parts.length === 0) {
      crumbs.append(el("span", { class: "here" }, bucket.title || bucket.slug));
    } else {
      crumbs.append(
        el(
          "a",
          {
            href: workspaceUrl(bucket.slug, "/"),
            onClick: (e: Event) => {
              e.preventDefault();
              void navigate(bucket.slug, "/");
            },
          },
          bucket.title || bucket.slug,
        ),
      );
      let acc = "";
      parts.forEach((part, idx) => {
        acc += "/" + part;
        const target = acc;
        crumbs.append(el("span", { class: "sep" }, "/"));
        if (idx === parts.length - 1) {
          crumbs.append(el("span", { class: "here" }, part));
        } else {
          crumbs.append(
            el(
              "a",
              {
                href: workspaceUrl(bucket.slug, target),
                onClick: (e: Event) => {
                  e.preventDefault();
                  void navigate(bucket.slug, target);
                },
              },
              part,
            ),
          );
        }
      });
    }
    left.append(crumbs);

    const coveringShares = coveringSharesFor(sharesCache, activePath);
    const containingShare = coveringShares[0] || null;
    const exactActiveShares = exactSharesFor(sharesCache, activePath);
    const refreshSharesView = async () => {
      sharesCache = await listBucketShares(bucket.slug);
      await fetchDirEntries(bucket.slug, activeIsDir ? activePath : parentFsPath(activePath), true).catch(() => {});
      renderTree();
      renderHeader();
      await renderCanvas();
    };
    const openSharing = () => {
      void openShareManager(bucket, activePath, activeIsDir, user, refreshSharesView);
    };
    if (containingShare) {
      const countSuffix = coveringShares.length > 1 ? ` · ${coveringShares.length} shares` : "";
      left.append(
        el(
          "button",
          {
            class: `badge share-badge ${containingShare.access.public ? "pub" : "priv"}`,
            style: "cursor:pointer",
            title: "Manage sharing",
            onClick: openSharing,
          },
          `${containingShare.access.public ? "Public" : "Shared"}${containingShare.access.write ? " · write" : ""}${countSuffix}`,
        ),
      );
    }

    // Right actions
    const right = el("div", { class: "bar-right" });
    const desktopActions = el("div", { class: "bar-actions desktop-actions" });
    const mobileActions = el("div", { class: "bar-actions mobile-actions" });
    const publicLink = () => {
      const base = shareLinkFor(bucket.slug, activePath, activeIsDir, sharesCache);
      return !activeIsDir && location.hash ? base + location.hash : base;
    };

    if (activeIsDir) {
      const doNewFile = async () => {
        const name = await promptModal("New document", "e.g. notes.md or app.html", "", "Create");
        if (!name) return;
        const dest = joinFsPath(activePath, name);
        const initial = isMarkdownPath(dest) ? `# ${name.replace(/\.[^.]+$/, "")}\n\n` : "";
        try {
          await api(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(dest)}`, {
            method: "PUT",
            headers: { "Content-Type": isMarkdownPath(dest) ? "text/markdown; charset=utf-8" : "text/plain; charset=utf-8" },
            body: initial,
          });
          await fetchDirEntries(bucket.slug, activePath, true);
          renderTree();
          await navigate(bucket.slug, dest, "edit");
        } catch (err: any) {
          showError(err.message);
        }
      };
      const doNewFolder = async () => {
        const name = await promptModal("New folder", "Folder name", "", "Create folder");
        if (!name) return;
        try {
          await api("/api/fs/dir", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ bucket: bucket.slug, path: joinFsPath(activePath, name) }),
          });
          await fetchDirEntries(bucket.slug, activePath, true);
          renderTree();
          await renderCanvas();
        } catch (err: any) {
          showError(err.message);
        }
      };
      const doUpload = () => hiddenUploadInput.click();
      const doShare = openSharing;
      const shareLabel = exactActiveShares.length > 0 ? "Share settings" : "Share";
      const onOtherBranch = isViewingOtherBranch();
      const canInitGit = Boolean(activeGitInfo?.enabled && !activeGitInfo.isRepo && activePath !== "/");
      const doInitGit = async () => {
        try {
          await api("/api/git/init", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ bucket: bucket.slug, path: activePath }),
          });
          await refreshGitInfo(bucket.slug, activePath);
          toast("Git repository initialized");
          renderHeader();
          await renderCanvas();
        } catch (err: any) {
          showError(err.message);
        }
      };

      if (!onOtherBranch) {
        desktopActions.append(
          el("button", { class: "btn sm", onClick: doNewFile }, "+ New file"),
          el("button", { class: "btn sm", onClick: doNewFolder }, "+ Folder"),
          el("button", { class: "btn sm primary", onClick: doUpload }, "Upload"),
        );
      }
      desktopActions.append(
        el("button", { class: "btn sm", onClick: doShare }, shareLabel),
        el("button", { class: "btn sm", onClick: () => copyText(publicLink()) }, "Copy link"),
      );
      if (canInitGit || activeGitInfo?.isRepo) {
        const desktopDirMore = el("button", {
          class: "btn ghost icon-only",
          title: "More actions",
          "aria-label": "More actions",
          "aria-haspopup": "menu",
          "aria-expanded": "false",
          html: ICON_MORE,
        });
        desktopDirMore.addEventListener("click", (e) => {
          e.preventDefault();
          e.stopPropagation();
          const items: ActionMenuItem[] = [];
          if (activeGitInfo?.isRepo) {
            items.push({ label: "Clone Git repo…", onClick: () => openGitCloneModal(activeGitInfo!) });
          } else if (canInitGit) {
            items.push({ label: "Initialize Git repo", onClick: doInitGit });
          }
          openActionMenu(desktopDirMore, items);
        });
        desktopActions.append(desktopDirMore);
      }

      const moreBtn = el("button", {
        class: "btn ghost icon-only",
        title: "More actions",
        "aria-label": "More actions",
        "aria-haspopup": "menu",
        "aria-expanded": "false",
        html: ICON_MORE,
      });
      moreBtn.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        const items: ActionMenuItem[] = [];
        if (!onOtherBranch) {
          items.push(
            { label: "New file", onClick: doNewFile },
            { label: "New folder", onClick: doNewFolder },
            { label: "Upload", onClick: doUpload },
            { label: "-" },
          );
        }
        if (activeGitInfo?.isRepo) {
          items.push({ label: "Clone Git repo…", onClick: () => openGitCloneModal(activeGitInfo!) });
        } else if (canInitGit) {
          items.push({ label: "Initialize Git repo", onClick: doInitGit });
        }
        items.push({ label: "Copy link", onClick: () => copyText(publicLink()) });
        openActionMenu(moreBtn, items);
      });
      mobileActions.append(el("button", { class: "btn sm", onClick: doShare }, shareLabel), moreBtn);
    } else {
      const isMd = isMarkdownPath(activePath);
      const isText = isEditableTextPath(activePath);
      const isSqlite = isSQLitePath(activePath);

      if (activeMode === "edit") {
        statusPill = el("span", { class: "status-pill" }, "Ready");
        right.append(statusPill);
      }

      const modes: { id: "preview" | "edit" | "raw" | "history"; label: string }[] = isSqlite
        ? [
            { id: "preview", label: "Preview" },
            { id: "history", label: "History" },
          ]
        : isMd
          ? [
              { id: "preview", label: "Preview" },
              { id: "edit", label: "Edit" },
              { id: "raw", label: "Raw" },
            ]
          : [
              { id: "preview", label: "Preview" },
              { id: "edit", label: "Edit" },
            ];
      const makeModeSeg = () => {
        const seg = el("div", { class: "seg" });
        for (const m of modes) {
          seg.append(
            el(
              "button",
              {
                class: activeMode === m.id ? "active" : "",
                onClick: async () => {
                  if (activeMode === m.id) return;
                  await cleanupEditor();
                  activeMode = m.id;
                  renderHeader();
                  await renderCanvas();
                },
              },
              m.label,
            ),
          );
        }
        return seg;
      };

      const doListen = async () => {
        // Must run synchronously inside the tap gesture to unlock audio on iOS Safari.
        const audio = createUnlockedAudio();
        const audioContext = createUnlockedAudioContext();
        await openListen(bucket.slug, activePath, audio, audioContext);
      };

      const shareLabel = coveringShares.length > 0 ? "Share settings" : "Share";
      const doShare = openSharing;
      const doCopy = () => copyText(publicLink());
      const doDelete = () => deleteEntry(bucket, activePath, false);

      if (isMd || isText || isSqlite) desktopActions.append(makeModeSeg());
      if (isMd && ttsEnabled) {
        desktopActions.append(
          el("button", { class: "btn sm", title: "Listen to this document", onClick: doListen }, "Listen"),
        );
      }
      desktopActions.append(
        el("button", { class: "btn sm", onClick: doShare }, shareLabel),
        el("button", { class: "btn sm", onClick: doCopy }, "Copy link"),
        el("a", { class: "btn sm", href: publicLink(), target: "_blank", rel: "noopener" }, "Open ↗"),
      );
      const desktopMore = el("button", {
        class: "btn ghost icon-only",
        title: "More actions",
        "aria-label": "More actions",
        "aria-haspopup": "menu",
        "aria-expanded": "false",
        html: ICON_MORE,
      });
      desktopMore.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        openActionMenu(desktopMore, [{ label: "Delete", danger: true, onClick: doDelete }]);
      });
      desktopActions.append(desktopMore);

      const mobileMenuItems: ActionMenuItem[] = [];
      if (isMd && ttsEnabled) mobileMenuItems.push({ label: "Listen", onClick: doListen });
      mobileMenuItems.push(
        { label: "Copy link", onClick: doCopy },
        { label: "Open ↗", href: publicLink() },
        { label: "-" },
        { label: "Delete", danger: true, onClick: doDelete },
      );
      if (isMd || isText || isSqlite) mobileActions.append(makeModeSeg());
      mobileActions.append(el("button", { class: "btn sm", onClick: doShare }, shareLabel));
      const mobileMore = el("button", {
        class: "btn ghost icon-only",
        title: "More actions",
        "aria-label": "More actions",
        "aria-haspopup": "menu",
        "aria-expanded": "false",
        html: ICON_MORE,
      });
      mobileMore.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        openActionMenu(mobileMore, mobileMenuItems);
      });
      mobileActions.append(mobileMore);
    }

    right.append(desktopActions, mobileActions);
    barEl.append(left, right);
  }

  async function renderSQLiteHistory(bucket: Bucket, filePath: string, host: HTMLElement) {
    const scroll = el("div", { class: "canvas-scroll" });
    const inner = el("div", { class: "canvas-inner" });
    const title = el("div", { class: "folder-head" }, el("div", {}, el("h1", {}, "SQLite history"), el("div", { class: "sub mono" }, filePath)));
    const layout = el("div", { style: "display:grid;grid-template-columns:minmax(220px,300px) minmax(0,1fr);gap:16px;align-items:start" });
    const commitsEl = el("div", { class: "card", style: "padding:8px" });
    const diffEl = el("div", { class: "card", style: "min-width:0;overflow:auto" });
    layout.append(commitsEl, diffEl);
    inner.append(title, layout);
    scroll.append(inner);
    host.replaceChildren(scroll);

    const loadDiff = async (sha: string) => {
      diffEl.replaceChildren(el("div", { class: "muted", style: "padding:14px" }, "Loading diff…"));
      try {
        const res = await api<any>("/api/fs/sqlite/diff", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ bucket: bucket.slug, path: filePath, to_sha: sha }),
        });
        const parts: Node[] = [];
        const head = el("div", { style: "padding:12px 14px;border-bottom:1px solid var(--border)" });
        head.append(el("strong", {}, `Changes: ${res.totalChanges ?? 0} row(s)`));
        if (res.truncated) head.append(el("span", { class: "badge", style: "margin-left:8px" }, "truncated"));
        if (res.fromSha || res.toSha) {
          head.append(el("div", { class: "muted mono", style: "font-size:11px;margin-top:4px" }, `${(res.fromSha || "empty").slice(0, 10)} → ${(res.toSha || "working").slice(0, 10)}`));
        }
        parts.push(head);
        if (res.schema?.length) {
          const box = el("div", { style: "padding:10px 14px;border-bottom:1px solid var(--border)" });
          box.append(el("div", { class: "muted", style: "font-size:11px;text-transform:uppercase;letter-spacing:.04em;margin-bottom:6px" }, "Schema"));
          for (const sc of res.schema) {
            box.append(el("div", { class: "mono", style: "font-size:12px;padding:2px 0" }, `${sc.change === "added" ? "+" : sc.change === "removed" ? "-" : "~"} ${sc.type} ${sc.name}`));
          }
          parts.push(box);
        }
        if (!res.tables?.length) {
          parts.push(el("div", { class: "empty", style: "padding:20px" }, "No row changes."));
        }
        for (const td of res.tables) {
          const sec = el("div", { style: "padding:10px 14px;border-bottom:1px solid var(--border)" });
          sec.append(
            el(
              "div",
              { style: "display:flex;gap:8px;align-items:center;flex-wrap:wrap;margin-bottom:6px" },
              el("strong", { class: "mono" }, td.name),
              el("span", { class: "badge pub" }, `+${td.insertedCount}`),
              el("span", { class: "badge" }, `~${td.updatedCount}`),
              el("span", { class: "badge danger" }, `-${td.deletedCount}`),
              td.truncated ? el("span", { class: "badge" }, "truncated") : null,
            ),
          );
          if (td.addedColumns?.length) sec.append(el("div", { class: "muted mono", style: "font-size:11px" }, `added columns: ${td.addedColumns.join(", ")}`));
          if (td.removedColumns?.length) sec.append(el("div", { class: "muted mono", style: "font-size:11px" }, `removed columns: ${td.removedColumns.join(", ")}`));
          for (const ch of td.changes || []) {
            let text = "";
            if (ch.type === "updated") {
              const cols = Object.keys(ch.changes || {}).sort();
              text = `~ ${JSON.stringify(ch.pk || {})}  ` + cols.map((c) => `${c}: ${JSON.stringify(ch.changes[c].from)} → ${JSON.stringify(ch.changes[c].to)}`).join("  ");
            } else {
              text = `${ch.type === "inserted" ? "+" : "-"} ${JSON.stringify(ch.row || {})}`;
            }
            sec.append(el("pre", { class: "mono", style: "margin:4px 0;font-size:12px;white-space:pre-wrap;word-break:break-word" }, text));
          }
          parts.push(sec);
        }
        diffEl.replaceChildren(...parts);
      } catch (err: any) {
        diffEl.replaceChildren(el("div", { class: "error", style: "margin:14px" }, err.message));
      }
    };

    try {
      const hist = await api<{ enabled: boolean; entries: { sha: string; shortSha: string; timestamp: string; message: string }[] }>(
        `/api/history?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(filePath)}&limit=30`,
      );
      if (!hist.enabled || !hist.entries?.length) {
        commitsEl.replaceChildren(el("div", { class: "empty", style: "padding:14px" }, hist.enabled ? "No commits for this database yet." : "Git history is disabled."));
        diffEl.replaceChildren(el("div", { class: "empty", style: "padding:14px" }, "Nothing to diff."));
        return;
      }
      const buttons: HTMLButtonElement[] = [];
      for (const entry of hist.entries) {
        const btn = el(
          "button",
          {
            class: "btn ghost sm",
            style: "display:block;width:100%;text-align:left;padding:8px;margin-bottom:4px",
            onClick: () => {
              for (const b of buttons) b.classList.remove("primary");
              btn.classList.add("primary");
              void loadDiff(entry.sha);
            },
          },
          el("div", { class: "mono", style: "font-size:12px" }, entry.shortSha),
          el("div", { style: "font-size:12px;white-space:normal" }, entry.message),
          el("div", { class: "muted", style: "font-size:11px" }, new Date(entry.timestamp).toLocaleString()),
        ) as HTMLButtonElement;
        buttons.push(btn);
        commitsEl.append(btn);
      }
      buttons[0]!.classList.add("primary");
      void loadDiff(hist.entries[0]!.sha);
    } catch (err: any) {
      commitsEl.replaceChildren(el("div", { class: "error", style: "margin:14px" }, err.message));
    }
  }

  async function renderCanvas() {
    showError("");
    if (!activeBucket) {
      bodyEl.replaceChildren(
        el(
          "div",
          { class: "canvas-scroll" },
          el(
            "div",
            { class: "canvas-inner" },
            el("div", { class: "card" }, el("div", { class: "empty" }, el("strong", {}, "No spaces yet"), "Create a space to start adding files and artifacts.")),
          ),
        ),
      );
      return;
    }

    const bucket = activeBucket;

    if (activeIsDir) {
      const onOtherBranch = isViewingOtherBranch();
      let entries: Entry[] = [];
      if (onOtherBranch && activeBranch) {
        try {
          const res = await api<{ entries: Entry[] }>(
            `/api/git/list?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}&ref=${encodeURIComponent(activeBranch)}`,
          );
          entries = res.entries || [];
        } catch (err: any) {
          showError(err.message);
          return;
        }
      } else {
        entries = await fetchDirEntries(bucket.slug, activePath, true);
      }
      renderTree();

      const inner = el("div", { class: "canvas-inner" });
      const title = activePath === "/" ? bucket.title || bucket.slug : activePath.split("/").pop() || activePath;
      const countText = `${entries.length} item${entries.length === 1 ? "" : "s"}`;
      inner.append(
        el(
          "div",
          { class: "folder-head" },
          el("div", {}, el("h1", {}, title), el("div", { class: "sub" }, `${activePath} · ${countText}`)),
        ),
      );
      const gitBar = renderGitRepoBar(bucket);
      if (gitBar) inner.append(gitBar);

      // Highlight interactive HTML artifact if index.html exists (on default working tree)
      const indexHtml = !onOtherBranch ? entries.find((e) => e.type === "file" && e.name.toLowerCase() === "index.html") : undefined;
      if (indexHtml) {
        inner.append(
          el(
            "div",
            { class: "artifact-callout" },
            el(
              "div",
              { class: "callout-text" },
              el("strong", {}, "Interactive artifact ready"),
              el("small", {}, "This folder contains an index.html entry point."),
            ),
            el(
              "div",
              { class: "row" },
              el(
                "button",
                {
                  class: "btn primary sm",
                  onClick: () => void navigate(bucket.slug, normalizeFsPath(indexHtml.path)),
                },
                "Preview artifact",
              ),
              el(
                "a",
                { class: "btn sm", href: viewerUrl(bucket.slug, activePath === "/" ? "" : activePath, true), target: "_blank", rel: "noopener" },
                "Open full page ↗",
              ),
            ),
          ),
        );
      }

      const list = el("div", { class: "file-list" });
      if (activePath !== "/") {
        const parent = parentFsPath(activePath);
        list.append(
          el(
            "div",
            { class: "file-row is-dir" },
            el("span", { class: "f-icon", html: ICON_FOLDER }),
            el(
              "a",
              {
                class: "f-link",
                href: workspaceUrl(bucket.slug, parent),
                onClick: (e: Event) => {
                  e.preventDefault();
                  void navigate(bucket.slug, parent);
                },
              },
              el("span", { class: "f-name mono" }, ".."),
            ),
            el("span", { class: "f-ext" }),
            el("span"),
            el("span"),
          ),
        );
      }

      for (const entry of entries) {
        const isDir = entry.type === "dir";
        const norm = normalizeFsPath(entry.path);
        const ext = isDir ? "" : extOf(entry.name);
        const linkHref = workspaceUrl(bucket.slug, norm);
        const shareLink = shareLinkFor(bucket.slug, norm, isDir, sharesCache);

        const rowMenuItems: ActionMenuItem[] = [];
        if (!onOtherBranch) {
          if (!isDir && isMarkdownPath(entry.name)) {
            rowMenuItems.push({ label: "Edit", onClick: () => void navigate(bucket.slug, norm, "edit") });
          }
          rowMenuItems.push(
            {
              label: "Sharing…",
              onClick: () =>
                void openShareManager(bucket, norm, isDir, user, async () => {
                  sharesCache = await listBucketShares(bucket.slug);
                  await fetchDirEntries(bucket.slug, activePath, true).catch(() => {});
                  renderTree();
                  renderHeader();
                  await renderCanvas();
                }),
            },
            { label: "Copy link", onClick: () => copyText(shareLink) },
            { label: "-" },
            { label: "Delete", danger: true, onClick: () => deleteEntry(bucket, norm, isDir) },
          );
        }
        const rowMenuBtn = el("button", {
          class: "btn ghost icon-only",
          title: "More actions",
          "aria-label": `Actions for ${entry.name}`,
          "aria-haspopup": "menu",
          "aria-expanded": "false",
          html: ICON_MORE,
        });
        rowMenuBtn.addEventListener("click", (e) => {
          e.preventDefault();
          e.stopPropagation();
          openActionMenu(rowMenuBtn, rowMenuItems);
        });
        const rowActions = onOtherBranch ? el("span") : el("div", { class: "f-actions" }, rowMenuBtn);

        list.append(
          el(
            "div",
            { class: `file-row ${isDir ? "is-dir" : ""}` },
            el("span", { class: "f-icon", html: isDir ? ICON_FOLDER : ICON_FILE }),
            el(
              "a",
              {
                class: "f-link",
                href: linkHref,
                onClick: (e: Event) => {
                  e.preventDefault();
                  if (isDir) expandedDirs.add(norm);
                  void navigate(bucket.slug, norm, undefined, true, isDir);
                },
              },
              el("span", { class: "f-name" }, isDir ? `${entry.name}/` : entry.name),
              entry.share
                ? el("span", { class: "badge pub" }, "shared")
                : entry.hasShares
                  ? el("span", { class: "badge share-inside" }, "shares inside")
                  : null,
            ),
            el("span", { class: "f-ext" }, ext ? ext.slice(0, 5) : ""),
            el("span", { class: "f-size" }, isDir ? "Folder" : formatSize(entry.size)),
            rowActions,
          ),
        );
      }

      if (entries.length === 0) {
        list.append(
          el(
            "div",
            { class: "empty" },
            el("strong", {}, "This folder is empty"),
            "Drop files here, click Upload, or create a new Markdown doc.",
          ),
        );
      }

      inner.append(list);
      bodyEl.replaceChildren(el("div", { class: "canvas-scroll" }, inner), dropOverlay);
      return;
    }

    // File view on another Git branch (read-only)
    if (isViewingOtherBranch() && activeBranch) {
      const inner = el("div", { class: "canvas-inner" });
      const gitBar = renderGitRepoBar(bucket);
      if (gitBar) inner.append(gitBar);
      try {
        const text = await apiText(
          `/api/git/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}&ref=${encodeURIComponent(activeBranch)}`,
        );
        inner.append(
          el(
            "div",
            { class: "card", style: "overflow:hidden" },
            el(
              "div",
              { class: "code-bar" },
              el("span", { class: "mono" }, `${activePath} @ ${activeBranch}`),
              el("button", { class: "btn sm", onClick: () => copyText(text) }, "Copy"),
            ),
            el("pre", { class: "mono git-file-pre" }, text),
          ),
        );
        bodyEl.replaceChildren(el("div", { class: "canvas-scroll" }, inner));
      } catch (err: any) {
        showError(err.message);
      }
      return;
    }

    // File view: Preview | Edit | Raw | SQLite History
    if (activeMode === "history" && isSQLitePath(activePath)) {
      await renderSQLiteHistory(bucket, activePath, bodyEl);
      return;
    }

    if (activeMode === "edit" && isMarkdownPath(activePath)) {
      try {
        activeEditor = await mountMarkdownEditor({
          container: bodyEl,
          bucket,
          filePath: activePath,
          user: user!,
          shares: sharesCache,
          onStatus: updateEditorStatus,
        });
      } catch (err: any) {
        showError(`Editor failed: ${err.message}`);
      }
      return;
    }

    if (activeMode === "edit" && isEditableTextPath(activePath)) {
      try {
        const text = await apiText(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}`);
        const ta = el("textarea", { class: "code-textarea", spellcheck: "false" }) as HTMLTextAreaElement;
        ta.value = text;
        let savedText = text;

        const saveNow = async () => {
          updateEditorStatus("dirty", "Saving...");
          await api(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}`, {
            method: "PUT",
            headers: { "Content-Type": "text/plain; charset=utf-8" },
            body: ta.value,
          });
          savedText = ta.value;
          activeCodeDirty = false;
          updateEditorStatus("saved");
        };
        activeCodeSave = saveNow;
        updateEditorStatus("saved");

        ta.addEventListener("input", () => {
          activeCodeDirty = ta.value !== savedText;
          updateEditorStatus(activeCodeDirty ? "dirty" : "saved");
        });
        ta.addEventListener("keydown", (e) => {
          if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
            e.preventDefault();
            void saveNow().catch((err: any) => updateEditorStatus("error", err.message));
          }
          if (e.key === "Tab") {
            e.preventDefault();
            const start = ta.selectionStart;
            const end = ta.selectionEnd;
            ta.value = ta.value.slice(0, start) + "  " + ta.value.slice(end);
            ta.selectionStart = ta.selectionEnd = start + 2;
          }
        });

        const bar = el(
          "div",
          { class: "code-bar" },
          el("span", { class: "mono" }, activePath),
          el(
            "button",
            {
              class: "btn primary sm",
              onClick: () => void saveNow().catch((err: any) => updateEditorStatus("error", err.message)),
            },
            "Save (⌘S)",
          ),
        );
        bodyEl.replaceChildren(el("div", { class: "code-stage" }, bar, ta));
        ta.focus();
      } catch (err: any) {
        showError(err.message);
      }
      return;
    }

    if (activeMode === "raw") {
      try {
        const text = await apiText(`/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}`);
        const bar = el(
          "div",
          { class: "code-bar" },
          el("span", { class: "mono" }, activePath),
          el("button", { class: "btn sm", onClick: () => copyText(text, "Copied contents") }, "Copy raw"),
        );
        bodyEl.replaceChildren(el("div", { class: "code-stage" }, bar, el("pre", { class: "raw-pre" }, text)));
      } catch (err: any) {
        showError(err.message);
      }
      return;
    }

    // Preview mode: full-bleed sandboxed iframe (with zero duplicate inner chrome!)
    const nextUrl = `${viewerUrl(bucket.slug, activePath, false)}?_t=${Date.now()}`;
    const iframe = el("iframe", {
      class: "canvas-iframe",
      src: `/api/open?next=${encodeURIComponent(nextUrl)}${location.hash || ""}`,
      title: activePath,
    });
    bodyEl.replaceChildren(iframe);
  }

  async function navigate(
    bucketSlug: string,
    targetPath: string,
    mode?: "preview" | "edit" | "raw" | "history",
    push = true,
    forceIsDir?: boolean,
  ) {
    ttsHandle?.close();
    ttsHandle = null;
    if (window.innerWidth <= 780) wsEl.classList.add("sidebar-collapsed");
    await cleanupEditor();
    const bucket = buckets.find((b) => b.slug.toLowerCase() === bucketSlug.toLowerCase());
    if (!bucket) return;

    const bucketChanged = !activeBucket || activeBucket.slug !== bucket.slug;
    activeBucket = bucket;
    activePath = normalizeFsPath(targetPath);

    // Determine dir vs file
    let isDir = forceIsDir !== undefined ? forceIsDir : activePath === "/";
    if (forceIsDir === undefined && !isDir) {
      try {
        const st = await api<{ type: string }>(
          `/api/fs/stat?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(activePath)}`,
        );
        isDir = st.type === "dir";
      } catch {
        isDir = false;
      }
    }
    activeIsDir = isDir;
    activeMode = mode ?? "preview";

    const targetUrl = workspaceUrl(bucket.slug, activePath);
    if (push && location.pathname !== targetUrl) {
      history.pushState(null, "", targetUrl);
    }

    if (bucketChanged) {
      sharesCache = await listBucketShares(bucket.slug);
    }
    await refreshGitInfo(bucket.slug, activePath);
    await expandAncestors(bucket.slug, activeIsDir ? activePath : parentFsPath(activePath));
    renderSpacesList();
    renderHeader();
    renderTree();
    await renderCanvas();
  }

  // Handle link clicks inside the preview iframe cleanly!
  window.addEventListener("message", (ev: MessageEvent) => {
    const ifr = document.querySelector("iframe.canvas-iframe") as HTMLIFrameElement | null;
    if (!ifr || ev.source !== ifr.contentWindow) return;
    const payload = ev.data;
    if (!payload || typeof payload.path !== "string") return;
    if (!payload.path.startsWith("/s/") || payload.path.startsWith("//")) return;
    if (payload.type === "stache:navigate") {
      const p = parseViewerPathname(payload.path);
      if (p) {
        const b = buckets.find((x) => x.slug.toLowerCase() === p.bucket.toLowerCase());
        if (b) {
          const hash = typeof payload.hash === "string" && payload.hash.startsWith("#") ? payload.hash : "";
          void navigate(b.slug, p.rel, undefined, true).then(() => {
            if (hash) history.replaceState(null, "", location.pathname + location.search + hash);
          });
          return;
        }
      }
    } else if (payload.type === "stache:location" && activeMode === "preview") {
      const hash = typeof payload.hash === "string" && payload.hash.startsWith("#") ? payload.hash : "";
      if (hash !== location.hash) {
        history.replaceState(null, "", location.pathname + location.search + hash);
      }
    }
  });

  window.addEventListener("popstate", () => {
    const p = parseWorkspaceLocation(buckets);
    if (p) {
      void navigate(p.bucket, p.rel, undefined, false);
    }
  });

  if (activeBucket) {
    await navigate(activeBucket.slug, activePath, undefined, false);
  } else {
    renderSpacesList();
    renderHeader();
    await renderCanvas();
  }
}

// ── Shared Viewer Frame (/s/<bucket>/<path>) ─────────────────────────────

async function renderShareFrame(root: HTMLElement, user: User | null) {
  let adminBuckets: Bucket[] = [];
  if (user) {
    try {
      const res = await api<{ buckets: Bucket[] }>("/api/buckets");
      adminBuckets = res.buckets || [];
    } catch {
      adminBuckets = [];
    }
  }

  let ttsEnabled = false;
  if (user) {
    try {
      const st = await api<{ tts?: boolean }>("/api/ai/status");
      ttsEnabled = Boolean(st?.tts);
    } catch {
      ttsEnabled = false;
    }
  }
  let ttsHandle: TTSPlayerHandle | null = null;
  const openListen = async (bucketSlug: string, filePath: string, audio: HTMLAudioElement, audioContext: AudioContext | null) => {
    try {
      const text = await apiText(`/api/fs/file?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(filePath)}`);
      ttsHandle?.close();
      ttsHandle = openTTSPlayer({
        bucket: bucketSlug,
        path: filePath,
        markdown: text,
        title: filePath.split("/").filter(Boolean).pop() || "Document",
        audio,
        audioContext,
        onClose: () => {
          ttsHandle = null;
        },
      });
    } catch (err: any) {
      audio.remove();
      if (audioContext) void audioContext.close().catch(() => {});
      toast(`Listen failed: ${err.message}`);
    }
  };

  let currentPathname = location.pathname;
  let currentSearch = location.search;
  let currentHash = location.hash;
  let editing = false;
  let activeEditor: EditorHandle | null = null;
  let activeCodeSave: (() => Promise<void>) | null = null;
  let activeCodeDirty = false;
  let accessInfo: { bucket: string; title: string; isAdmin: boolean; canRead: boolean; canWrite: boolean; share: Share | null } | null = null;

  const shell = el("div", { class: "frame-shell" });
  const bar = el("header", { class: "topbar" });
  const stage = el("div", { class: "canvas-body" });
  shell.append(bar, stage);
  root.replaceChildren(shell);

  const iframe = el("iframe", { class: "canvas-iframe", title: "Stache viewer" }) as HTMLIFrameElement;

  const frameUploadInput = el("input", { type: "file", multiple: true, style: "display:none" }) as HTMLInputElement;
  frameUploadInput.addEventListener("change", async () => {
    const parsed = parseViewerPathname(currentPathname);
    const files = Array.from(frameUploadInput.files || []);
    frameUploadInput.value = "";
    if (!parsed || !files.length) return;
    const bSlug = accessInfo?.bucket || parsed.bucket;
    const targetDir = parsed.isDir ? parsed.rel : parentFsPath(parsed.rel);
    for (const f of files) {
      try {
        await api(`/api/fs/file?bucket=${encodeURIComponent(bSlug)}&path=${encodeURIComponent(joinFsPath(targetDir, f.name))}`, {
          method: "PUT",
          headers: { "Content-Type": f.type || "application/octet-stream" },
          body: await f.arrayBuffer(),
        });
      } catch (err: any) {
        toast(`Upload failed: ${err.message}`);
        return;
      }
    }
    toast(`Uploaded ${files.length} file${files.length === 1 ? "" : "s"}`);
    loadIframe(true);
  });
  shell.append(frameUploadInput);

  const stopEditing = async () => {
    if (activeEditor) {
      try {
        await activeEditor.flush();
      } catch {
        // best effort
      }
      activeEditor.destroy();
      activeEditor = null;
    }
    if (activeCodeDirty && activeCodeSave) {
      try {
        await activeCodeSave();
      } catch {
        // best effort
      }
    }
    activeCodeDirty = false;
    activeCodeSave = null;
    editing = false;
  };

  async function refreshAccess() {
    const parsed = parseViewerPathname(currentPathname);
    if (!parsed) {
      accessInfo = null;
      return;
    }
    try {
      const qs = new URLSearchParams({ bucket: parsed.bucket, path: parsed.rel });
      const shareToken = new URLSearchParams(currentSearch).get("share");
      if (shareToken) qs.set("share", shareToken);
      accessInfo = await api(`/api/access?${qs.toString()}`);
    } catch {
      accessInfo = null;
    }
  }

  function preserveShareSearch(search: string): string {
    const token = new URLSearchParams(currentSearch).get("share");
    if (!token) return search;
    const params = new URLSearchParams(search.startsWith("?") ? search.slice(1) : search);
    if (!params.has("share")) params.set("share", token);
    const out = params.toString();
    return out ? `?${out}` : "";
  }

  function adminBucketFor(bucketSeg: string): Bucket | null {
    return (
      adminBuckets.find(
        (b) => b.slug.toLowerCase() === bucketSeg.toLowerCase() || b.title.toLowerCase() === bucketSeg.toLowerCase(),
      ) || null
    );
  }

  let statusPill: HTMLElement | null = null;
  function updateStatus(status: string, detail?: string) {
    if (!statusPill) return;
    statusPill.className = "status-pill";
    if (status === "saved" || status === "synced") {
      statusPill.classList.add("ok");
      statusPill.textContent = status === "synced" ? "Synced" : "Saved";
    } else if (status === "error" || status === "offline") {
      statusPill.classList.add("err");
      statusPill.textContent = detail || status;
    } else {
      statusPill.textContent = detail || "Saving...";
    }
  }

  function renderBar() {
    bar.replaceChildren();
    statusPill = null;
    const parsed = parseViewerPathname(currentPathname);
    const bucketSeg = parsed?.bucket || "";
    const rel = parsed?.rel || "/";
    const isDir = parsed?.isDir ?? true;
    const adminBucket = adminBucketFor(bucketSeg);
    const next = currentPathname + currentSearch;
    const directSrc = `/api/open?next=${encodeURIComponent(next)}`;

    // Left: brand + live clickable breadcrumbs
    const crumbs = el("nav", { class: "crumbs" });
    const parts = rel === "/" ? [] : rel.replace(/^\/+|\/+$/g, "").split("/");
    if (bucketSeg) {
      if (parts.length === 0) {
        crumbs.append(el("span", { class: "here" }, adminBucket?.title || bucketSeg));
      } else {
        crumbs.append(
          el(
            "a",
            {
              href: viewerUrl(bucketSeg, "", true) + preserveShareSearch(""),
              onClick: (e: Event) => {
                e.preventDefault();
                void goTo(viewerUrl(bucketSeg, "", true), "", true);
              },
            },
            adminBucket?.title || bucketSeg,
          ),
        );
        let acc = "";
        parts.forEach((part, idx) => {
          acc += "/" + part;
          const isLast = idx === parts.length - 1;
          const target = viewerUrl(bucketSeg, acc, isLast ? isDir : true);
          crumbs.append(el("span", { class: "sep" }, "/"));
          if (isLast) {
            crumbs.append(el("span", { class: "here" }, part));
          } else {
            crumbs.append(
              el(
                "a",
                {
                  href: target + preserveShareSearch(""),
                  onClick: (e: Event) => {
                    e.preventDefault();
                    void goTo(target, "", true);
                  },
                },
                part,
              ),
            );
          }
        });
      }
    }

    const left = el(
      "div",
      { class: "bar-left" },
      el("a", { class: "brand", href: "/" }, el("span", { class: "dot" }), "stache"),
      el("span", { class: "muted", style: "opacity:0.4" }, "/"),
      crumbs,
    );

    // Right: primary actions on desktop, share/edit + overflow menu on mobile
    const right = el("div", { class: "bar-right" });
    const desktopActions = el("div", { class: "bar-actions desktop-actions" });
    const mobileActions = el("div", { class: "bar-actions mobile-actions" });
    const mobileMenuItems: ActionMenuItem[] = [];
    const folderPath = isDir ? currentPathname : currentPathname.replace(/[^/]+$/, "");
    const isFilesView = new URLSearchParams(currentSearch).get("view") === "files";

    if (editing) {
      statusPill = el("span", { class: "status-pill" }, "Synced");
      right.append(statusPill);
      const doneBtn = () =>
        el(
          "button",
          {
            class: "btn primary sm",
            onClick: async () => {
              await stopEditing();
              loadIframe(true);
              renderBar();
            },
          },
          "Done",
        );
      desktopActions.append(doneBtn());
      mobileActions.append(doneBtn());
    } else {
      const hasReadAccess = Boolean(accessInfo?.canRead || adminBucket);
      const canWrite = Boolean(accessInfo?.canWrite || adminBucket);
      const bucketSlug = accessInfo?.bucket || adminBucket?.slug || bucketSeg;
      const syntheticBucket: Bucket = adminBucket || {
        slug: bucketSlug,
        title: accessInfo?.title || bucketSeg,
        description: "",
        admins: { emails: [], roles: [] },
        isAdmin: false,
      };

      const doListen = async () => {
        // Must run synchronously inside the tap gesture to unlock audio on iOS Safari.
        const audio = createUnlockedAudio();
        const audioContext = createUnlockedAudioContext();
        await openListen(bucketSlug, rel, audio, audioContext);
      };

      const doEditMarkdown = async () => {
        editing = true;
        renderBar();
        try {
          const shares = accessInfo?.share ? [accessInfo.share] : adminBucket ? await listBucketShares(adminBucket.slug) : [];
          activeEditor = await mountMarkdownEditor({
            container: stage,
            bucket: syntheticBucket,
            filePath: rel,
            user: user || { email: "guest@local", name: "Guest" },
            shares,
            onStatus: updateStatus,
          });
        } catch (err: any) {
          editing = false;
          toast(`Edit failed: ${err.message}`);
          loadIframe(false);
          renderBar();
        }
      };

      const doEditText = async () => {
        editing = true;
        renderBar();
        try {
          const text = await apiText(`/api/fs/file?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(rel)}`);
          const ta = el("textarea", { class: "code-textarea", spellcheck: "false" }) as HTMLTextAreaElement;
          ta.value = text;
          let savedText = text;
          const saveNow = async () => {
            updateStatus("dirty", "Saving...");
            await api(`/api/fs/file?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(rel)}`, {
              method: "PUT",
              headers: { "Content-Type": "text/plain; charset=utf-8" },
              body: ta.value,
            });
            savedText = ta.value;
            activeCodeDirty = false;
            updateStatus("saved");
          };
          activeCodeSave = saveNow;
          updateStatus("saved");
          ta.addEventListener("input", () => {
            activeCodeDirty = ta.value !== savedText;
            updateStatus(activeCodeDirty ? "dirty" : "saved");
          });
          ta.addEventListener("keydown", (e) => {
            if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
              e.preventDefault();
              void saveNow().catch((err: any) => updateStatus("error", err.message));
            }
          });
          stage.replaceChildren(
            el(
              "div",
              { class: "code-stage" },
              el(
                "div",
                { class: "code-bar" },
                el("span", { class: "mono" }, rel),
                el("button", { class: "btn primary sm", onClick: () => void saveNow().catch((err: any) => updateStatus("error", err.message)) }, "Save (⌘S)"),
              ),
              ta,
            ),
          );
          ta.focus();
        } catch (err: any) {
          editing = false;
          toast(`Edit failed: ${err.message}`);
          loadIframe(false);
          renderBar();
        }
      };

      const doNewFile = async () => {
        const name = await promptModal("New file", "e.g. notes.md or app.html", "", "Create");
        if (!name) return;
        const dest = joinFsPath(rel, name);
        try {
          await api(`/api/fs/file?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(dest)}`, {
            method: "PUT",
            headers: { "Content-Type": isMarkdownPath(dest) ? "text/markdown; charset=utf-8" : "text/plain; charset=utf-8" },
            body: isMarkdownPath(dest) ? `# ${name.replace(/\.[^.]+$/, "")}\n\n` : "",
          });
          await goTo(viewerUrl(bucketSlug, dest, false), "", true);
        } catch (err: any) {
          toast(err.message);
        }
      };

      if (ttsEnabled && !isDir && isMarkdownPath(rel)) {
        desktopActions.append(
          el("button", { class: "btn sm", title: "Listen to this document", onClick: doListen }, "Listen"),
        );
        mobileMenuItems.push({ label: "Listen", onClick: doListen });
      }

      if (canWrite && !isDir && isMarkdownPath(rel)) {
        desktopActions.append(el("button", { class: "btn primary sm", onClick: doEditMarkdown }, "Edit"));
        mobileActions.append(el("button", { class: "btn primary sm", onClick: doEditMarkdown }, "Edit"));
      } else if (canWrite && !isDir && isEditableTextPath(rel)) {
        desktopActions.append(el("button", { class: "btn primary sm", onClick: doEditText }, "Edit"));
        mobileActions.append(el("button", { class: "btn primary sm", onClick: doEditText }, "Edit"));
      } else if (canWrite && isDir) {
        desktopActions.append(
          el("button", { class: "btn sm", onClick: doNewFile }, "+ New file"),
          el("button", { class: "btn sm primary", onClick: () => frameUploadInput.click() }, "Upload"),
        );
        mobileActions.append(el("button", { class: "btn primary sm", onClick: doNewFile }, "+ New file"));
        mobileMenuItems.push({ label: "Upload", onClick: () => frameUploadInput.click() });
      }

      const folderRel = isDir ? rel : parentFsPath(rel);
      const toggleFilesView = () => {
        if (isFilesView) {
          void goTo(folderPath, "", true);
        } else {
          void goTo(folderPath, "?view=files", true);
        }
      };
      if (hasReadAccess) {
        if (adminBucket) {
          desktopActions.append(el("a", { class: "btn sm", href: workspaceUrl(adminBucket.slug, folderRel) }, "Files"));
          mobileMenuItems.push({ label: "Files", href: workspaceUrl(adminBucket.slug, folderRel), target: "_self" });
        } else if (!accessInfo?.share?.file) {
          desktopActions.append(el("button", { class: "btn sm", onClick: toggleFilesView }, isFilesView ? "View" : "Files"));
          mobileMenuItems.push({ label: isFilesView ? "View" : "Files", onClick: toggleFilesView });
        }
        desktopActions.append(el("a", { class: "btn sm", href: directSrc, target: "_blank", rel: "noopener" }, "Direct ↗"));
        mobileMenuItems.push({ label: "Direct ↗", href: directSrc });
      }
    }

    if (user) {
      desktopActions.append(el("span", { class: "muted", style: "font-size:12px" }, user.email));
    } else {
      const signIn = () =>
        el("a", { class: "btn primary sm", href: `/auth/login?next=${encodeURIComponent(next)}` }, "Sign in");
      desktopActions.append(signIn());
      mobileActions.append(signIn());
    }

    if (!editing && mobileMenuItems.length > 0) {
      const mobileMore = el("button", {
        class: "btn ghost icon-only",
        title: "More actions",
        "aria-label": "More actions",
        "aria-haspopup": "menu",
        "aria-expanded": "false",
        html: ICON_MORE,
      });
      mobileMore.addEventListener("click", (e) => {
        e.preventDefault();
        e.stopPropagation();
        openActionMenu(mobileMore, mobileMenuItems);
      });
      mobileActions.append(mobileMore);
    }

    right.append(desktopActions, mobileActions);
    bar.append(left, right);
    const crumbsOverflow = crumbs.scrollWidth > crumbs.clientWidth;
    crumbs.classList.toggle("overflowing", crumbsOverflow);
    if (crumbsOverflow) crumbs.scrollLeft = crumbs.scrollWidth;
  }

  function renderAccessGate(): boolean {
    const parsed = parseViewerPathname(currentPathname);
    const bucket = parsed ? adminBucketFor(parsed.bucket) : null;
    if (accessInfo?.canRead || bucket) return false;
    const signedIn = Boolean(user);
    const pathLabel = parsed
      ? `/${parsed.bucket}${parsed.rel === "/" ? "" : parsed.rel}`
      : currentPathname;
    stage.replaceChildren(
      authCard({
        title: signedIn ? "You don't have access to this page" : "This page is private",
        message: signedIn
          ? "Your account is signed in, but it doesn't match this page's access rules. Ask a workspace admin for access, or switch accounts."
          : "Sign in with an account that has access to view this page. If someone shared a link with you, use the exact link they sent.",
        next: currentPathname + currentSearch,
        pathLabel,
        user,
      }),
    );
    return true;
  }

  function loadIframe(bust = false) {
    if (renderAccessGate()) return;
    let next = currentPathname + currentSearch;
    if (bust) {
      next += (next.includes("?") ? "&" : "?") + "_t=" + Date.now();
    }
    iframe.src = `/api/open?next=${encodeURIComponent(next)}${currentHash || ""}`;
    stage.replaceChildren(iframe);
  }

  async function goTo(pathname: string, search: string, push: boolean, hash = "") {
    ttsHandle?.close();
    ttsHandle = null;
    await stopEditing();
    currentPathname = pathname;
    currentSearch = preserveShareSearch(search || "");
    currentHash = hash && hash.startsWith("#") ? hash : "";
    const full = currentPathname + currentSearch + currentHash;
    if (push && location.pathname + location.search + location.hash !== full) {
      history.pushState(null, "", full);
    }
    await refreshAccess();
    renderBar();
    loadIframe(false);
  }

  window.addEventListener("message", (ev: MessageEvent) => {
    if (ev.source !== iframe.contentWindow) return;
    const payload = ev.data;
    if (!payload || typeof payload.path !== "string") return;
    if (!payload.path.startsWith("/s/") || payload.path.startsWith("//") || !parseViewerPathname(payload.path)) return;
    const nextHash = typeof payload.hash === "string" && payload.hash.startsWith("#") ? payload.hash : "";
    if (payload.type === "stache:navigate") {
      const search = typeof payload.search === "string" && payload.search.startsWith("?") ? payload.search : "";
      void goTo(payload.path, search, true, nextHash);
      return;
    }
    if (payload.type === "stache:location" && !editing) {
      const rawSearch = typeof payload.search === "string" && payload.search.startsWith("?") ? payload.search : "";
      const nextSearch = preserveShareSearch(rawSearch);
      const pathChanged = payload.path !== currentPathname || nextSearch !== currentSearch;
      if (pathChanged || nextHash !== currentHash) {
        currentPathname = payload.path;
        currentSearch = nextSearch;
        currentHash = nextHash;
        history.replaceState(null, "", currentPathname + currentSearch + currentHash);
        if (pathChanged) void refreshAccess().then(() => renderBar());
      }
    }
  });

  window.addEventListener("popstate", () => {
    void goTo(location.pathname, location.search, false, location.hash);
  });

  await refreshAccess();
  renderBar();
  loadIframe(false);
}

// ── Tokens & Activate Pages ──────────────────────────────────────────────

async function renderTokens(root: HTMLElement, user: User | null) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(simpleTopbar(user), wrap);
  if (!user) {
    wrap.append(el("div", { class: "card" }, el("div", { class: "empty" }, "Sign in to manage personal tokens.")));
    return;
  }
  const slot = el("div");
  wrap.append(el("h2", { style: "margin-top:0" }, "Personal tokens"), slot);

  const nameInput = el("input", { class: "input", placeholder: "Token name (e.g. laptop CLI)" }) as HTMLInputElement;
  const scopeSelect = el(
    "select",
    { class: "input" },
    el("option", { value: "full" }, "Full"),
    el("option", { value: "read" }, "Read-only"),
  ) as HTMLSelectElement;
  const bucketInput = el("input", { class: "input", placeholder: "Bucket (optional, e.g. team)" }) as HTMLInputElement;
  const prefixInput = el("input", { class: "input", placeholder: "Path prefix (optional, e.g. /crm)" }) as HTMLInputElement;
  const createBtn = el(
    "button",
    {
      class: "btn primary",
      onClick: async () => {
        try {
          const res = await api<{ token: string }>("/api/tokens", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({
              name: nameInput.value.trim() || "Personal token",
              scope: scopeSelect.value,
              bucket: bucketInput.value.trim(),
              path_prefix: prefixInput.value.trim(),
            }),
          });
          slot.replaceChildren(el("div", { class: "notice mono" }, `Copy now (shown once): ${res.token}`));
          nameInput.value = "";
          bucketInput.value = "";
          prefixInput.value = "";
          void loadList();
        } catch (err: any) {
          slot.replaceChildren(el("div", { class: "error" }, err.message));
        }
      },
    },
    "Create token",
  );
  wrap.append(
    el(
      "div",
      { class: "row", style: "margin-bottom:16px;flex-wrap:wrap" },
      nameInput,
      scopeSelect,
      bucketInput,
      prefixInput,
      createBtn,
    ),
    el("div", { class: "muted", style: "font-size:12px;margin:-8px 0 16px" }, "Optional bucket and path prefix restrict a token to one bucket/folder (path prefixes require a bucket)."),
  );

  const listCard = el("div", { class: "card" });
  wrap.append(listCard);

  async function loadList() {
    const res = await api<{ tokens: { id: string; name: string; prefix: string; scope?: string; bucket?: string; pathPrefix?: string; revokedAt?: number }[] }>("/api/tokens");
    const tbody = el("tbody");
    for (const t of res.tokens) {
      const scopeLabel = [t.scope || "full", t.bucket ? `bucket:${t.bucket}` : "", t.pathPrefix || ""].filter(Boolean).join(" · ");
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, t.name),
          el("td", { class: "mono muted" }, t.prefix + "..."),
          el("td", {}, scopeLabel),
          el("td", {}, t.revokedAt ? el("span", { class: "badge" }, "revoked") : el("span", { class: "badge pub" }, "active")),
          el(
            "td",
            { style: "text-align:right" },
            t.revokedAt
              ? null
              : el(
                  "button",
                  {
                    class: "btn danger sm",
                    onClick: async () => {
                      await api(`/api/tokens/${encodeURIComponent(t.id)}`, { method: "DELETE" });
                      void loadList();
                    },
                  },
                  "Revoke",
                ),
          ),
        ),
      );
    }
    if (res.tokens.length === 0) {
      tbody.append(el("tr", {}, el("td", { colspan: 5, class: "empty" }, "No tokens yet.")));
    }
    listCard.replaceChildren(el("table", {}, tbody));
  }
  void loadList();
}

async function renderActivate(root: HTMLElement, user: User | null) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(simpleTopbar(user), wrap);
  if (!user) {
    wrap.append(
      authCard({
        title: "Sign in to activate CLI device",
        message: "Approving a device code requires a signed-in Stache account. You will return to this page with the code prefilled.",
        next: location.pathname + location.search,
        iconHtml: ICON_LOCK,
      }),
    );
    return;
  }
  const codeParam = new URLSearchParams(location.search).get("code") || "";
  const input = el("input", { class: "input mono", value: codeParam, placeholder: "XXXX-XXXX" }) as HTMLInputElement;
  const slot = el("div");
  wrap.append(
    el("h2", { style: "margin-top:0" }, "Activate CLI device"),
    slot,
    el(
      "div",
      { class: "row" },
      input,
      el(
        "button",
        {
          class: "btn primary",
          onClick: async () => {
            try {
              await api("/api/device/approve", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ user_code: input.value.trim() }),
              });
              slot.replaceChildren(el("div", { class: "notice" }, "Device approved! You can close this tab."));
            } catch (err: any) {
              slot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
            }
          },
        },
        "Approve",
      ),
    ),
  );
}

// ── Bucket Settings Page ─────────────────────────────────────────────────

async function renderBucketSettings(root: HTMLElement, user: User | null, slug: string) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(simpleTopbar(user), wrap);
  if (!user) {
    wrap.append(el("div", { class: "card" }, el("div", { class: "empty" }, "Sign in to manage bucket settings.")));
    return;
  }

  let bucket: Bucket;
  let canDelete = false;
  try {
    const res = await api<{ bucket: Bucket; canDelete?: boolean }>(`/api/buckets/${encodeURIComponent(slug)}`);
    bucket = res.bucket;
    canDelete = !!res.canDelete;
  } catch (err: any) {
    wrap.append(
      el("a", { class: "btn sm", href: "/", style: "margin-bottom:14px" }, "← Back to workspace"),
      el("div", { class: "error" }, err.message || "Bucket not found."),
    );
    return;
  }

  const headerTitle = el("h2", { style: "margin:0" }, `${bucket.title || bucket.slug} settings`);
  wrap.append(
    el(
      "div",
      { class: "row", style: "justify-content:space-between;align-items:center;margin-bottom:18px;flex-wrap:wrap;gap:10px" },
      el("div", { class: "row", style: "align-items:center;gap:10px" }, headerTitle, el("span", { class: "badge mono" }, `/${bucket.slug}`)),
      el("a", { class: "btn sm", href: workspaceUrl(bucket.slug, "/") }, `← Back to ${bucket.title || bucket.slug}`),
    ),
  );

  // 1. General (Title & Description)
  const generalMsg = el("div");
  const titleInput = el("input", { class: "input", value: bucket.title || "", placeholder: bucket.slug }) as HTMLInputElement;
  const descInput = el("input", { class: "input", value: bucket.description || "", placeholder: "Short description for this bucket" }) as HTMLInputElement;
  const saveGeneralBtn = el(
    "button",
    {
      class: "btn primary sm",
      type: "submit",
    },
    "Save changes",
  );
  wrap.append(
    el(
      "form",
      {
        class: "card",
        style: "padding:18px;margin-bottom:16px",
        onSubmit: async (e: Event) => {
          e.preventDefault();
          generalMsg.replaceChildren();
          try {
            const updated = await api<{ bucket: Bucket }>(`/api/buckets/${encodeURIComponent(bucket.slug)}`, {
              method: "PATCH",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({
                title: titleInput.value.trim() || bucket.slug,
                description: descInput.value.trim(),
              }),
            });
            bucket = updated.bucket;
            headerTitle.textContent = `${bucket.title || bucket.slug} settings`;
            generalMsg.replaceChildren(el("div", { class: "notice", style: "margin:0 0 12px" }, "Saved."));
          } catch (err: any) {
            generalMsg.replaceChildren(el("div", { class: "error", style: "margin:0 0 12px" }, err.message));
          }
        },
      },
      el("h3", { style: "margin:0 0 12px;font-size:15px" }, "General"),
      generalMsg,
      el("label", { class: "field", style: "margin-bottom:10px" }, el("span", { class: "field-label" }, "Title"), titleInput),
      el("label", { class: "field", style: "margin-bottom:14px" }, el("span", { class: "field-label" }, "Description"), descInput),
      saveGeneralBtn,
    ),
  );

  // 2. Admins (Emails & Roles)
  const adminsMsg = el("div");
  const emailsInput = el("input", {
    class: "input",
    value: (bucket.admins?.emails || []).join(", "),
    placeholder: "you@example.com, *@1984.vc",
  }) as HTMLInputElement;
  const rolesInput = el("input", {
    class: "input",
    value: (bucket.admins?.roles || []).join(", "),
    placeholder: "Optional broker roles (comma-separated)",
  }) as HTMLInputElement;
  wrap.append(
    el(
      "form",
      {
        class: "card",
        style: "padding:18px;margin-bottom:16px",
        onSubmit: async (e: Event) => {
          e.preventDefault();
          adminsMsg.replaceChildren();
          const emails = emailsInput.value.split(",").map((x) => x.trim()).filter(Boolean);
          const roles = rolesInput.value.split(",").map((x) => x.trim()).filter(Boolean);
          try {
            const updated = await api<{ bucket: Bucket }>(`/api/buckets/${encodeURIComponent(bucket.slug)}`, {
              method: "PATCH",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ admins: { emails, roles } }),
            });
            bucket = updated.bucket;
            emailsInput.value = (bucket.admins?.emails || []).join(", ");
            rolesInput.value = (bucket.admins?.roles || []).join(", ");
            adminsMsg.replaceChildren(el("div", { class: "notice", style: "margin:0 0 12px" }, "Admins updated."));
          } catch (err: any) {
            adminsMsg.replaceChildren(el("div", { class: "error", style: "margin:0 0 12px" }, err.message));
          }
        },
      },
      el("h3", { style: "margin:0 0 6px;font-size:15px" }, "Admins"),
      el("p", { class: "muted", style: "margin:0 0 12px;font-size:12.5px" }, "Bucket admins have full read/write/share access inside this bucket. At least one email glob or role is required."),
      adminsMsg,
      el("label", { class: "field", style: "margin-bottom:10px" }, el("span", { class: "field-label" }, "Admin emails or globs"), emailsInput),
      el("label", { class: "field", style: "margin-bottom:14px" }, el("span", { class: "field-label" }, "Admin roles"), rolesInput),
      el("button", { class: "btn primary sm", type: "submit" }, "Save admins"),
    ),
  );

  // 3. Shares in this bucket
  const sharesBody = el("div", { class: "muted", style: "font-size:13px" }, "Loading shares...");
  wrap.append(
    el(
      "div",
      { class: "card", style: "padding:18px;margin-bottom:16px" },
      el("h3", { style: "margin:0 0 12px;font-size:15px" }, "Shares"),
      sharesBody,
    ),
  );
  async function loadShares() {
    try {
      const res = await api<{ shares: (Share & { url?: string })[] }>(`/api/shares?bucket=${encodeURIComponent(bucket.slug)}`);
      const list = res.shares || [];
      if (list.length === 0) {
        sharesBody.replaceChildren(el("div", { class: "muted" }, "No active shares in this bucket."));
        return;
      }
      const tbody = el("tbody");
      for (const sh of list) {
        const shareUrl = absoluteShareUrl(sh.url || `/s/${encodeURIComponent(bucket.slug)}${sh.path}`);
        tbody.append(
          el(
            "tr",
            {},
            el(
              "td",
              {},
              el("a", { class: "mono", href: workspaceUrl(bucket.slug, sh.path) }, sh.path),
              el("div", { class: "row", style: "gap:4px;flex-wrap:wrap;margin-top:5px" }, ...shareBadges(sh)),
            ),
            el("td", {}, el("div", {}, sh.accessSummary || ""), el("div", { class: "muted mono", style: "font-size:11.5px" }, sh.slug)),
            el(
              "td",
              { style: "text-align:right" },
              el(
                "div",
                { class: "row", style: "gap:4px;justify-content:flex-end;flex-wrap:wrap" },
                el("button", { class: "btn ghost sm", type: "button", onClick: () => copyText(shareUrl, "Share link copied") }, "Copy link"),
                el(
                  "button",
                  {
                    class: "btn ghost sm danger",
                    type: "button",
                    onClick: async () => {
                      const ok = await confirmModal(
                        "Remove share?",
                        `Remove this share for ${sh.path}? Existing links to this share will stop working. Files and other shares stay intact.`,
                        "Remove share",
                        true,
                      );
                      if (!ok) return;
                      try {
                        await api(`/api/shares/${encodeURIComponent(sh.slug)}`, { method: "DELETE" });
                        toast("Share removed");
                        void loadShares();
                      } catch (err: any) {
                        toast(err.message);
                      }
                    },
                  },
                  "Remove",
                ),
              ),
            ),
          ),
        );
      }
      sharesBody.replaceChildren(
        el(
          "table",
          { class: "tbl" },
          el("thead", {}, el("tr", {}, el("th", {}, "Path"), el("th", {}, "Access"), el("th", {}))),
          tbody,
        ),
      );
    } catch (err: any) {
      sharesBody.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
    }
  }
  void loadShares();

  // 4. Agent & CLI quick setup
  const tokSlot = el("div");
  const tokName = el("input", { class: "input", placeholder: `e.g. ${bucket.slug} agent` }) as HTMLInputElement;
  const tokScope = el(
    "select",
    { class: "input" },
    el("option", { value: "full" }, "Full (read & write)"),
    el("option", { value: "read" }, "Read-only"),
  ) as HTMLSelectElement;
  const cloneCmd = `node stache.mjs clone ${bucket.slug}:/ ./${bucket.slug}`;
  const copyBtn = el(
    "button",
    {
      class: "btn sm",
      type: "button",
      onClick: async () => {
        try {
          await navigator.clipboard.writeText(cloneCmd);
          copyBtn.textContent = "Copied";
          setTimeout(() => {
            copyBtn.textContent = "Copy";
          }, 1500);
        } catch {}
      },
    },
    "Copy",
  );
  wrap.append(
    el(
      "div",
      { class: "card", style: "padding:18px;margin-bottom:16px" },
      el("h3", { style: "margin:0 0 10px;font-size:15px" }, "Agent & CLI"),
      el(
        "div",
        { class: "row", style: "align-items:center;gap:8px;margin-bottom:14px;flex-wrap:wrap" },
        el("code", { class: "mono", style: "flex:1;padding:7px 10px;background:var(--panel2);border:1px solid var(--line);border-radius:6px;font-size:12.5px;overflow-x:auto" }, cloneCmd),
        copyBtn,
      ),
      tokSlot,
      el(
        "div",
        { class: "row", style: "flex-wrap:wrap;gap:8px" },
        tokName,
        tokScope,
        el(
          "button",
          {
            class: "btn primary sm",
            type: "button",
            onClick: async () => {
              tokSlot.replaceChildren();
              try {
                const res = await api<{ token: string }>("/api/tokens", {
                  method: "POST",
                  headers: { "Content-Type": "application/json" },
                  body: JSON.stringify({
                    name: tokName.value.trim() || `${bucket.slug} token`,
                    scope: tokScope.value,
                    bucket: bucket.slug,
                  }),
                });
                tokSlot.replaceChildren(el("div", { class: "notice mono", style: "margin:0 0 10px" }, `Copy now (shown once): ${res.token}`));
                tokName.value = "";
              } catch (err: any) {
                tokSlot.replaceChildren(el("div", { class: "error", style: "margin:0 0 10px" }, err.message));
              }
            },
          },
          `Create token for ${bucket.slug}`,
        ),
      ),
    ),
  );

  // 5. Danger Zone (instance admins only)
  if (canDelete) {
    const delMsg = el("div");
    const confirmInput = el("input", {
      class: "input",
      placeholder: `Type ${bucket.slug} to confirm`,
    }) as HTMLInputElement;
    const delBtn = el(
      "button",
      {
        class: "btn danger",
        type: "button",
        disabled: true,
        onClick: async () => {
          if (confirmInput.value.trim() !== bucket.slug) return;
          delBtn.setAttribute("disabled", "true");
          delMsg.replaceChildren();
          try {
            await api(`/api/buckets/${encodeURIComponent(bucket.slug)}`, { method: "DELETE" });
            location.href = "/";
          } catch (err: any) {
            delBtn.removeAttribute("disabled");
            delMsg.replaceChildren(el("div", { class: "error", style: "margin:0 0 10px" }, err.message));
          }
        },
      },
      "Delete bucket",
    ) as HTMLButtonElement;
    confirmInput.addEventListener("input", () => {
      delBtn.disabled = confirmInput.value.trim() !== bucket.slug;
    });
    wrap.append(
      el(
        "div",
        { class: "card danger-card", style: "padding:18px" },
        el("h3", { style: "margin:0 0 6px;font-size:15px" }, "Danger zone"),
        el(
          "p",
          { class: "muted", style: "margin:0 0 12px;font-size:13px" },
          `Permanently delete the `,
          el("strong", { class: "mono" }, bucket.slug),
          ` bucket and all of its files, shares, state, and git history. This cannot be undone.`,
        ),
        delMsg,
        el("div", { class: "row", style: "flex-wrap:wrap;gap:8px" }, confirmInput, delBtn),
      ),
    );
  }
}

// ── All Shares Page (/shares) ────────────────────────────────────────────

async function renderSharesPage(root: HTMLElement, user: User | null) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(simpleTopbar(user), wrap);
  if (!user) {
    wrap.append(el("div", { class: "card" }, el("div", { class: "empty" }, "Sign in to view shares.")));
    return;
  }
  wrap.append(
    el(
      "div",
      { class: "row", style: "justify-content:space-between;align-items:center;margin-bottom:16px;flex-wrap:wrap;gap:10px" },
      el("div", {}, el("h2", { style: "margin:0" }, "Shares"), el("div", { class: "muted", style: "font-size:12.5px;margin-top:4px" }, "Every share across the spaces you administer.")),
      el("a", { class: "btn sm", href: "/" }, "← Back to workspace"),
    ),
  );

  let allShares: Share[] = [];
  let buckets: Bucket[] = [];
  let query = "";
  let bucketFilter = "";
  let scopeFilter = "all";
  const listCard = el("div", { class: "card", style: "padding:16px" });
  const summaryLine = el("div", { class: "muted", style: "font-size:12.5px;margin-bottom:10px" });

  const search = el("input", { class: "input", placeholder: "Filter by path, slug, or access…", style: "flex:1;min-width:200px" }) as HTMLInputElement;
  const bucketSelect = el("select", { class: "input", style: "width:auto;min-width:140px" }) as HTMLSelectElement;
  const scopeSelect = el(
    "select",
    { class: "input", style: "width:auto;min-width:120px" },
    el("option", { value: "all" }, "All scopes"),
    el("option", { value: "folder" }, "Folders"),
    el("option", { value: "file" }, "Single files"),
    el("option", { value: "public" }, "Public"),
    el("option", { value: "restricted" }, "Restricted"),
  ) as HTMLSelectElement;
  const controls = el("div", { class: "row", style: "gap:8px;flex-wrap:wrap;margin-bottom:12px" }, search, bucketSelect, scopeSelect);
  listCard.append(controls, summaryLine, el("div"));
  const tableSlot = listCard.lastChild as HTMLElement;
  wrap.append(listCard);

  const renderList = () => {
    const q = query.trim().toLowerCase();
    const filtered = allShares.filter((sh) => {
      if (bucketFilter && sh.bucket !== bucketFilter) return false;
      if (scopeFilter === "file" && !sh.file) return false;
      if (scopeFilter === "folder" && sh.file) return false;
      if (scopeFilter === "public" && !sh.access?.public) return false;
      if (scopeFilter === "restricted" && sh.access?.public) return false;
      if (!q) return true;
      return `${sh.bucketTitle || ""} ${sh.bucket || ""} ${sh.path} ${sh.slug} ${sh.accessSummary || ""}`.toLowerCase().includes(q);
    });
    summaryLine.textContent = `${filtered.length} of ${allShares.length} share${allShares.length === 1 ? "" : "s"} shown`;
    if (filtered.length === 0) {
      tableSlot.replaceChildren(el("div", { class: "empty" }, allShares.length === 0 ? "No active shares in your spaces." : "No shares match this filter."));
      return;
    }
    const tbody = el("tbody");
    for (const sh of filtered) {
      const b = buckets.find((x) => x.slug === sh.bucket);
      const bucketStub: Bucket = b || {
        slug: sh.bucket || "",
        title: sh.bucketTitle || sh.bucket || "",
        description: "",
        admins: { emails: [], roles: [] },
        isAdmin: true,
      };
      const rawLink = sh.url || shareUrlWithToken(sh.bucket || "", sh.path, !sh.file, sh);
      const link = absoluteShareUrl(rawLink);
      const rowActions = el(
        "div",
        { class: "row shares-row-actions", style: "gap:4px;flex-wrap:wrap;justify-content:flex-end" },
        el("button", { class: "btn ghost sm", type: "button", onClick: () => copyText(link, "Share link copied") }, "Copy link"),
        sh.file
          ? el(
              "button",
              {
                class: "btn ghost sm",
                type: "button",
                onClick: async () => {
                  const folder = shareFolderFor(sh) || "/";
                  const ok = await confirmModal(
                    "Expand to folder?",
                    `Old links for ${sh.path} will keep working, but will now grant access to the entire folder ${folder}.`,
                    "Expand to folder",
                  );
                  if (!ok) return;
                  try {
                    await api(`/api/shares/${encodeURIComponent(sh.slug)}/expand`, { method: "POST" });
                    toast("Share expanded to folder");
                    void load();
                  } catch (err: any) {
                    toast(err.message);
                  }
                },
              },
              "Expand",
            )
          : null,
        el(
          "button",
          {
            class: "btn ghost sm",
            type: "button",
            onClick: () =>
              shareModal(bucketStub, shareFolderFor(sh), sh, user, () => {
                void load();
              }),
          },
          "Edit",
        ),
        el(
          "button",
          {
            class: "btn ghost sm danger",
            type: "button",
            onClick: async () => {
              const ok = await confirmModal(
                "Remove share?",
                `Remove this share for ${sh.path}? Existing links to this share will stop working. Files and other shares stay intact.`,
                "Remove share",
                true,
              );
              if (!ok) return;
              try {
                await api(`/api/shares/${encodeURIComponent(sh.slug)}`, { method: "DELETE" });
                toast("Share removed");
                void load();
              } catch (err: any) {
                toast(err.message);
              }
            },
          },
          "Remove",
        ),
      );
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, el("div", {}, sh.bucketTitle || sh.bucket || ""), el("div", { class: "muted mono", style: "font-size:11.5px" }, sh.bucket || "")),
          el(
            "td",
            {},
            el(
              "a",
              { class: "mono", href: workspaceUrl(sh.bucket || "", sh.path), style: "overflow-wrap:anywhere" },
              sh.path || "/",
            ),
            el(
              "div",
              { class: "row", style: "gap:4px;flex-wrap:wrap;margin-top:5px" },
              ...shareBadges(sh),
              sh.title ? el("span", { class: "muted", style: "font-size:12px" }, sh.title) : null,
            ),
          ),
          el("td", {}, el("div", {}, sh.accessSummary || ""), el("div", { class: "muted", style: "font-size:11.5px" }, sh.slug)),
          el("td", { style: "text-align:right;vertical-align:top" }, rowActions),
        ),
      );
    }
    tableSlot.replaceChildren(
      el(
        "div",
        { class: "shares-table-wrap" },
        el(
          "table",
          { class: "tbl shares-table" },
          el("thead", {}, el("tr", {}, el("th", {}, "Space"), el("th", {}, "Share"), el("th", {}, "Access"), el("th", {}))),
          tbody,
        ),
      ),
    );
  };

  const load = async () => {
    try {
      const [sharesRes, bucketsRes] = await Promise.all([
        api<{ shares: Share[] }>("/api/shares"),
        api<{ buckets: Bucket[] }>("/api/buckets"),
      ]);
      allShares = (sharesRes.shares || []).sort((a, b) => (a.bucket || "").localeCompare(b.bucket || "") || a.path.localeCompare(b.path));
      buckets = bucketsRes.buckets || [];
      const current = bucketFilter;
      bucketSelect.replaceChildren(el("option", { value: "" }, "All spaces"), ...buckets.map((b) => el("option", { value: b.slug }, b.title || b.slug)));
      bucketFilter = buckets.some((b) => b.slug === current) ? current : "";
      bucketSelect.value = bucketFilter;
      renderList();
    } catch (err: any) {
      tableSlot.replaceChildren(el("div", { class: "error", style: "margin:0" }, err.message));
    }
  };
  search.addEventListener("input", () => {
    query = search.value;
    renderList();
  });
  bucketSelect.addEventListener("change", () => {
    bucketFilter = bucketSelect.value;
    renderList();
  });
  scopeSelect.addEventListener("change", () => {
    scopeFilter = scopeSelect.value;
    renderList();
  });
  await load();
}

// ── Boot ─────────────────────────────────────────────────────────────────

function renderPublicShareFrame(root: HTMLElement) {
  let currentPathname = location.pathname;
  let currentSearch = location.search;
  let currentHash = location.hash;

  const shell = el("div", { class: "frame-shell" });
  const stage = el("div", { class: "canvas-body" });
  const iframe = el("iframe", { class: "canvas-iframe", title: "Shared content" }) as HTMLIFrameElement;
  stage.append(iframe);
  shell.append(stage);
  root.replaceChildren(shell);

  const load = () => {
    const next = currentPathname + currentSearch;
    iframe.src = `/api/open?next=${encodeURIComponent(next)}${currentHash || ""}`;
  };

  window.addEventListener("message", (ev: MessageEvent) => {
    if (ev.source !== iframe.contentWindow) return;
    const payload = ev.data;
    if (!payload || typeof payload.path !== "string") return;
    if (!payload.path.startsWith("/share/") || payload.path.startsWith("//")) return;
    const search = typeof payload.search === "string" && payload.search.startsWith("?") ? payload.search : "";
    const hash = typeof payload.hash === "string" && payload.hash.startsWith("#") ? payload.hash : "";
    if (payload.type === "stache:navigate") {
      currentPathname = payload.path;
      currentSearch = search;
      currentHash = hash;
      const full = currentPathname + currentSearch + currentHash;
      if (location.pathname + location.search + location.hash !== full) {
        history.pushState(null, "", full);
      }
      load();
    } else if (payload.type === "stache:location") {
      currentPathname = payload.path;
      currentSearch = search;
      currentHash = hash;
      const full = currentPathname + currentSearch + currentHash;
      if (location.pathname + location.search + location.hash !== full) {
        history.replaceState(null, "", full);
      }
    }
  });

  window.addEventListener("popstate", () => {
    currentPathname = location.pathname;
    currentSearch = location.search;
    currentHash = location.hash;
    load();
  });

  load();
}

async function boot() {
  const root = document.getElementById("app")!;
  let user: User | null = null;
  try {
    const me = await api<{ authenticated: boolean; user: User | null }>("/api/auth/me");
    user = me.authenticated ? me.user : null;
  } catch {
    user = null;
  }

  const p = location.pathname;
  if (p.startsWith("/settings/tokens")) {
    await renderTokens(root, user);
  } else if (p.startsWith("/settings/buckets/")) {
    const slug = decodeURIComponent(p.slice("/settings/buckets/".length).split("/")[0] || "");
    await renderBucketSettings(root, user, slug);
  } else if (p.startsWith("/shares")) {
    await renderSharesPage(root, user);
  } else if (p.startsWith("/activate")) {
    await renderActivate(root, user);
  } else if (p.startsWith("/share/")) {
    renderPublicShareFrame(root);
  } else if (p.startsWith("/s/")) {
    await renderShareFrame(root, user);
  } else {
    await renderWorkspace(root, user);
  }
}

void boot();
