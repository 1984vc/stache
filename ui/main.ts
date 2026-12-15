import "./styles.css";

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
}

interface Share {
  slug: string;
  bucket?: string;
  path: string;
  title: string;
  url: string;
  accessSummary: string;
  access: { public: boolean; members?: boolean; emails?: string[]; roles?: string[] };
}

interface Bucket {
  slug: string;
  title: string;
  description: string;
  admins: { emails: string[]; roles: string[] };
  isAdmin: boolean;
}

const CSRF_HEADERS = { "X-Stache-CSRF": "1" };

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

function formatSize(bytes?: number): string {
  if (!bytes) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
}

function encodeFsPath(p: string): string {
  return p.split("/").filter(Boolean).map(encodeURIComponent).join("/");
}

function viewerUrl(bucket: string, rel: string, isDir = false): string {
  const enc = encodeFsPath(rel);
  return `/s/${encodeURIComponent(bucket)}${enc ? "/" + enc : ""}${isDir ? "/" : ""}`;
}

function mountModal(card: HTMLElement, onDismiss?: () => void): { close: () => void; card: HTMLElement } {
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
  return { close, card };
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
      el("div", { class: "modal-foot" }, cancel, el("button", { class: `btn ${danger ? "danger-fill" : "primary"}`, type: "button", onClick: yes }, confirmLabel)),
    );
    const m = mountModal(card, () => resolve(result));
    cancel.focus();
  });
}

