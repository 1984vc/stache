import { describe, expect, it } from "vitest";
import type { Env } from "../src/env";
import type { StashManifest } from "../shared/types";
import { MAX_STASH_VERSIONS, type StashVersion } from "../shared/versions";
import { createVersion, listVersions, restoreVersion } from "../src/versions";

interface Stored {
  bytes: Uint8Array;
  contentType: string;
}

/**
 * The smallest R2 surface the version store uses, including the
 * `prefix` + `delimiter` common-prefix behaviour.
 */
class MemoryBucket {
  readonly store = new Map<string, Stored>();

  async put(key: string, value: Uint8Array | string, options?: { httpMetadata?: { contentType?: string } }) {
    const bytes = typeof value === "string" ? new TextEncoder().encode(value) : value;
    this.store.set(key, {
      bytes,
      contentType: options?.httpMetadata?.contentType ?? "application/octet-stream",
    });
  }

  async get(key: string) {
    const found = this.store.get(key);
    if (!found) return null;
    return {
      key,
      size: found.bytes.byteLength,
      body: found.bytes,
      async arrayBuffer() {
        return found.bytes.buffer.slice(
          found.bytes.byteOffset,
          found.bytes.byteOffset + found.bytes.byteLength,
        );
      },
      async text() {
        return new TextDecoder().decode(found.bytes);
      },
      async json() {
        return JSON.parse(new TextDecoder().decode(found.bytes));
      },
    };
  }

  async delete(key: string) {
    this.store.delete(key);
  }

  async list(options: { prefix: string; delimiter?: string; cursor?: string }) {
    const { prefix, delimiter } = options;
    const keys = [...this.store.keys()].filter((key) => key.startsWith(prefix)).sort();
    const objects: { key: string }[] = [];
    const delimited = new Set<string>();
    for (const key of keys) {
      if (delimiter) {
        const rest = key.slice(prefix.length);
        const at = rest.indexOf(delimiter);
        if (at >= 0) {
          delimited.add(prefix + rest.slice(0, at + delimiter.length));
          continue;
        }
      }
      objects.push({ key });
    }
    return {
      objects,
      delimitedPrefixes: [...delimited].sort(),
      truncated: false,
      cursor: undefined,
    };
  }
}

function manifest(overrides: Partial<StashManifest> = {}): StashManifest {
  return {
    schemaVersion: 1,
    name: "notes",
    space: "1984",
    title: "Notes",
    description: "",
    kind: "markdown",
    entry: "notes.html",
    buildId: "build-1",
    builtAt: "2026-12-11T00:00:00.000Z",
    tags: [],
    files: [
      {
        path: "notes.md",
        size: 6,
        sha256: "0".repeat(64),
        contentType: "text/markdown; charset=utf-8",
      },
    ],
    access: { public: false, members: true, emails: [], roles: [] },
    state: { enabled: true, maxBytes: 262144, write: null },
    csp: { mode: "artifact", scriptHashes: [], connect: [], images: [] },
    ...overrides,
  };
}

const ROOT = "spaces/1984/stashes/notes";

function envFor(bucket: MemoryBucket): Env {
  return { STACHE_BUCKET: bucket } as unknown as Env;
}

describe("version store", () => {
  it("snapshots the bytes it is about to replace", async () => {
    const bucket = new MemoryBucket();
    const env = envFor(bucket);
    const stash = manifest();
    await bucket.put(`${ROOT}/files/notes.md`, "# v1\n");

    const version = await createVersion(env, stash, {
      paths: ["notes.md"],
      createdBy: "mdp@example.com",
      reason: "overwrite",
    });
    expect(version).not.toBeNull();
    const stored = bucket.store.get(`${ROOT}/versions/${version?.id}/files/notes.md`);
    expect(new TextDecoder().decode(stored?.bytes)).toBe("# v1\n");

    const listed = await listVersions(env, stash);
    expect(listed.map((entry) => entry.id)).toEqual([version?.id]);
    expect(listed[0]?.files[0]?.path).toBe("notes.md");
  });

  it("restores a snapshot and snapshots the current bytes first", async () => {
    const bucket = new MemoryBucket();
    const env = envFor(bucket);
    const stash = manifest();
    await bucket.put(`${ROOT}/files/notes.md`, "# old\n");
    const first = await createVersion(env, stash, {
      paths: ["notes.md"],
      createdBy: "mdp@example.com",
      reason: "overwrite",
    });

    await bucket.put(`${ROOT}/files/notes.md`, "# new\n");
    const restored = await restoreVersion(env, stash, first?.id ?? "", "mdp@example.com");
    expect(restored?.files).toEqual(["notes.md"]);
    expect(new TextDecoder().decode(bucket.store.get(`${ROOT}/files/notes.md`)?.bytes)).toBe("# old\n");

    // The restored `.md` also re-renders its page.
    expect(bucket.store.has(`${ROOT}/files/notes.html`)).toBe(true);
    const versions = await listVersions(env, stash);
    expect(versions.some((entry) => entry.reason === "restore")).toBe(true);
  });

  it(`keeps only the newest ${MAX_STASH_VERSIONS} snapshots`, async () => {
    const bucket = new MemoryBucket();
    const env = envFor(bucket);
    const stash = manifest();
    await bucket.put(`${ROOT}/files/notes.md`, "x");
    for (let index = 0; index < MAX_STASH_VERSIONS + 3; index += 1) {
      const created = await createVersion(env, stash, {
        paths: ["notes.md"],
        createdBy: "mdp@example.com",
        reason: "manual",
      });
      expect(created).not.toBeNull();
    }
    const versions: StashVersion[] = await listVersions(env, stash);
    expect(versions).toHaveLength(MAX_STASH_VERSIONS);
  });

  it("refuses an unknown version id", async () => {
    const bucket = new MemoryBucket();
    const result = await restoreVersion(envFor(bucket), manifest(), "../../etc/passwd", "x");
    expect(result).toBeNull();
  });
});
