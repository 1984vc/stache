import { DatabaseSync } from "node:sqlite";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Env } from "../src/env";
import type { Identity, IndexEntry, Space, StateDocument } from "../shared/types";
import { createTeamSpace, defaultSpaceSearch } from "../shared/spaces";
import { sha256Hex } from "../src/auth/jwt";
import { invalidateManifest } from "../src/manifests";
import { invalidateSpace } from "../src/spaces";

vi.mock("cloudflare:workers", () => ({
  DurableObject: class {
    ctx: unknown;
    env: unknown;
    constructor(ctx: unknown, env: unknown) {
      this.ctx = ctx;
      this.env = env;
    }
  },
}));

const { TokenStore } = await import("../src/durable/tokens");
const { default: worker } = await import("../src/index");

class MemoryBucket {
  readonly store = new Map<string, { bytes: Uint8Array; contentType: string }>();

  async put(
    key: string,
    value: Uint8Array | string,
    options?: { httpMetadata?: { contentType?: string } },
  ) {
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

function createSqliteTokenStore(env: Env) {
  const db = new DatabaseSync(":memory:");
  const sql = {
    exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]) {
      const stmt = db.prepare(query);
      const trimmed = query.trim().toUpperCase();
      if (trimmed.startsWith("SELECT") || trimmed.startsWith("PRAGMA")) {
        return { toArray: () => stmt.all(...(bindings as never[])) as T[] };
      }
      stmt.run(...(bindings as never[]));
      return { toArray: () => [] as T[] };
    },
  };
  return new TokenStore(
    {
      storage: { sql },
      blockConcurrencyWhile: (fn: () => Promise<void>) => {
        void fn();
      },
    } as unknown as DurableObjectState,
    env,
  );
}

interface FakeComment {
  id: string;
  file: string;
  anchor: string;
  body: string;
  authorEmail: string;
  authorName: string;
  createdAt: string;
  resolvedAt: string | null;
  resolvedBy: string | null;
}

function createFakeState() {
  let doc: StateDocument = { value: null, version: 0, updatedAt: null, updatedBy: null };
  const comments: FakeComment[] = [];

  function mergePatch(target: unknown, patch: unknown): unknown {
    if (!patch || typeof patch !== "object" || Array.isArray(patch)) return patch;
    const base =
      target && typeof target === "object" && !Array.isArray(target)
        ? { ...(target as Record<string, unknown>) }
        : {};
    for (const [k, v] of Object.entries(patch as Record<string, unknown>)) {
      if (v === null) delete base[k];
      else base[k] = mergePatch(base[k], v);
    }
    return base;
  }

  return {
    async get() {
      return doc;
    },
    async put(input: { json: string; actor: string; ifMatch?: number | null }) {
      if (input.ifMatch !== null && input.ifMatch !== undefined && input.ifMatch !== doc.version) {
        return { ok: false as const, reason: "conflict" as const, doc };
      }
      doc = {
        value: JSON.parse(input.json),
        version: doc.version + 1,
        updatedAt: new Date().toISOString(),
        updatedBy: input.actor,
      };
      return { ok: true as const, doc };
    },
    async patch(input: { json: string; actor: string; ifMatch?: number | null }) {
      if (input.ifMatch !== null && input.ifMatch !== undefined && input.ifMatch !== doc.version) {
        return { ok: false as const, reason: "conflict" as const, doc };
      }
      doc = {
        value: mergePatch(doc.value, JSON.parse(input.json)),
        version: doc.version + 1,
        updatedAt: new Date().toISOString(),
        updatedBy: input.actor,
      };
      return { ok: true as const, doc };
    },
    async reset(actor: string) {
      doc = { value: null, version: doc.version + 1, updatedAt: new Date().toISOString(), updatedBy: actor };
      return doc;
    },
    async onExternalMarkdownUpdate() {},
    async listComments() {
      return [...comments];
    },
    async addComment(input: {
      id: string;
      file: string;
      anchor: string;
      body: string;
      authorEmail: string;
      authorName: string;
    }) {
      const record: FakeComment = {
        ...input,
        createdAt: new Date().toISOString(),
        resolvedAt: null,
        resolvedBy: null,
      };
      comments.push(record);
      return record;
    },
    async setCommentResolved(id: string, resolved: boolean, actor: string) {
      const found = comments.find((c) => c.id === id);
      if (!found) return null;
      found.resolvedAt = resolved ? new Date().toISOString() : null;
      found.resolvedBy = resolved ? actor : null;
      return found;
    },
  };
}