function promptModal(title: string, placeholder: string, initial = "", submitLabel = "Save"): Promise<string | null> {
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

function shareModal(
  bucket: Bucket,
  relPath: string,
  existing: Share | null,
  user: User | null,
  onChanged: () => void,
) {
  const cleanPath = relPath === "/" ? "" : relPath;
  const url = `${location.origin}${viewerUrl(bucket.slug, cleanPath, true)}`;
  const existingAccess = existing?.access;
  const initialPublic = existingAccess?.public ?? false;
  const initialMembers = existingAccess?.members ?? false;
  const initialEmails = (existingAccess?.emails || []).join(", ");
  const defaultDomain = user?.email?.includes("@") ? user.email.split("@")[1] : "1984.vc";
  const emailValue = initialEmails || (existing ? "" : `*@${defaultDomain}`);
  const rolesValue = (existingAccess?.roles || []).join(", ");

  const modePublic = el("input", { type: "radio", name: "share-mode", value: "public" }) as HTMLInputElement;
  const modeRestricted = el("input", { type: "radio", name: "share-mode", value: "restricted" }) as HTMLInputElement;
  modePublic.checked = initialPublic;
  modeRestricted.checked = !initialPublic;

  const membersBox = el("input", { type: "checkbox" }) as HTMLInputElement;
  membersBox.checked = initialMembers;
  const emailsInput = el("input", { class: "input modal-input", placeholder: "*@1984.vc, alice@1984.vc" }) as HTMLInputElement;
  emailsInput.value = emailValue;
  const rolesInput = el("input", { class: "input modal-input", placeholder: "Optional broker roles (comma separated)" }) as HTMLInputElement;
  rolesInput.value = rolesValue;
  const restrictedPanel = el(
    "div",
    { class: "share-restricted" },
    el("label", { class: "check-row" }, membersBox, el("span", {}, "Allow any signed-in user")),
    el("label", { class: "field-label" }, "Allowed emails or globs"),
    emailsInput,
    el("div", { class: "field-hint" }, "Comma or newline separated, e.g. *@1984.vc, person@example.org"),
    el("label", { class: "field-label" }, "Allowed roles (optional)"),
    rolesInput,
  );
  const syncMode = () => {
    restrictedPanel.classList.toggle("hidden", !modeRestricted.checked);
  };
  modePublic.addEventListener("change", syncMode);
  modeRestricted.addEventListener("change", syncMode);
  syncMode();

  const copyBtn = el(
    "button",
    {
      class: "btn",
      type: "button",
      onClick: async () => {
        try {
          await navigator.clipboard.writeText(url);
        } catch {
          const tmp = document.createElement("input");
          tmp.value = url;
          document.body.append(tmp);
          tmp.select();
          document.execCommand("copy");
          tmp.remove();
        }
        copyBtn.textContent = "Copied";
        setTimeout(() => (copyBtn.textContent = "Copy link"), 1500);
      },
    },
    "Copy link",
  );

  const errorBox = el("div", { class: "form-error hidden" });
  const showErr = (msg: string) => {
    errorBox.textContent = msg;
    errorBox.classList.remove("hidden");
  };

  const saveBtn = el("button", { class: "btn primary", type: "button" }, "Save share");
  saveBtn.addEventListener("click", async () => {
    errorBox.classList.add("hidden");
    const isPublic = modePublic.checked;
    const parseList = (raw: string) => raw.split(/[,\n\s]+/).map((x) => x.trim()).filter(Boolean);
    const access = isPublic
      ? { public: true, members: false, emails: [] as string[], roles: [] as string[] }
      : {
          public: false,
          members: membersBox.checked,
          emails: parseList(emailsInput.value),
          roles: parseList(rolesInput.value),
        };
    if (!isPublic && !access.members && access.emails.length === 0 && access.roles.length === 0) {
      showErr("Add an email pattern, a role, or allow any signed-in user.");
      return;
    }
    saveBtn.disabled = true;
    try {
      await api("/api/shares", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ bucket: bucket.slug, path: cleanPath ? "/" + cleanPath : "/", access }),
      });
      modal.close();
      onChanged();
    } catch (err: any) {
      showErr(err.message);
      saveBtn.disabled = false;
    }
  });

  const removeBtn = el(
    "button",
    {
      class: "btn danger",
      type: "button",
      onClick: async () => {
        if (!existing) return;
        const ok = await confirmModal("Remove share?", "The link will stop working. Files stay in the bucket.", "Remove share", true);
        if (!ok) return;
        try {
          await api(`/api/shares/${encodeURIComponent(existing.slug)}`, { method: "DELETE" });
          modal.close();
          onChanged();
        } catch (err: any) {
          showErr(err.message);
        }
      },
    },
    "Remove share",
  );

  const card = el(
    "div",
    { class: "modal-card" },
    el(
      "div",
      { class: "modal-head" },
      el("div", {}, el("h3", {}, existing ? "Share settings" : "Share this folder"), el("div", { class: "modal-sub mono" }, `/${bucket.slug}/${cleanPath}`)),
      el("button", { class: "modal-x", type: "button", "aria-label": "Close", onClick: () => modal.close() }, "×"),
    ),
    el(
      "div",
      { class: "modal-body" },
      el("label", { class: "field-label" }, "Web link"),
      el("div", { class: "share-url-row" }, el("input", { class: "input modal-input mono", readOnly: true, value: url }), copyBtn),
      el("div", { class: "share-options" },
        el(
          "label",
          { class: "share-option" },
          modePublic,
          el("span", {}, el("strong", {}, "Public"), el("small", {}, "Anyone with the link can view this folder and its files.")),
        ),
        el(
          "label",
          { class: "share-option" },
          modeRestricted,
          el("span", {}, el("strong", {}, "Restricted"), el("small", {}, "Only matching signed-in users can view.")),
        ),
      ),
      restrictedPanel,
      errorBox,
    ),
    el(
      "div",
      { class: "modal-foot" },
      existing ? removeBtn : el("span"),
      el("div", { class: "row" },
        el("button", { class: "btn", type: "button", onClick: () => modal.close() }, "Cancel"),
        saveBtn,
      ),
    ),
  );
  const modal = mountModal(card);
  return modal;
}

