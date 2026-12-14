import { describe, expect, it } from "vitest";
import { signViewGrant, verifyViewGrant, type ViewGrant } from "../shared/view-grant";
import { compileCspInput } from "../shared/config";
import { cspFor } from "../src/csp";
import { renderStashFrame } from "../src/pages/frame";
import { unauthorizedStashResponse } from "../src/pages/gate";
import { MANIFEST_SCHEMA_VERSION, type StashManifest } from "../shared/types";

const SECRET = "test-signing-secret-32-bytes-long-0123456789";

const SAMPLE_MANIFEST: StashManifest = {
  schemaVersion: MANIFEST_SCHEMA_VERSION,
  name: "q4-deck",
  space: "1984",
  title: "Q4 Deck",
  description: "Quarterly numbers",
  kind: "markdown",
  entry: "index.html",
  buildId: "abc123def456",
  builtAt: "2026-12-10T00:00:00.000Z",
  tags: [],
  files: [
    {
      path: "doc.md",
      size: 12,
      sha256: "0".repeat(64),
      contentType: "text/markdown; charset=utf-8",
    },
  ],
  access: { public: false, members: false, emails: ["*@example.com"], roles: [] },
  state: { enabled: true, maxBytes: 262144, write: null },
  csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
};

describe("view grants", () => {
  const baseGrant: ViewGrant = {
    v: 1,
    kind: "open",
    stash: "q4-deck",
    identity: { sub: "user-1", email: "mdp@example.com", name: "Mark", roles: { isAdmin: true } },
    exp: Math.floor(Date.now() / 1000) + 120,
  };

  it("signs and verifies a valid grant", async () => {
    const token = await signViewGrant(baseGrant, SECRET);
    const verified = await verifyViewGrant(token, SECRET, "open", "q4-deck");
    expect(verified).toEqual(baseGrant);
  });

  it("rejects wrong kind, wrong stash, expired or tampered tokens", async () => {
    const token = await signViewGrant(baseGrant, SECRET);
    expect(await verifyViewGrant(token, SECRET, "view", "q4-deck")).toBeNull();
    expect(await verifyViewGrant(token, SECRET, "open", "other-stash")).toBeNull();
    expect(await verifyViewGrant(token, "wrong-secret", "open", "q4-deck")).toBeNull();
    expect(await verifyViewGrant(`${token}x`, SECRET, "open", "q4-deck")).toBeNull();

    const expired = await signViewGrant({ ...baseGrant, exp: 1000 }, SECRET);
    expect(await verifyViewGrant(expired, SECRET, "open", "q4-deck", 2_000_000)).toBeNull();
  });
});

describe("cspFor", () => {
  it("defaults frame-ancestors to none and allows explicit shell origins", () => {
    expect(cspFor(SAMPLE_MANIFEST)).toContain("frame-ancestors 'none'");
    expect(cspFor(SAMPLE_MANIFEST, "'self'")).toContain("frame-ancestors 'self'");
    expect(cspFor(SAMPLE_MANIFEST, "https://stache.example.com")).toContain(
      "frame-ancestors https://stache.example.com",
    );
  });

  it("allows curated static CDNs in artifact mode without opening arbitrary connect-src", () => {
    const artifactManifest: StashManifest = {
      ...SAMPLE_MANIFEST,
      csp: { mode: "artifact", scriptHashes: [], connect: ["https://api.example.com"], images: [] },
    };
    const header = cspFor(artifactManifest, "https://stache.example.com") ?? "";
    expect(header).toContain("script-src 'self' 'unsafe-inline' 'unsafe-eval' blob: https://esm.sh https://cdn.jsdelivr.net https://unpkg.com https://cdnjs.cloudflare.com https://cdn.tailwindcss.com");
    expect(header).toContain("style-src 'self' 'unsafe-inline' https://cdn.jsdelivr.net https://unpkg.com https://cdnjs.cloudflare.com https://fonts.googleapis.com");
    expect(header).toContain("font-src 'self' data: https://fonts.gstatic.com");
    expect(header).toContain("img-src 'self' data: blob: https:");
    expect(header).toContain("connect-src 'self' https://esm.sh https://cdn.jsdelivr.net https://unpkg.com https://cdnjs.cloudflare.com https://api.example.com");
    expect(header).not.toMatch(/connect-src [^;]* https:(\s|;|$)/);
    expect(header).toContain("frame-ancestors https://stache.example.com");
  });

  it("validates API csp inputs", () => {
    const base = { mode: "artifact" as const, connect: [], images: [] };
    expect(compileCspInput("strict", base)).toEqual({ mode: "strict", connect: [], images: [] });
    expect(compileCspInput({ mode: "artifact", connect: ["https://api.example.com"] }, base)).toEqual({
      mode: "artifact",
      connect: ["https://api.example.com"],
      images: [],
    });
    expect(() => compileCspInput("bogus", base)).toThrow();
    expect(() => compileCspInput({ connect: ["javascript:alert(1)"] }, base)).toThrow();
  });
});

