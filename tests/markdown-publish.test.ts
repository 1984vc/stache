import { describe, expect, it } from "vitest";
import type { Env } from "../src/env";
import { publishMarkdownBody } from "../src/markdown-publish";
import { renderMarkdownSource } from "../shared/markdown";
import { MANIFEST_SCHEMA_VERSION, type StashManifest } from "../shared/types";

function fakeEnv(initial: Record<string, string>) {
  const objects = new Map(Object.entries(initial));
  const bucket = {
    async get(key: string) {
      const value = objects.get(key);
      if (value === undefined) return null;
      return { text: async () => value };
    },
    async put(key: string, value: string | Uint8Array) {
      objects.set(key, typeof value === "string" ? value : new TextDecoder().decode(value));
    },
    async delete(key: string) {
      objects.delete(key);
    },
  };
  const registry = {
    idFromName: () => "registry",
    get: () => ({
      upsert: async () => undefined,
      remove: async () => undefined,
      list: async () => [],
      refresh: async () => undefined,
    }),
  };
  return { env: { STACHE_BUCKET: bucket, REGISTRY: registry } as unknown as Env, objects };
}

function manifest(entry: string, files: StashManifest["files"]): StashManifest {
  return {
    schemaVersion: MANIFEST_SCHEMA_VERSION,
    name: "legacy",
    title: "Legacy",
    description: "",
    kind: "markdown",
    entry,
    entryMode: "auto",
    buildId: "",
    builtAt: "2026-12-10T00:00:00.000Z",
    tags: [],
    files,
    access: { public: false, members: true, emails: [], roles: [] },
    state: { enabled: true, maxBytes: 262144, write: null },
    csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
  };
}

const mdFile = {
  path: "demo.md",
  size: 10,
  sha256: "0".repeat(64),
  contentType: "text/markdown; charset=utf-8",
};

describe("publishMarkdownBody", () => {
  it("replaces the legacy index.html render with the page next to the source", async () => {
    const legacyHtml = new TextDecoder().decode(
      renderMarkdownSource({
        stash: "legacy",
        path: "demo.md",
        source: "# Old\n",
        description: "",
        builtAt: "2026-12-10T00:00:00.000Z",
      }).files.find((file) => file.path === "demo.html")?.bytes,
    );
    const { env, objects } = fakeEnv({
      "stashes/legacy/files/index.html": legacyHtml,
    });
    const stash = manifest("index.html", [
      mdFile,
      { path: "index.html", size: legacyHtml.length, sha256: "1".repeat(64), contentType: "text/html" },
    ]);

    await publishMarkdownBody(env, stash, "demo.md", "# New\n", "");

    expect(stash.entry).toBe("demo.html");
    expect(stash.kind).toBe("markdown");
    expect(stash.files.map((file) => file.path).sort()).toEqual(["demo.html", "demo.md"]);
    expect(objects.has("stashes/legacy/files/index.html")).toBe(false);
    expect(objects.has("stashes/legacy/files/demo.html")).toBe(true);
  });

  it("keeps an uploaded index.html that does not carry the doc template markers", async () => {
    const { env, objects } = fakeEnv({
      "stashes/legacy/files/index.html": "<!doctype html><body>a real report</body>",
    });
    const stash = manifest("index.html", [
      mdFile,
      { path: "index.html", size: 30, sha256: "1".repeat(64), contentType: "text/html" },
    ]);

    await publishMarkdownBody(env, stash, "demo.md", "# New\n", "");

    expect(stash.entry).toBe("index.html");
    expect(stash.files.map((file) => file.path).sort()).toEqual(["demo.html", "demo.md", "index.html"]);
    expect(objects.has("stashes/legacy/files/index.html")).toBe(true);
  });
});