const ADMIN_A: Identity = { sub: "u1", email: "alice@1984.vc", name: "Alice", roles: {} };
const ADMIN_B: Identity = { sub: "u2", email: "bob@1984.vc", name: "Bob", roles: {} };
const MEMBER: Identity = { sub: "u3", email: "guest@partner.com", name: "Guest", roles: {} };

const TEAM_SPACE: Space = createTeamSpace({
  id: "1984",
  name: "1984 Team",
  access: { public: false, members: true, emails: [], roles: [] },
  allowPublic: true,
  search: defaultSpaceSearch(false),
  createdBy: "alice@1984.vc",
  now: "2026-12-14T00:00:00.000Z",
});

function makeHarness() {
  const bucket = new MemoryBucket();
  const spacesMap = new Map<string, Space>([[TEAM_SPACE.id, TEAM_SPACE]]);
  const indexMap = new Map<string, IndexEntry>();
  const states = new Map<string, ReturnType<typeof createFakeState>>();
  void bucket.put(`spaces/${TEAM_SPACE.id}/space.json`, JSON.stringify(TEAM_SPACE));

  let store!: InstanceType<typeof TokenStore>;
  const env = {
    ENVIRONMENT: "production",
    AUTH_MODE: "google",
    ADMIN_EMAILS: "*@1984.vc",
    PUBLIC_ORIGIN: "https://stache.example.com",
    STACHE_BUCKET_NAME: "stache",
    STACHE_BUCKET: bucket,
    TOKENS: {
      idFromName: () => "tokens",
      get: () => store,
    },
    REGISTRY: {
      idFromName: () => "registry",
      get: () => ({
        list: async () => [...indexMap.values()],
        listSpaces: async () => [...spacesMap.values()],
        refresh: async () => undefined,
        upsert: async (entry: IndexEntry) => {
          indexMap.set(entry.name, entry);
        },
        remove: async (name: string) => {
          indexMap.delete(name);
        },
        upsertSpace: async (space: Space) => {
          spacesMap.set(space.id, space);
        },
        removeSpace: async (id: string) => {
          spacesMap.delete(id);
        },
      }),
    },
    STASH_STATE: {
      idFromName: (name: string) => name,
      get: (id: string) => {
        let s = states.get(id);
        if (!s) {
          s = createFakeState();
          states.set(id, s);
        }
        return s;
      },
    },
  } as unknown as Env;

  store = createSqliteTokenStore(env);
  return { env, store, bucket };
}

async function mintPat(store: InstanceType<typeof TokenStore>, identity: Identity, suffix: string) {
  const token = `stache_${suffix.padEnd(32, "a")}`;
  store.create({
    id: await sha256Hex(token),
    name: suffix,
    prefix: token.slice(0, 13),
    email: identity.email,
    sub: identity.sub,
    roles: identity.roles,
  });
  return token;
}

async function mintScopedMcpToken(
  store: InstanceType<typeof TokenStore>,
  identity: Identity,
  scope: string,
  suffix: string,
) {
  const token = `stache_mcp_${suffix.padEnd(32, "b")}`;
  store.create({
    id: await sha256Hex(token),
    name: `MCP ${suffix}`,
    prefix: token.slice(0, 17),
    email: identity.email,
    sub: identity.sub,
    roles: identity.roles,
    scope,
    audience: "https://stache.example.com/mcp",
  });
  return token;
}

const dummyCtx = {} as ExecutionContext;

async function mcpRpc(
  env: Env,
  token: string,
  method: string,
  params?: Record<string, unknown>,
  id: number | null = 1,
) {
  const body: Record<string, unknown> = { jsonrpc: "2.0", method };
  if (id !== null) body.id = id;
  if (params !== undefined) body.params = params;
  const res = await worker.fetch(
    new Request("https://stache.example.com/mcp", {
      method: "POST",
      headers: {
        authorization: `Bearer ${token}`,
        "content-type": "application/json",
      },
      body: JSON.stringify(body),
    }),
    env,
    dummyCtx,
  );
  return res;
}

