import { describe, expect, it } from "vitest";
import { signViewGrant, verifyViewGrant, type ViewGrant } from "../shared/view-grant";
import { cspFor } from "../src/csp";
import { renderStashFrame } from "../src/pages/frame";
import { MANIFEST_SCHEMA_VERSION, type StashManifest } from "../shared/types";

const SECRET = "test-signing-secret-32-bytes-long-0123456789";

const SAMPLE_MANIFEST: StashManifest = {
  schemaVersion: MANIFEST_SCHEMA_VERSION,
  name: "q4-deck",
  title: "Q4 Deck",
  description: "Quarterly numbers",
  kind: "markdown",
  entry: "index.html",
  buildId: "abc123def456",
  builtAt: "2026-12-10T00:00:00.000Z",
  tags: [],
  files: [],
  access: { public: false, members: false, emails: ["*@1984.vc"], roles: [] },
  state: { enabled: true, maxBytes: 262144, write: null },
  csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
};

describe("view grants", () => {
  const baseGrant: ViewGrant = {
    v: 1,
    kind: "open",
    stash: "q4-deck",
    identity: { sub: "user-1", email: "mdp@1984.vc", name: "Mark", roles: { isAdmin: true } },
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
    expect(cspFor(SAMPLE_MANIFEST, "https://stache.1984.vc")).toContain(
      "frame-ancestors https://stache.1984.vc",
    );
  });
});

describe("renderStashFrame", () => {
  it("renders toolbar, iframe, direct link and admin sharing controls", async () => {
    const res = renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u1", email: "mdp@1984.vc", roles: {} },
      admin: true,
      iframeSrc: "https://staches.1984.vc/_open?t=tok&next=%2Fs%2Fq4-deck%2F",
      frameOrigin: "https://staches.1984.vc",
      directUrl: "https://staches.1984.vc/s/q4-deck/",
      canonicalUrl: "https://stache.1984.vc/s/q4-deck/",
    });

    expect(res.headers.get("content-security-policy")).toContain(
      "frame-src 'self' https://staches.1984.vc",
    );
    expect(res.headers.get("content-security-policy")).toContain("frame-ancestors 'none'");

    const html = await res.text();
    expect(html).toContain('id="stash-frame"');
    expect(html).toContain('data-copy-link="https://stache.1984.vc/s/q4-deck/"');
    expect(html).toContain('href="https://staches.1984.vc/s/q4-deck/"');
    expect(html).toContain("data-open-share");
    expect(html).toContain('id="share-dialog"');
    expect(html).toContain("data-open-delete");
    expect(html).toContain('id="delete-dialog"');
    expect(html).toContain("*@1984.vc");
  });

  it("hides the sharing controls from non-admins", async () => {
    const res = renderStashFrame({
      manifest: SAMPLE_MANIFEST,
      session: { sub: "u2", email: "guest@1984.vc", roles: {} },
      admin: false,
      iframeSrc: "/s/q4-deck/",
      frameOrigin: "https://stache.1984.vc",
      directUrl: "/s/q4-deck/?raw=1",
      canonicalUrl: "https://stache.1984.vc/s/q4-deck/",
    });
    const html = await res.text();
    expect(html).not.toContain("data-open-share");
    expect(html).not.toContain('id="share-dialog"');
    expect(html).not.toContain("data-open-delete");
    expect(html).not.toContain('id="delete-dialog"');
    expect(html).toContain('href="/s/q4-deck/?raw=1"');
  });
});
