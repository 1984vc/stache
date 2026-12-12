import { describe, expect, it } from "vitest";
import { opensFolderView } from "../src/serve";
import { MANIFEST_SCHEMA_VERSION, type StashManifest } from "../shared/types";

const FILES = [
  { path: "report.pdf", size: 2048, sha256: "0".repeat(64), contentType: "application/pdf" },
  { path: "notes.md", size: 20, sha256: "0".repeat(64), contentType: "text/markdown" },
  { path: "notes.html", size: 400, sha256: "0".repeat(64), contentType: "text/html" },
  { path: "notes/plan.md", size: 30, sha256: "0".repeat(64), contentType: "text/markdown" },
  { path: "notes/plan.html", size: 500, sha256: "0".repeat(64), contentType: "text/html" },
  { path: "assets/logo.svg", size: 12, sha256: "0".repeat(64), contentType: "image/svg+xml" },
];

const SAMPLE: StashManifest = {
  schemaVersion: MANIFEST_SCHEMA_VERSION,
  name: "packet",
  space: "1984",
  title: "Robot packet",
  description: "",
  kind: "collection",
  entry: "",
  entryMode: "auto",
  buildId: "abc123def456",
  builtAt: "2026-12-10T00:00:00.000Z",
  tags: [],
  files: FILES,
  access: { public: false, members: true, emails: [], roles: [] },
  state: { enabled: true, maxBytes: 262144, write: null },
  csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
};

describe("opensFolderView", () => {
  it("opens the list for view=files and for directories", () => {
    expect(opensFolderView(SAMPLE, "/s/packet/", "?view=files")).toBe(true);
    expect(opensFolderView(SAMPLE, "/s/packet/", "")).toBe(true);
    expect(opensFolderView(SAMPLE, "/s/packet/assets", "")).toBe(true);
    expect(opensFolderView(SAMPLE, "/s/packet/notes/", "?view=files")).toBe(true);
    // Without view=files, notes/ collides with the generated notes.html and
    // the rendered page wins, exactly as serveStash resolves it.
    expect(opensFolderView(SAMPLE, "/s/packet/notes", "")).toBe(false);
  });

  it("does not treat files as the folder view", () => {
    expect(opensFolderView(SAMPLE, "/s/packet/report.pdf", "")).toBe(false);
    expect(opensFolderView(SAMPLE, "/s/packet/notes.html", "")).toBe(false);
    expect(opensFolderView(SAMPLE, "/s/packet/notes/plan.html", "")).toBe(false);
  });

  it("honours a root entry and a pinned empty entry", () => {
    const withIndex: StashManifest = {
      ...SAMPLE,
      entry: "index.html",
      files: [
        ...FILES,
        { path: "index.html", size: 10, sha256: "0".repeat(64), contentType: "text/html" },
      ],
    };
    expect(opensFolderView(withIndex, "/s/packet/", "")).toBe(false);
    expect(
      opensFolderView({ ...withIndex, entry: "", entryMode: "pinned" }, "/s/packet/", ""),
    ).toBe(true);
  });

  it("lets a single-page app route unknown paths", () => {
    expect(opensFolderView({ ...SAMPLE, kind: "app" }, "/s/packet/settings", "")).toBe(false);
  });
});