describe("renderStashFrame", () => {
  it("renders toolbar, iframe, direct link and admin sharing controls", async () => {
    const res = renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u1", email: "mdp@example.com", roles: {} },
      admin: true,
      iframeSrc: "https://staches.example.com/_open?t=tok&next=%2Fs%2Fq4-deck%2F",
      frameOrigin: "https://staches.example.com",
      directUrl: "https://staches.example.com/s/q4-deck/",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    });

    expect(res.headers.get("content-security-policy")).toContain(
      "frame-src 'self' https://staches.example.com",
    );
    expect(res.headers.get("content-security-policy")).toContain("frame-ancestors 'none'");

    const html = await res.text();
    expect(html).toContain('id="stash-frame"');
    expect(html).toContain('id="copy-agent-btn"');
    expect(html).toContain('data-viewer=');
    expect(html).toContain('data-space="1984"');
    expect(html).toContain('id="share-menu"');
    expect(html).toContain('data-copy-link="https://stache.example.com/s/q4-deck/"');
    expect(html).toContain("data-copy-prompt");
    expect(html).toContain('href="https://staches.example.com/s/q4-deck/"');
    expect(html).toContain('href="https://stache.example.com/s/q4-deck/?view=files"');
    expect(html).toContain("data-open-share");
    expect(html).toContain('id="share-dialog"');
    expect(html).toContain("data-open-details");
    expect(html).toContain('id="details-dialog"');
    expect(html).toContain('id="details-form"');
    expect(html).toContain('id="stash-title"');
    expect(html).toContain('data-description="Quarterly numbers"');
    expect(html).toContain("title title-button");
    expect(html).toContain("data-open-delete");
    expect(html).toContain('id="delete-dialog"');
    expect(html).toContain("*@example.com");
    expect(html).toContain('id="edit-toggle"');
    expect(html).toContain('id="editor-stage"');
    expect(html).toContain('id="editor-root"');
    expect(html).toContain("data-editor-hash=");
    expect(html).toContain("data-md-paths=");
    expect(html).toContain('id="comments-btn"');
    expect(html).toContain('id="comments-drawer"');
    expect(html).toContain('id="comment-form"');
    expect(html).toContain('id="history-btn"');
    expect(html).toContain('id="history-dialog"');
    expect(html).toContain('id="snapshot-btn"');
    expect(html).toContain('id="history-list"');
    // Account links sit in the shell bar, top right, not in a second row.
    expect(html).toContain('id="account-menu"');
    expect(html).toContain('href="/api/stashes"');
    expect(html).toContain('href="/settings/tokens"');
    expect(html).toContain('href="/auth/logout"');
    expect(html).toContain("mdp@example.com");
  });

  it("offers Edit for collections and exposes the markdown path list", async () => {
    const collection: StashManifest = {
      ...SAMPLE_MANIFEST,
      kind: "collection",
      entry: "",
      files: [
        { path: "README.md", size: 10, sha256: "0".repeat(64), contentType: "text/markdown" },
        { path: "README.html", size: 10, sha256: "0".repeat(64), contentType: "text/html" },
        { path: "draft.md", size: 10, sha256: "0".repeat(64), contentType: "text/markdown" },
        { path: "draft.html", size: 10, sha256: "0".repeat(64), contentType: "text/html" },
      ],
    };
    const html = await renderStashFrame({
      manifest: collection,
      session: { sub: "u1", email: "mdp@example.com", roles: {} },
      admin: true,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    }).text();

    expect(html).toContain('id="edit-toggle"');
    expect(html).not.toContain('id="edit-file"');
    expect(html).toContain('data-md-paths="[&quot;README.md&quot;,&quot;draft.md&quot;]"');
    expect(html).toContain('data-entry=""');
  });

  it("hides the editor from non-admins and from non-markdown staches", async () => {
    const nonAdmin = await renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u2", email: "guest@example.com", roles: {} },
      admin: false,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    }).text();
    expect(nonAdmin).not.toContain('id="edit-toggle"');
    expect(nonAdmin).not.toContain('id="editor-stage"');

    const staticStash = await renderStashFrame({
      manifest: { ...SAMPLE_MANIFEST, kind: "static" },
      session: { sub: "u1", email: "mdp@example.com", roles: {} },
      admin: true,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    }).text();
    expect(staticStash).not.toContain('id="edit-toggle"');
  });

  it("hides the sharing controls from non-admins", async () => {
    const res = renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u2", email: "guest@example.com", roles: {} },
      admin: false,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    });
    const html = await res.text();
    expect(html).toContain('id="share-menu"');
    expect(html).toContain("data-copy-prompt");
    expect(html).not.toContain("data-open-share");
    expect(html).not.toContain('id="share-dialog"');
    expect(html).not.toContain("data-open-details");
    expect(html).not.toContain('id="details-dialog"');
    expect(html).toContain('<span class="title"');
    expect(html).not.toContain("data-open-delete");
    expect(html).not.toContain('id="delete-dialog"');
    // Notes are for readers; version history needs write access.
    expect(html).toContain('id="comments-btn"');
    expect(html).toContain('id="comments-drawer"');
    expect(html).not.toContain('id="history-btn"');
    expect(html).not.toContain('id="history-dialog"');
    expect(html).toContain('href="/s/q4-deck/?raw=1"');
    expect(html).toContain('id="account-menu"');
  });

  it("hides document actions on the folder view", async () => {
    const html = await renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u1", email: "mdp@example.com", roles: {} },
      admin: true,
      iframeSrc: "/s/q4-deck/?view=files",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
      listing: true,
    }).text();

    expect(html).toMatch(/id="edit-toggle"[^>]* hidden/);
    expect(html).toMatch(/id="history-btn"[^>]* hidden/);
    expect(html).toMatch(/data-files-link[^>]* hidden/);
    // Notes, sharing and copy-for-agent still apply to the stache as a whole.
    expect(html).toContain('id="comments-btn"');
    expect(html).toContain('id="share-menu"');
    expect(html).toContain('id="copy-agent-btn"');
  });

  it("offers sign in instead of the account menu to anonymous viewers", async () => {
    const html = await renderStashFrame({
      manifest: { ...SAMPLE_MANIFEST, access: { public: true, members: false, emails: [], roles: [] } },
      session: null,
      admin: false,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.example.com",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.example.com/s/q4-deck/",
    }).text();

    expect(html).not.toContain('id="account-menu"');
    expect(html).toContain('href="/auth/login"');
  });
});

