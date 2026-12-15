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
  access: { public: boolean };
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

  let data: { bucket: string; path: string; parent: string | null; share: Share | null; entries: Entry[] };
  try {
    data = await api(`/api/fs/list?bucket=${encodeURIComponent(bucketSlug)}&path=${encodeURIComponent(currentPath)}`);
  } catch (err: any) {
    showError(err.message);
    return;
  }

  // Breadcrumbs scoped to this bucket.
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
          const name = prompt("New folder name:");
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

  if (data.share) {
    actions.append(
      el(
        "button",
        {
          class: "btn danger",
          onClick: async () => {
            if (!confirm(`Unshare ${data.path}? Files remain on disk.`)) return;
            await api(`/api/shares/${encodeURIComponent(data.share!.slug)}`, { method: "DELETE" });
            location.reload();
          },
        },
        "Unshare",
      ),
    );
  } else {
    actions.append(
      el(
        "button",
        {
          class: "btn",
          onClick: async () => {
            const slug = prompt("Share slug (leave blank for auto):", "") || undefined;
            const pub = confirm("Make this share public (anyone with the link)? Cancel = signed-in members only.");
            try {
              await api("/api/shares", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ bucket: bucket.slug, path: data.path, slug, public: pub }),
              });
              location.reload();
            } catch (err: any) {
              showError(err.message);
            }
          },
        },
        "Share directory",
      ),
    );
  }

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
      : `/api/fs/file?bucket=${encodeURIComponent(bucket.slug)}&path=${encodeURIComponent(entry.path)}`;
    const badge = entry.share
      ? el("a", { class: "badge pub", href: `/s/${encodeURIComponent(entry.share)}/`, style: "margin-left:8px" }, `/s/${entry.share}/`)
      : null;
    tbody.append(
      el(
        "tr",
        {},
        el("td", {}, el("a", { class: "mono", href }, isDir ? `${entry.name}/` : entry.name), badge),
        el("td", { class: "mono muted" }, isDir ? "dir" : formatSize(entry.size)),
        el(
          "td",
          { style: "text-align:right" },
          el(
            "button",
            {
              class: "btn danger",
              onClick: async () => {
                if (!confirm(`Delete ${entry.path}?`)) return;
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
  const parts = location.pathname.replace(/^\/+|\/+$/g, "").split("/");
  const slug = parts[1] || "";
  const sub = "/" + parts.slice(2).join("/");
  const next = `/s/${encodeURIComponent(slug)}${sub === "/" ? "/" : sub}${location.search}`;
  const iframeSrc = `/api/stashes/${encodeURIComponent(slug)}/open?next=${encodeURIComponent(next)}`;

  const bar = el(
    "header",
    { class: "topbar" },
    el(
      "div",
      { class: "row" },
      el("a", { class: "brand", href: "/" }, el("span", { class: "dot" }), "stache"),
      el("span", { class: "muted" }, "/"),
      el("span", { class: "mono" }, slug),
    ),
    el(
      "div",
      { class: "row" },
      el("a", { class: "btn", href: `/s/${encodeURIComponent(slug)}/?view=files` }, "Files"),
      el("a", { class: "btn", href: iframeSrc, target: "_blank", rel: "noopener" }, "Direct"),
      user ? el("span", { class: "muted", style: "font-size:12.5px" }, user.email) : el("a", { class: "btn primary", href: `/auth/login?next=${encodeURIComponent(location.pathname)}` }, "Sign in"),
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
