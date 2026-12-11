import { describe, expect, it } from "vitest";
import type { Env } from "../src/env";
import { handleSearch, parseSearchKey, resultTarget, runSearch } from "../src/api/search";
import { searchInstanceName } from "../src/search";
import {
  MANIFEST_SCHEMA_VERSION,
  type Identity,
  type Space,
  type StashManifest,
} from "../shared/types";
import { createTeamSpace, defaultSpaceSearch } from "../shared/spaces";

const admin: Identity = { sub: "admin", email: "admin@example.com", roles: {} };
const member: Identity = { sub: "member", email: "member@example.com", roles: {} };

const team: Space = {
  ...createTeamSpace({
    id: "team",
    name: "Team",
    access: { public: false, members: true, emails: [], roles: [] },
    allowPublic: true,
    search: { ...defaultSpaceSearch(true), status: "ready", instanceId: searchInstanceName("team") },
    createdBy: "admin@example.com",
    now: "2026-12-11T00:00:00.000Z",
  }),
};

const manifest: StashManifest = {
  schemaVersion: MANIFEST_SCHEMA_VERSION,
  name: "notes-a3f9",
  space: "team",
  title: "Notes",
  description: "",
  kind: "markdown",
  folder: "robots",
  entry: "doc.html",
  entryMode: "auto",
  buildId: "abc",
  builtAt: "2026-12-11T00:00:00.000Z",
  tags: [],
  files: [
    { path: "doc.md", size: 10, sha256: "0".repeat(64), contentType: "text/markdown" },
    { path: "doc.html", size: 10, sha256: "1".repeat(64), contentType: "text/html" },
  ],
  access: { public: false, members: true, emails: [], roles: [] },
  state: { enabled: true, maxBytes: 262144, write: null },
  csp: { mode: "strict", scriptHashes: [], connect: [], images: [] },
};

function fakeEnv(spaces: Space[], manifests: StashManifest[], chunks: unknown[]) {
  const objects = new Map<string, string>();
  for (const space of spaces) {
    objects.set(`spaces/${space.id}/space.json`, JSON.stringify(space));
  }
  for (const item of manifests) {
    objects.set(`stashes/${item.name}/latest.json`, JSON.stringify(item));
  }
  const bucket = {
    async get(key: string) {
      const value = objects.get(key);
      return value === undefined
        ? null
        : { json: async () => JSON.parse(value), text: async () => value };
    },
    async put() {},
    async delete() {},
    async list() {
      return { objects: [], truncated: false, delimitedPrefixes: [] };
    },
  };
  const registry = {
    idFromName: () => "registry",
    get: () => ({
      list: async () => [],
      listSpaces: async () => spaces,
      refresh: async () => undefined,
      upsert: async () => undefined,
      remove: async () => undefined,
      upsertSpace: async () => undefined,
      removeSpace: async () => undefined,
    }),
  };
  const instance = {
    search: async () => ({ chunks, errors: [] }),
    info: async () => ({}),
    stats: async () => ({}),
    jobs: { create: async () => ({}) },
  };
  const search = {
    create: async () => instance,
    get: () => instance,
    delete: async () => undefined,
    search: async () => ({ chunks, errors: [] }),
  };
  return {
    STACHE_BUCKET: bucket,
    REGISTRY: registry,
    SEARCH: search,
    SEARCH_ENABLED: "1",
    STACHE_BUCKET_NAME: "bucket",
    ADMIN_EMAILS: "admin@example.com",
    ADMIN_ROLES: "",
    ENVIRONMENT: "test",
  } as unknown as Env;
}

describe("AI Search keys and targets", () => {
  it("parses R2 source keys", () => {
    expect(parseSearchKey("spaces/team/stashes/notes-a3f9/files/notes/plan.md")).toEqual({
      space: "team",
      stash: "notes-a3f9",
      path: "notes/plan.md",
    });
    expect(parseSearchKey("stashes/notes-a3f9/files/plan.md")).toBeNull();
    expect(parseSearchKey("spaces/me/stashes/notes/files/plan.md")).toBeNull();
  });

  it("makes safe instance names", () => {
    expect(searchInstanceName("team")).toBe("space-team");
    expect(searchInstanceName("team.docs")).toBe("space-team-docs");
    expect(searchInstanceName("personal-abc123")).toBe("space-personal-abc123");
  });

  it("opens a markdown hit at its rendered page and dedupes the pair", () => {
    expect(resultTarget(manifest, "doc.md")).toEqual({
      key: "notes-a3f9:doc.html",
      served: "doc.html",
    });
    expect(resultTarget(manifest, "doc.html")).toEqual({
      key: "notes-a3f9:doc.html",
      served: "doc.html",
    });
  });
});

describe("admin-only search", () => {
  const env = fakeEnv([team], [manifest], []);

  it("rejects anonymous and non-admin callers", async () => {
    const anonymous = await handleSearch(new Request("https://x/api/search?q=notes"), env, {
      identity: null,
      via: null,
    });
    expect(anonymous.status).toBe(401);

    const nonAdmin = await handleSearch(new Request("https://x/api/search?q=notes"), env, {
      identity: member,
      via: "bearer",
    });
    expect(nonAdmin.status).toBe(403);
  });

  it("says so when search is not configured", async () => {
    const disabled = { ...env, SEARCH: undefined } as unknown as Env;
    const response = await handleSearch(new Request("https://x/api/search?q=notes"), disabled, {
      identity: admin,
      via: "bearer",
    });
    expect(response.status).toBe(503);
  });
});

describe("search post-filtering", () => {
  it("dedupes markdown/html and drops deleted files", async () => {
    const env = fakeEnv(
      [team],
      [manifest],
      [
        {
          score: 0.9,
          text: "The plan",
          item: { key: "spaces/team/stashes/notes-a3f9/files/doc.md" },
        },
        {
          score: 0.7,
          text: "The plan rendered",
          item: { key: "spaces/team/stashes/notes-a3f9/files/doc.html" },
        },
        {
          score: 0.8,
          text: "Deleted",
          item: { key: "spaces/team/stashes/notes-a3f9/files/gone.md" },
        },
      ],
    );

    const result = await runSearch(env, admin, {
      q: "plan",
      space: "team",
      stash: null,
      folder: null,
      limit: 10,
    });

    if (!result.ok) throw new Error(`${result.status}: ${result.message}`);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.data.hits).toHaveLength(1);
    expect(result.data.hits[0]?.path).toBe("doc.html");
    expect(result.data.hits[0]?.score).toBe(0.9);
    expect(result.data.hits[0]?.url).toBe("/s/notes-a3f9/doc.html");
  });

  it("does not search another admin's personal space", async () => {
    const personal = {
      ...team,
      id: "personal-aaaaaaaaaaaa",
      name: "Personal",
      kind: "personal" as const,
      access: { public: false, members: false, emails: ["owner@example.com"], roles: [] },
      search: {
        ...team.search,
        instanceId: searchInstanceName("personal-aaaaaaaaaaaa"),
      },
    };
    const env = fakeEnv([personal], [manifest], []);

    const result = await runSearch(env, admin, {
      q: "plan",
      space: "personal-aaaaaaaaaaaa",
      stash: null,
      folder: null,
      limit: 10,
    });
    expect(result.ok).toBe(false);
    if (!result.ok) expect(result.status).toBe(404);
  });
});
