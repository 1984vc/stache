import { describe, expect, it } from "vitest";
import { renderStashListing } from "../src/pages/listing";
import { MANIFEST_SCHEMA_VERSION, type StashManifest } from "../shared/types";

const SAMPLE: StashManifest = {
  schemaVersion: MANIFEST_SCHEMA_VERSION,
  name: "packet",
  space: "1984",
  title: "Robot packet",
  description: "A PDF and its notes",
  kind: "collection",
  entry: "",
  entryMode: "auto",
  buildId: "abc123def456",
  builtAt: "2026-12-10T00:00:00.000Z",
  tags: [],
  files: [
    { path: "report.pdf", size: 2048, sha256: "0".repeat(64), contentType: "application/pdf" },
    { path: "notes.md", size: 20, sha256: "0".repeat(64), contentType: "text/markdown" },
    { path: "notes.html", size: 400, sha256: "0".repeat(64), contentType: "text/html" },
    { path: "assets/logo.svg", size: 12, sha256: "0".repeat(64), contentType: "image/svg+xml" },
    { path: "notes/plan.md", size: 30, sha256: "0".repeat(64), contentType: "text/markdown" },
    { path: "notes/plan.html", size: 500, sha256: "0".repeat(64), contentType: "text/html" },
  ],
  access: { public: false, members: true, emails: [], roles: [] },
  state: { enabled: true, maxBytes: 262144, write: null },
  csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
};

describe("folder view", () => {
  it("lists folders and documents, hiding generated markdown pages", async () => {
    const html = await renderStashListing(SAMPLE, null).text();

    expect(html).toContain("Robot packet");
    expect(html).toContain('href="/s/packet/?view=files"');
    expect(html).toContain('href="/s/packet/assets/?view=files"');
    expect(html).toContain('href="/s/packet/notes/?view=files"');
    expect(html).toContain('href="/s/packet/report.pdf"');
    expect(html).toContain('href="/s/packet/notes.html"');
    expect(html).toContain(">notes.md</a>");
    // The generated `.html` path is in the href only; echoing it next to the
    // markdown name made the list look like it had two copies of every doc.
    expect(html).not.toContain("→ notes.html");
    expect(html.match(/notes\.html/g)).toHaveLength(1);
    // The generated page is listed through its markdown source, not twice.
    expect(html).not.toContain('<a href="/s/packet/notes.html">notes.html</a>');
  });

  it("scopes the view to a subdirectory with breadcrumbs", async () => {
    const html = await renderStashListing(SAMPLE, null, undefined, "notes").text();

    expect(html).toContain("Robot packet");
    expect(html).toContain("notes");
    expect(html).toContain('href="/s/packet/notes/plan.html"');
    expect(html).not.toContain('href="/s/packet/report.pdf"');
  });

  it("renders in the shell when framed", async () => {
    const res = renderStashListing(SAMPLE, null, "'self'");
    expect(res.headers.get("content-security-policy")).toContain("frame-ancestors 'self'");
    expect(res.headers.get("x-frame-options")).toBeNull();
  });

  it("leaves the header and footer to the shell frame", async () => {
    const framed = await renderStashListing(SAMPLE, null, "'self'");
    const html = await framed.text();
    const standalone = await renderStashListing(SAMPLE, null).text();

    expect(standalone).toContain('class="bar"');
    expect(standalone).toContain("/auth/login");
    expect(html).not.toContain('class="bar"');
    expect(html).not.toContain("/auth/login");
    expect(html).not.toContain("<footer>");
    expect(html).toContain("main data-embedded");
    expect(html).toContain("Robot packet");
    expect(html).toContain('src="/assets/location.js?listing=1"');
  });
});