function topbar(user: User | null): HTMLElement {
  const right = el("div", { class: "row" });
  if (user) {
    right.append(
      el("a", { class: "btn", href: "/settings/tokens" }, "Tokens"),
      el("span", { class: "muted", style: "font-size:12.5px" }, user.email),
      el(
        "button",
        {
          class: "btn",
          onClick: async () => {
            await api("/auth/logout", { method: "POST" });
            location.reload();
          },
        },
        "Sign out",
      ),
    );
  } else {
    right.append(el("a", { class: "btn primary", href: "/auth/login" }, "Sign in"));
  }
  return el(
    "header",
    { class: "topbar" },
    el("a", { class: "brand", href: "/" }, el("span", { class: "dot" }), "stache"),
    right,
  );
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

async function fetchShareForPath(bucketSlug: string, rel: string): Promise<Share | null> {
  try {
    const res = await api<{ shares: Share[] }>(`/api/shares?bucket=${encodeURIComponent(bucketSlug)}`);
    const want = normalizeFsPath(rel);
    return (res.shares || []).find((s) => normalizeFsPath(s.path) === want) || null;
  } catch {
    return null;
  }
}

async function renderFilesystem(root: HTMLElement, user: User | null) {
  const params = new URLSearchParams(location.search);
  const bucketSlug = params.get("bucket") || "";
  const currentPath = params.get("path") || "/";
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(topbar(user), wrap);

  if (!user) {
    wrap.append(
      el("div", { class: "card" }, el("div", { class: "empty" }, "Sign in as a bucket admin to browse and share files.")),
    );
    return;
  }

  const bannerSlot = el("div");
  wrap.append(bannerSlot);
  const showError = (msg: string) => bannerSlot.replaceChildren(el("div", { class: "error" }, msg));

  let bucketRes: { buckets: Bucket[]; canCreate: boolean };
  try {
    bucketRes = await api("/api/buckets");
  } catch (err: any) {
    showError(err.message);
    return;
  }
  const buckets = bucketRes.buckets || [];

  if (!bucketSlug || !buckets.some((b) => b.slug === bucketSlug)) {
    wrap.append(el("h2", { style: "margin-top:0" }, "Buckets"));
    const grid = el("div", { class: "card" });
    const tbody = el("tbody");
    for (const b of buckets) {
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, el("a", { class: "mono", href: `/?bucket=${encodeURIComponent(b.slug)}` }, b.title || b.slug)),
          el("td", { class: "muted" }, b.description || ""),
          el("td", { class: "mono muted" }, [...(b.admins.emails || []), ...(b.admins.roles || []).map((r) => "role:" + r)].join(", ")),
        ),
      );
    }
    if (buckets.length === 0) {
      tbody.append(el("tr", {}, el("td", { colspan: 3, class: "empty" }, "No buckets you administer yet.")));
    }
    grid.append(
      el("table", {}, el("thead", {}, el("tr", {}, el("th", {}, "Bucket"), el("th", {}, "Description"), el("th", {}, "Admins"))), tbody),
    );
    wrap.append(grid);

    if (bucketRes.canCreate) {
      const slugInput = el("input", { class: "input", placeholder: "slug (e.g. team)" });
      const titleInput = el("input", { class: "input", placeholder: "Title (e.g. Team)" });
      const adminsInput = el("input", { class: "input", placeholder: "Admin emails/globs, comma separated (defaults to you)", style: "min-width:280px" });
      const create = async () => {
        const slug = slugInput.value.trim();
        if (!slug) return;
        const emails = adminsInput.value.split(",").map((x) => x.trim()).filter(Boolean);
        try {
          await api("/api/buckets", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ slug, title: titleInput.value.trim() || slug, admins: emails.length ? { emails } : undefined }),
          });
          location.href = `/?bucket=${encodeURIComponent(slug)}`;
        } catch (err: any) {
          showError(err.message);
        }
      };
      wrap.append(
        el("h2", {}, "New bucket"),
        el(
          "div",
          { class: "row", style: "margin-bottom:24px" },
          slugInput,
          titleInput,
          adminsInput,
          el("button", { class: "btn primary", onClick: create }, "Create bucket"),
        ),
      );
    }
    return;
  }

  const bucket = buckets.find((b) => b.slug === bucketSlug)!;

  const manage = params.get("manage") === "1";
  let currentViewPath = normalizeFsPath(currentPath);
  let currentIsDir = true;
  let browseDir = currentViewPath;
  let data: { bucket: string; path: string; parent: string | null; share: Share | null; entries: Entry[] } | null = null;
  let listError: any = null;
  try {
    data = await api(`/api/fs/list?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(currentViewPath)}`);
  } catch (err) {
    listError = err;
  }
  if (!data) {
    try {
      const st = await api<{ type: string }>(`/api/fs/stat?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(currentViewPath)}`);
      if (st.type === "file") {
        currentIsDir = false;
        browseDir = parentFsPath(currentViewPath);
        let parentData: any = null;
        try {
          parentData = await api(`/api/fs/list?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(browseDir)}`);
        } catch {}
        data = { bucket: bucket.slug, path: currentViewPath, parent: browseDir, share: parentData?.share ?? null, entries: [] };
      } else {
        throw listError || new Error("Path not found");
      }
    } catch (err: any) {
      showError(err?.message || listError?.message || "Path not found");
      return;
    }
  }

  if (!manage) {
    const crumbs = el("div", { class: "crumbs" });
    let webLink: HTMLAnchorElement;
    let manageLink: HTMLAnchorElement;
    const refreshCrumbs = () => {
      crumbs.replaceChildren(el("a", { href: `/?bucket=${encodeURIComponent(bucket.slug)}` }, bucket.title || bucket.slug));
      const parts = currentViewPath === "/" ? [] : currentViewPath.replace(/^\/+|\/+$/g, "").split("/");
      let acc = "";
      for (const part of parts) {
        acc += "/" + part;
        const href = `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(acc)}`;
        crumbs.append(el("span", { class: "muted" }, "/"), el("a", { href }, part));
      }
    };
    refreshCrumbs();
    if (data && data.share && currentIsDir) {
      crumbs.append(
        el(
          "a",
          { class: `badge ${data.share.access.public ? "pub" : "priv"}`, href: data.share.url, style: "margin-left:8px" },
          `shared: ${data.share.url}`,
        ),
      );
    }
    wrap.append(
      el("div", { class: "row", style: "margin-bottom:12px" }, crumbs, el("a", { class: "btn", href: "/" }, "All buckets")),
    );

    const searchInput = el("input", { class: "input", placeholder: "Search in this folder...", style: "min-width:220px" });
    const searchResults = el("div", { style: "margin-bottom:16px" });
    searchInput.addEventListener("keydown", async (e) => {
      if (e.key !== "Enter") return;
      const q = searchInput.value.trim();
      if (!q) {
        searchResults.replaceChildren();
        return;
      }
      try {
        const res = await api<{ matches: { path: string; line: number; text: string }[] }>(
          `/api/search?bucket=${encodeURIComponent(bucket.slug)}&q=${encodeURIComponent(q)}&path=${encodeURIComponent(browseDir)}`,
        );
        if (res.matches.length === 0) {
          searchResults.replaceChildren(el("div", { class: "card" }, el("div", { class: "empty" }, `No matches for "${q}"`)));
          return;
        }
        const tbody = el("tbody");
        for (const m of res.matches) {
          tbody.append(
            el("tr", {}, el("td", { class: "mono" }, `${m.path}:${m.line}`), el("td", { class: "mono muted" }, m.text)),
          );
        }
        searchResults.replaceChildren(el("div", { class: "card" }, el("table", {}, tbody)));
      } catch (err: any) {
        showError(err.message);
      }
    });

    const fileInput = el("input", { type: "file", multiple: true, style: "display:none" });
    fileInput.addEventListener("change", async () => {
      const files = Array.from(fileInput.files || []);
      for (const f of files) {
        const dest = joinFsPath(browseDir, f.name);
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
      location.reload();
    });

    const actions = el(
      "div",
      { class: "row" },
      el(
        "button",
        {
          class: "btn",
          onClick: async () => {
            const name = await promptModal("New folder", "Folder name", "", "Create folder");
            if (!name) return;
            try {
              await api("/api/fs/dir", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ bucket: bucket.slug, path: joinFsPath(browseDir, name) }),
              });
              location.reload();
            } catch (err: any) {
              showError(err.message);
            }
          },
        },
        "+ Folder",
      ),
      el("button", { class: "btn primary", onClick: () => fileInput.click() }, "Upload"),
      fileInput,
      el(
        "button",
        {
          class: "btn",
          onClick: async () => {
            const existing = await fetchShareForPath(bucket.slug, browseDir);
            shareModal(bucket, browseDir, existing, user, () => location.reload());
          },
        },
        "Share",
      ),
    );
    const viewerHref = viewerUrl(bucket.slug, currentViewPath === "/" ? "" : currentViewPath, currentIsDir);
    webLink = el("a", { class: "btn", href: viewerHref, target: "_blank", rel: "noopener" }, "Web view");
    manageLink = el("a", { class: "btn", href: `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(browseDir)}&manage=1` }, "Manage files");
    actions.append(webLink, manageLink);

    wrap.append(el("div", { class: "toolbar" }, searchInput, actions), searchResults);

    const iframeSrc = `/api/open?next=${encodeURIComponent(viewerHref)}`;
    const frame = el("iframe", { class: "admin-viewer-frame", src: iframeSrc, title: "Filesystem view" });
    wrap.append(el("div", { class: "admin-viewer" }, frame));

    window.addEventListener("message", (ev: MessageEvent) => {
      const payload = ev.data;
      if (!payload || payload.type !== "stache:location" || typeof payload.path !== "string") return;
      const parsed = parseViewerPathname(payload.path);
      if (!parsed || parsed.bucket.toLowerCase() !== bucket.slug.toLowerCase()) return;
      currentViewPath = parsed.rel;
      currentIsDir = parsed.isDir;
      browseDir = parsed.isDir ? parsed.rel : parentFsPath(parsed.rel);
      refreshCrumbs();
      const nextViewerHref = viewerUrl(bucket.slug, currentViewPath === "/" ? "" : currentViewPath, currentIsDir);
      webLink.setAttribute("href", nextViewerHref);
      manageLink.setAttribute("href", `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(browseDir)}&manage=1`);
      history.replaceState(null, "", `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(currentViewPath)}`);
    });
    return;
  }

  if (!currentIsDir) {
    location.replace(`/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(browseDir)}&manage=1`);
    return;
  }

  // Breadcrumbs scoped to this bucket (manage files view).
  const crumbs = el("div", { class: "crumbs" }, el("a", { href: `/?bucket=${encodeURIComponent(bucket.slug)}` }, bucket.title || bucket.slug));
  const parts = data.path === "/" ? [] : data.path.replace(/^\/+|\/+$/g, "").split("/");
  let acc = "";
  for (const part of parts) {
    acc += "/" + part;
    const href = `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(acc)}`;
    crumbs.append(el("span", { class: "muted" }, "/"), el("a", { href }, part));
  }
  if (data.share) {
    crumbs.append(
      el(
        "a",
        {
          class: `badge ${data.share.access.public ? "pub" : "priv"}`,
          href: data.share.url,
          style: "margin-left:8px",
        },
        `shared: ${data.share.url}`,
      ),
    );
  }
  wrap.append(
    el(
      "div",
      { class: "row", style: "margin-bottom:12px" },
      crumbs,
      el("a", { class: "btn", href: "/" }, "All buckets"),
    ),
  );

  // Toolbar: search, new folder, upload, share/unshare
  const searchInput = el("input", { class: "input", placeholder: "Search files in this bucket...", style: "min-width:220px" });
  const searchResults = el("div", { style: "margin-bottom:16px" });
  searchInput.addEventListener("keydown", async (e) => {
    if (e.key !== "Enter") return;
    const q = searchInput.value.trim();
    if (!q) {
      searchResults.replaceChildren();
      return;
    }
    try {
      const res = await api<{ matches: { path: string; line: number; text: string }[] }>(
        `/api/search?bucket=${encodeURIComponent(bucket.slug)}&q=${encodeURIComponent(q)}&path=${encodeURIComponent(data.path)}`,
      );
      if (res.matches.length === 0) {
        searchResults.replaceChildren(el("div", { class: "card" }, el("div", { class: "empty" }, `No matches for "${q}"`)));
        return;
      }
      const tbody = el("tbody");
      for (const m of res.matches) {
        tbody.append(
          el(
            "tr",
            {},
            el("td", { class: "mono" }, `${m.path}:${m.line}`),
            el("td", { class: "mono muted" }, m.text),
          ),
        );
      }
      searchResults.replaceChildren(el("div", { class: "card" }, el("table", {}, tbody)));
    } catch (err: any) {
      showError(err.message);
    }
  });

  const fileInput = el("input", { type: "file", multiple: true, style: "display:none" });
  fileInput.addEventListener("change", async () => {
    const files = Array.from(fileInput.files || []);
    for (const f of files) {
      const dest = data.path === "/" ? `/${f.name}` : `${data.path}/${f.name}`;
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
    location.reload();
  });

  const actions = el(
    "div",
    { class: "row" },
    el(
      "button",
      {
        class: "btn",
        onClick: async () => {
          const name = await promptModal("New folder", "Folder name", "", "Create folder");
          if (!name) return;
          const dest = data.path === "/" ? `/${name}` : `${data.path}/${name}`;
          try {
            await api("/api/fs/dir", {
              method: "POST",
              headers: { "Content-Type": "application/json" },
              body: JSON.stringify({ bucket: bucket.slug, path: dest }),
            });
            location.reload();
          } catch (err: any) {
            showError(err.message);
          }
        },
      },
      "+ Folder",
    ),
    el("button", { class: "btn primary", onClick: () => fileInput.click() }, "Upload"),
    fileInput,
  );
  actions.append(
    el("a", { class: "btn", href: `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(data.path)}` }, "Default view"),
  );
  if (data.path !== "/") {
    actions.append(
      el("a", { class: "btn", href: viewerUrl(bucket.slug, data.path, true), target: "_blank", rel: "noopener" }, "Web view"),
    );
  }
  actions.append(
    el(
      "button",
      {
        class: data.share ? "btn" : "btn",
        onClick: () => shareModal(bucket, data.path, data.share, user, () => location.reload()),
      },
      data.share ? "Share settings" : "Share",
    ),
  );

  wrap.append(el("div", { class: "toolbar" }, searchInput, actions), searchResults);

  // Table
  const tbody = el("tbody");
  if (data.parent) {
    tbody.append(
      el(
        "tr",
        {},
        el(
          "td",
          { colspan: 3 },
          el("a", { class: "mono", href: `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(data.parent)}` }, ".."),
        ),
      ),
    );
  }
  for (const entry of data.entries) {
    const isDir = entry.type === "dir";
    const href = isDir
      ? `/?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(entry.path)}`
      : viewerUrl(bucket.slug, entry.path, false);
    const badge = entry.share
      ? el("a", { class: "badge pub", href: viewerUrl(bucket.slug, entry.path, true), style: "margin-left:8px", target: "_blank", rel: "noopener" }, "shared")
      : null;
    tbody.append(
      el(
        "tr",
        {},
        el(
          "td",
          {},
          el("a", { class: "mono", href, target: isDir ? undefined : "_blank", rel: isDir ? undefined : "noopener" }, isDir ? `${entry.name}/` : entry.name),
          badge,
          isDir
            ? null
            : el("a", { class: "muted", href: `/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(entry.path)}`, style: "margin-left:10px;font-size:11.5px", target: "_blank", rel: "noopener" }, "raw"),
        ),
        el("td", { class: "mono muted" }, isDir ? "dir" : formatSize(entry.size)),
        el(
          "td",
          { style: "text-align:right" },
          el(
            "button",
            {
              class: "btn danger",
              onClick: async () => {
                const ok = await confirmModal("Delete item?", `Delete ${entry.path}? This cannot be undone.`, "Delete", true);
                if (!ok) return;
                try {
                  await api(`/api/fs?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(entry.path)}&recursive=1`, { method: "DELETE" });
                  location.reload();
                } catch (err: any) {
                  showError(err.message);
                }
              },
            },
            "Delete",
          ),
        ),
      ),
    );
  }
  if (data.entries.length === 0 && !data.parent) {
    tbody.append(el("tr", {}, el("td", { colspan: 3, class: "empty" }, "Empty directory")));
  }

  wrap.append(
    el(
      "div",
      { class: "card" },
      el(
        "table",
        {},
        el("thead", {}, el("tr", {}, el("th", {}, "Name"), el("th", {}, "Size"), el("th", {}))),
        tbody,
      ),
    ),
  );
}

