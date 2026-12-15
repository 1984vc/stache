import { describe, expect, it } from "vitest";
import type { Env } from "../src/env";
import type { StashManifest, StateDocument } from "../shared/types";
import { stateObjectName } from "../src/clients";
import { runStateBackup, STATE_BACKUP_PREFIX } from "../src/state-backup";

class MemoryBucket {
  readonly store = new Map<string, Uint8Array>();

  async put(key: string, value: string | Uint8Array) {
    this.store.set(key, typeof value === "string" ? new TextEncoder().encode(value) : value);
  }

  async get(key: string) {
    const bytes = this.store.get(key);
    if (!bytes) return null;
    return {
      async text() {
        return new TextDecoder().decode(bytes);
      },
      async json() {
        return JSON.parse(new TextDecoder().decode(bytes));
      },
      async arrayBuffer() {
        return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
      },
    };
  }

  async list(options: { prefix: string; delimiter?: string; cursor?: string }) {
    const keys = [...this.store.keys()].filter((key) => key.startsWith(options.prefix)).sort();
    const delimited = new Set<string>();
    const objects: { key: string }[] = [];
    for (const key of keys) {
      if (options.delimiter) {
        const rest = key.slice(options.prefix.length);
        const at = rest.indexOf(options.delimiter);
        if (at >= 0) {
          delimited.add(options.prefix + rest.slice(0, at + options.delimiter.length));
          continue;
        }
      }
      objects.push({ key });
    }
    return { objects, delimitedPrefixes: [...delimited], truncated: false, cursor: undefined };
  }
}

function manifest(name: string, space = "1984"): StashManifest {
  return {
    schemaVersion: 1,
    name,
    space,
    title: `Title ${name}`,
    description: "",
    kind: "markdown",
    entry: "",
    entryMode: "auto",
    buildId: "build-1",
    builtAt: "2026-12-14T00:00:00.000Z",
    tags: [],
    files: [],
    access: { public: false, members: true, emails: [], roles: [] },
    state: { enabled: true, maxBytes: 262144, write: null },
    csp: { mode: "artifact", scriptHashes: [], connect: [], images: [] },
  };
}

describe("daily state backup", () => {
  it("writes each stache's Durable Object state into dated R2 files", async () => {
    const bucket = new MemoryBucket();
    const docs = new Map<string, StateDocument>([
      [
        stateObjectName("notes"),
        {
          value: { counter: 7, items: ["a"] },
          version: 4,
          updatedAt: "2026-12-14T12:00:00.000Z",
          updatedBy: "alice@example.com",
        },
      ],
      [
        stateObjectName("other"),
        { value: null, version: 0, updatedAt: null, updatedBy: null },
      ],
    ]);
    await bucket.put("stashes/notes/latest.json", JSON.stringify(manifest("notes")));
    await bucket.put("stashes/other/latest.json", JSON.stringify(manifest("other", "personal-123")));
    const env = {
      STACHE_BUCKET: bucket,
      STASH_STATE: {
        idFromName: (name: string) => name,
        get: (id: string) => ({
          async get() {
            return docs.get(id) ?? { value: null, version: 0, updatedAt: null, updatedBy: null };
          },
        }),
      },
    } as unknown as Env;

    const summary = await runStateBackup(env, { now: new Date("2026-12-15T03:00:00.000Z") });
    expect(summary).toEqual({ saved: ["notes", "other"], failed: [] });

    const notesKey = `${STATE_BACKUP_PREFIX}/1984/notes/2026-12-15.json`;
    const otherKey = `${STATE_BACKUP_PREFIX}/personal-123/other/2026-12-15.json`;
    const notes = JSON.parse(new TextDecoder().decode(bucket.store.get(notesKey)));
    expect(notes).toMatchObject({
      schemaVersion: 1,
      name: "notes",
      space: "1984",
      title: "Title notes",
      savedAt: "2026-12-15T03:00:00.000Z",
      buildId: "build-1",
      state: {
        value: { counter: 7, items: ["a"] },
        version: 4,
        updatedBy: "alice@example.com",
      },
    });
    const other = JSON.parse(new TextDecoder().decode(bucket.store.get(otherKey)));
    expect(other.state).toEqual({ value: null, version: 0, updatedAt: null, updatedBy: null });
  });

  it("records failures without stopping other staches", async () => {
    const bucket = new MemoryBucket();
    await bucket.put("stashes/broken/latest.json", JSON.stringify({ name: "broken" }));
    await bucket.put("stashes/ok/latest.json", JSON.stringify(manifest("ok")));
    const env = {
      STACHE_BUCKET: bucket,
      STASH_STATE: {
        idFromName: (name: string) => name,
        get: () => ({
          async get() {
            return { value: null, version: 0, updatedAt: null, updatedBy: null };
          },
        }),
      },
    } as unknown as Env;
    const summary = await runStateBackup(env, { now: new Date("2026-12-15T03:00:00.000Z") });
    expect(summary.saved).toEqual(["ok"]);
    expect(summary.failed.map((entry) => entry.name)).toEqual(["broken"]);
  });
});