async function callTool(
  env: Env,
  token: string,
  name: string,
  args: Record<string, unknown> = {},
): Promise<{ isError: boolean; data: Record<string, unknown> }> {
  const res = await mcpRpc(env, token, "tools/call", { name, arguments: args });
  expect(res.status).toBe(200);
  const rpc = (await res.json()) as {
    result: { isError?: boolean; content: { type: string; text: string }[] };
  };
  return {
    isError: Boolean(rpc.result.isError),
    data: JSON.parse(rpc.result.content[0]!.text) as Record<string, unknown>,
  };
}

describe("Remote MCP endpoint (/mcp)", () => {
  let env: Env;
  let store: InstanceType<typeof TokenStore>;
  let aliceToken: string;
  let bobToken: string;
  let memberToken: string;
  let readOnlyToken: string;

  beforeEach(async () => {
    invalidateSpace("1984");
    ({ env, store } = makeHarness());
    aliceToken = await mintPat(store, ADMIN_A, "alice");
    bobToken = await mintPat(store, ADMIN_B, "bob");
    memberToken = await mintPat(store, MEMBER, "member");
    readOnlyToken = await mintScopedMcpToken(store, ADMIN_A, "stache:read", "readonly");
  });

  it("handles CORS preflight, 401 WWW-Authenticate discovery, and stateless method rules", async () => {
    const preflight = await worker.fetch(
      new Request("https://stache.example.com/mcp", { method: "OPTIONS" }),
      env,
      dummyCtx,
    );
    expect(preflight.status).toBe(204);
    expect(preflight.headers.get("access-control-allow-origin")).toBe("*");

    const unauthPost = await worker.fetch(
      new Request("https://stache.example.com/mcp", {
        method: "POST",
        body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize" }),
      }),
      env,
      dummyCtx,
    );
    expect(unauthPost.status).toBe(401);
    expect(unauthPost.headers.get("www-authenticate")).toContain(
      "/.well-known/oauth-protected-resource/mcp",
    );

    const unauthGet = await worker.fetch(
      new Request("https://stache.example.com/mcp", { method: "GET" }),
      env,
      dummyCtx,
    );
    expect(unauthGet.status).toBe(401);

    const authGet = await worker.fetch(
      new Request("https://stache.example.com/mcp", {
        method: "GET",
        headers: { authorization: `Bearer ${aliceToken}` },
      }),
      env,
      dummyCtx,
    );
    expect(authGet.status).toBe(405);
  });

  it("negotiates initialize, notifications/initialized, tools/list and resources", async () => {
    const initRes = await mcpRpc(env, aliceToken, "initialize", {
      protocolVersion: "2025-06-18",
      clientInfo: { name: "test", version: "1.0" },
    });
    expect(initRes.status).toBe(200);
    const init = (await initRes.json()) as { result: { protocolVersion: string; serverInfo: { name: string } } };
    expect(init.result.protocolVersion).toBe("2025-06-18");
    expect(init.result.serverInfo.name).toBe("stache");

    const notif = await mcpRpc(env, aliceToken, "notifications/initialized", {}, null);
    expect(notif.status).toBe(202);

    const listRes = await mcpRpc(env, aliceToken, "tools/list");
    const toolsBody = (await listRes.json()) as { result: { tools: { name: string }[] } };
    const names = toolsBody.result.tools.map((t) => t.name);
    expect(names).toContain("publish_stache");
    expect(names).toContain("update_stache");
    expect(names).toContain("get_stache");
    expect(names).toContain("read_file");
    expect(names).toContain("search_staches");
    expect(names).toContain("get_state");
    expect(names).toContain("patch_state");

    const guideRes = await mcpRpc(env, aliceToken, "resources/read", { uri: "stache://guide" });
    const guide = (await guideRes.json()) as { result: { contents: { text: string }[] } };
    expect(guide.result.contents[0]!.text).toContain("https://stache.example.com/mcp");
  });

  it("supports one-shot publish_stache, provenance, read_file, update_stache with ifMatch, versions, state, comments and delete", async () => {
    // 1. One-shot publish markdown + HTML + binary asset with provenance
    const pub = await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "q4-memo",
      exact: true,
      title: "Q4 Memo",
      folder: "board/q4",
      provenance: { agent: "claude-code", sourceUrl: "https://github.com/1984vc/1984-stache/issues/11" },
      files: [
        { path: "memo.md", content: "# Q4 Memo\n\nRevenue up 2x.\n" },
        { path: "assets/chart.png", content: btoa("fake-png-bytes"), encoding: "base64", contentType: "image/png" },
      ],
    });
    expect(pub.isError).toBe(false);
    expect(pub.data.name).toBe("q4-memo");
    expect(pub.data.space).toBe("1984");
    expect(pub.data.folder).toBe("board/q4");
    expect(pub.data.url).toBe("https://stache.example.com/s/q4-memo/");
    expect(pub.data.provenance).toEqual({
      agent: "claude-code",
      sourceUrl: "https://github.com/1984vc/1984-stache/issues/11",
    });
    // Markdown auto-rendered sibling memo.html
    const publishedFiles = (pub.data.files as { path: string }[]).map((f) => f.path);
    expect(publishedFiles).toContain("memo.md");
    expect(publishedFiles).toContain("memo.html");
    expect(publishedFiles).toContain("assets/chart.png");
    const firstBuildId = String(pub.data.buildId);

    // 2. list_staches and get_stache
    const listed = await callTool(env, aliceToken, "list_staches", { space: "1984" });
    expect(listed.isError).toBe(false);
    expect((listed.data.staches as { name: string }[]).map((s) => s.name)).toContain("q4-memo");

    // 3. read_file (text + binary fallback) and stache:// resource read
    const readMd = await callTool(env, aliceToken, "read_file", { name: "q4-memo" });
    expect(readMd.isError).toBe(false);
    expect(readMd.data.path).toBe("memo.md");
    expect(readMd.data.content).toContain("Revenue up 2x.");

    const readBin = await callTool(env, aliceToken, "read_file", {
      name: "q4-memo",
      path: "assets/chart.png",
    });
    expect(readBin.isError).toBe(false);
    expect(readBin.data.binary).toBe(true);
    expect(readBin.data.content).toBeUndefined();

    const resRead = await mcpRpc(env, aliceToken, "resources/read", {
      uri: "stache://q4-memo/memo.md",
    });
    const resBody = (await resRead.json()) as { result: { contents: { text: string }[] } };
    expect(resBody.result.contents[0]!.text).toContain("Revenue up 2x.");

    // 4. update_stache with stale ifMatch fails with conflict
    const staleUpdate = await callTool(env, aliceToken, "update_stache", {
      name: "q4-memo",
      ifMatch: "wrong-build-id",
      files: [{ path: "memo.md", content: "# Stale\n" }],
    });
    expect(staleUpdate.isError).toBe(true);
    expect(staleUpdate.data.error).toBe("conflict");

    // 5. update_stache with matching ifMatch overwrites and creates a version snapshot
    const updated = await callTool(env, aliceToken, "update_stache", {
      name: "q4-memo",
      ifMatch: firstBuildId,
      title: "Q4 Memo (Final)",
      files: [{ path: "memo.md", content: "# Q4 Memo\n\nRevenue up 3x.\n" }],
    });
    expect(updated.isError).toBe(false);
    expect(updated.data.title).toBe("Q4 Memo (Final)");
    expect(updated.data.versionId).toBeTruthy();

    // 6. list_versions + restore_version
    const versions = await callTool(env, aliceToken, "list_versions", { name: "q4-memo" });
    expect(versions.isError).toBe(false);
    const versionList = versions.data.versions as { id: string }[];
    expect(versionList.length).toBe(1);

    const restored = await callTool(env, aliceToken, "restore_version", {
      name: "q4-memo",
      versionId: versionList[0]!.id,
    });
    expect(restored.isError).toBe(false);
    const afterRestore = await callTool(env, aliceToken, "read_file", { name: "q4-memo" });
    expect(afterRestore.data.content).toContain("Revenue up 2x.");

    // 7. State get/patch/conflict/reset
    const p1 = await callTool(env, aliceToken, "patch_state", {
      name: "q4-memo",
      patch: { votes: 1, status: "draft" },
    });
    expect(p1.isError).toBe(false);
    expect(p1.data.version).toBe(1);
    expect(p1.data.value).toEqual({ votes: 1, status: "draft" });

    const pConflict = await callTool(env, aliceToken, "patch_state", {
      name: "q4-memo",
      patch: { votes: 2 },
      ifMatch: 99,
    });
    expect(pConflict.isError).toBe(true);
    expect(pConflict.data.error).toBe("conflict");

    const stateGet = await callTool(env, aliceToken, "get_state", { name: "q4-memo" });
    expect(stateGet.data.value).toEqual({ votes: 1, status: "draft" });

    // 8. Comments: member can read & add & resolve comments
    const added = await callTool(env, memberToken, "add_comment", {
      name: "q4-memo",
      file: "memo.md",
      body: "Double-check the ARR figure.",
    });
    expect(added.isError).toBe(false);
    const commentId = (added.data.comment as { id: string }).id;

    const metaWithComments = await callTool(env, aliceToken, "get_stache", {
      name: "q4-memo",
      includeComments: true,
    });
    expect(metaWithComments.data.openComments).toBe(1);

    const resolved = await callTool(env, aliceToken, "resolve_comment", {
      name: "q4-memo",
      id: commentId,
      resolved: true,
    });
    expect(resolved.isError).toBe(false);

    // 9. Delete stache
    const deleted = await callTool(env, aliceToken, "delete_stache", { name: "q4-memo" });
    expect(deleted.isError).toBe(false);
    expect(deleted.data.deleted).toBe(true);
    invalidateManifest("q4-memo");
  });

  it("enforces stache:read scope, non-admin boundaries, and personal space isolation", async () => {
    // Alice publishes one team stache and one personal stache
    const teamPub = await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "shared-doc",
      exact: true,
      title: "Shared",
      files: [{ path: "doc.md", content: "# Shared\n" }],
    });
    expect(teamPub.isError).toBe(false);

    const personalPub = await callTool(env, aliceToken, "publish_stache", {
      space: "me",
      name: "alice-secret",
      exact: true,
      title: "Alice Secret",
      files: [{ path: "secret.md", content: "# Secret\n" }],
    });
    expect(personalPub.isError).toBe(false);

    // Read-only OAuth token can read, but cannot write/publish/comment/patch state
    expect((await callTool(env, readOnlyToken, "list_staches")).isError).toBe(false);
    expect((await callTool(env, readOnlyToken, "read_file", { name: "shared-doc" })).isError).toBe(false);

    for (const [tool, args] of [
      ["publish_stache", { title: "Nope", files: [{ path: "a.md", content: "hi" }] }],
      ["update_stache", { name: "shared-doc", title: "Nope" }],
      ["delete_stache", { name: "shared-doc" }],
      ["patch_state", { name: "shared-doc", patch: { a: 1 } }],
      ["add_comment", { name: "shared-doc", body: "nope" }],
    ] as const) {
      const res = await callTool(env, readOnlyToken, tool, args as Record<string, unknown>);
      expect(res.isError).toBe(true);
      expect(res.data.error).toBe("insufficient_scope");
    }

    // Non-admin member can read team stache, cannot publish/update/delete/search
    expect((await callTool(env, memberToken, "get_stache", { name: "shared-doc" })).isError).toBe(false);
    for (const [tool, args] of [
      ["publish_stache", { space: "1984", title: "Nope", files: [{ path: "a.md", content: "hi" }] }],
      ["update_stache", { name: "shared-doc", title: "Nope" }],
      ["delete_stache", { name: "shared-doc" }],
      ["search_staches", { query: "shared" }],
    ] as const) {
      const res = await callTool(env, memberToken, tool, args as Record<string, unknown>);
      expect(res.isError).toBe(true);
      expect(res.data.error).toBe("forbidden");
    }

    // Personal space isolation: another admin (Bob) cannot read, update, comment on, or delete Alice's personal stache
    for (const [tool, args] of [
      ["get_stache", { name: "alice-secret" }],
      ["read_file", { name: "alice-secret" }],
      ["update_stache", { name: "alice-secret", title: "Hijacked" }],
      ["delete_stache", { name: "alice-secret" }],
      ["add_comment", { name: "alice-secret", body: "peeking" }],
    ] as const) {
      const res = await callTool(env, bobToken, tool, args as Record<string, unknown>);
      expect(res.isError).toBe(true);
      expect(res.data.error).toBe("forbidden");
    }

    invalidateManifest("shared-doc");
    invalidateManifest("alice-secret");
  });
});