async function renderTokens(root: HTMLElement, user: User | null) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(topbar(user), wrap);
  if (!user) {
    wrap.append(el("div", { class: "card" }, el("div", { class: "empty" }, "Sign in to manage personal tokens.")));
    return;
  }
  const slot = el("div");
  wrap.append(el("h2", { style: "margin-top:0" }, "Personal tokens"), slot);

  const nameInput = el("input", { class: "input", placeholder: "Token name (e.g. laptop CLI)" });
  const createBtn = el(
    "button",
    {
      class: "btn primary",
      onClick: async () => {
        const res = await api<{ token: string }>("/api/tokens", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ name: nameInput.value.trim() || "Personal token" }),
        });
        slot.replaceChildren(
          el("div", { class: "notice mono" }, `Copy now (shown once): ${res.token}`),
        );
        loadList();
      },
    },
    "Create token",
  );
  wrap.append(el("div", { class: "row", style: "margin-bottom:16px" }, nameInput, createBtn));

  const listCard = el("div", { class: "card" });
  wrap.append(listCard);

  async function loadList() {
    const res = await api<{ tokens: { id: string; name: string; prefix: string; revokedAt?: number }[] }>("/api/tokens");
    const tbody = el("tbody");
    for (const t of res.tokens) {
      tbody.append(
        el(
          "tr",
          {},
          el("td", {}, t.name),
          el("td", { class: "mono muted" }, t.prefix + "..."),
          el("td", {}, t.revokedAt ? el("span", { class: "badge" }, "revoked") : el("span", { class: "badge pub" }, "active")),
          el(
            "td",
            { style: "text-align:right" },
            t.revokedAt
              ? null
              : el(
                  "button",
                  {
                    class: "btn danger",
                    onClick: async () => {
                      await api(`/api/tokens/${encodeURIComponent(t.id)}`, { method: "DELETE" });
                      loadList();
                    },
                  },
                  "Revoke",
                ),
          ),
        ),
      );
    }
    if (res.tokens.length === 0) {
      tbody.append(el("tr", {}, el("td", { colspan: 4, class: "empty" }, "No tokens yet.")));
    }
    listCard.replaceChildren(el("table", {}, tbody));
  }
  loadList();
}