describe("unauthorizedStashResponse", () => {
  it("returns a 401 HTML gate page with who can access and agent instructions instead of 302", async () => {
    const req = new Request("https://stache.example.com/s/q4-deck/", {
      headers: { accept: "text/html", "sec-fetch-mode": "navigate" },
    });
    const res = unauthorizedStashResponse({
      request: req,
      manifest: SAMPLE_MANIFEST,
      origin: "https://stache.example.com",
      targetPath: "/s/q4-deck/",
    });
    expect(res.status).toBe(401);
    expect(res.headers.get("content-type")).toContain("text/html");
    const body = await res.text();
    expect(body).toContain("*@example.com");
    expect(body).toContain("/auth/login?next=%2Fs%2Fq4-deck%2F");
    expect(body).toContain("/cli");
    expect(body).toContain("stache login");
    expect(body).toContain("/llms.txt");
    expect(body).toContain("https://stache.example.com/mcp");
  });

  it("returns 401 markdown instructions for bare agent/curl requests", async () => {
    const req = new Request("https://stache.example.com/s/q4-deck/", {
      headers: { accept: "*/*" },
    });
    const res = unauthorizedStashResponse({
      request: req,
      manifest: SAMPLE_MANIFEST,
      origin: "https://stache.example.com",
      targetPath: "/s/q4-deck/",
    });
    expect(res.status).toBe(401);
    expect(res.headers.get("content-type")).toContain("text/markdown");
    const body = await res.text();
    expect(body).toContain("*@example.com");
    expect(body).toContain("https://stache.example.com/api/auth/device");
    expect(body).toContain("https://stache.example.com/llms.txt");
    expect(body).toContain("https://stache.example.com/mcp");
  });

  it("returns 401 JSON with access and guide for JSON clients", async () => {
    const req = new Request("https://stache.example.com/s/q4-deck/", {
      headers: { accept: "application/json" },
    });
    const res = unauthorizedStashResponse({
      request: req,
      manifest: SAMPLE_MANIFEST,
      origin: "https://stache.example.com",
      targetPath: "/s/q4-deck/",
    });
    expect(res.status).toBe(401);
    const data = (await res.json()) as Record<string, string>;
    expect(data.access).toBe("*@example.com");
    expect(data.guide).toBe("https://stache.example.com/llms.txt");
    expect(data.mcp).toBe("https://stache.example.com/mcp");
    expect(data.device_auth).toBe("https://stache.example.com/api/auth/device");
  });
});