async function renderActivate(root: HTMLElement, user: User | null) {
  const wrap = el("main", { class: "wrap" });
  root.replaceChildren(topbar(user), wrap);
  const codeParam = new URLSearchParams(location.search).get("code") || "";
  const input = el("input", { class: "input mono", value: codeParam, placeholder: "XXXX-XXXX" });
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
              slot.replaceChildren(el("div", { class: "error" }, err.message));
            }
          },
        },
        "Approve",
      ),
    ),
  );
}

function renderShareFrame(root: HTMLElement, user: User | null) {
  const rawParts = location.pathname.replace(/^\/+|\/+$/g, "").split("/");
  const bucketSeg = decodeURIComponent(rawParts[1] || "");
  const rest = rawParts.slice(2).join("/");
  const next = location.pathname + location.search;
  const iframeSrc = `/api/open?next=${encodeURIComponent(next)}`;
  const dirPath = location.pathname.endsWith("/") ? location.pathname : location.pathname.replace(/[^/]+$/, "");
  const filesHref = `${dirPath}?view=files`;

  const bar = el(
    "header",
    { class: "topbar" },
    el(
      "div",
      { class: "row" },
      el("a", { class: "brand", href: "/" }, el("span", { class: "dot" }), "stache"),
      el("span", { class: "muted" }, "/"),
      el("span", { class: "mono" }, [bucketSeg, rest].filter(Boolean).join(" / ")),
    ),
    el(
      "div",
      { class: "row" },
      el("a", { class: "btn", href: filesHref }, "Files"),
      el("a", { class: "btn", href: iframeSrc, target: "_blank", rel: "noopener" }, "Direct"),
      user ? el("span", { class: "muted", style: "font-size:12.5px" }, user.email) : el("a", { class: "btn primary", href: `/auth/login?next=${encodeURIComponent(location.pathname + location.search)}` }, "Sign in"),
    ),
  );
  const iframe = el("iframe", { class: "frame-body", src: iframeSrc });
  root.replaceChildren(el("div", { class: "frame-shell" }, bar, iframe));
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
  } else if (p.startsWith("/activate")) {
    await renderActivate(root, user);
  } else if (p.startsWith("/s/")) {
    renderShareFrame(root, user);
  } else {
    await renderFilesystem(root, user);
  }
}

boot();
