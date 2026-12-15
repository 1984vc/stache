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
  readonly store = new Map<
    string,
    {
      bytes: Uint8Array;
      contentType: string;
      etag: string;
      customMetadata?: Record<string, string>;
      uploaded: Date;
    }
  >();
  private etagCounter = 0;

  async put(
    key: string,
    value: Uint8Array | string,
    options?: {
      httpMetadata?: { contentType?: string };
      customMetadata?: Record<string, string>;
      onlyIf?: { etagMatches?: string };
    },
  ) {
    const expectedEtag = options?.onlyIf?.etagMatches;
    if (expectedEtag !== undefined) {
      const existing = this.store.get(key);
      if (!existing || existing.etag !== expectedEtag) return null;
    }
    const bytes = typeof value === "string" ? new TextEncoder().encode(value) : value;
    this.etagCounter += 1;
    const etag = `etag-${this.etagCounter}`;
    this.store.set(key, {
      bytes,
      contentType: options?.httpMetadata?.contentType ?? "application/octet-stream",
      etag,
      customMetadata: options?.customMetadata,
      uploaded: new Date(),
    });
    return { key, etag };
  }

  private view(found: {
    bytes: Uint8Array;
    contentType: string;
    etag: string;
    customMetadata?: Record<string, string>;
    uploaded: Date;
  }) {
    return {
      size: found.bytes.byteLength,
      etag: found.etag,
      uploaded: found.uploaded,
      httpMetadata: { contentType: found.contentType },
      customMetadata: found.customMetadata,
    };
  }

  async get(key: string) {
    const found = this.store.get(key);
    if (!found) return null;
    const meta = this.view(found);
    return {
      key,
      ...meta,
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

  async head(key: string) {
    const found = this.store.get(key);
    if (!found) return null;
    return { key, ...this.view(found) };
  }

  async delete(key: string) {
    this.store.delete(key);
  }

  async list(options: {
    prefix: string;
    delimiter?: string;
    cursor?: string;
    include?: string[];
  }) {
    const { prefix, delimiter } = options;
    const keys = [...this.store.keys()].filter((key) => key.startsWith(prefix)).sort();
    const objects: {
      key: string;
      size: number;
      etag: string;
      uploaded: Date;
      httpMetadata: { contentType: string };
      customMetadata?: Record<string, string>;
    }[] = [];
    const delimited = new Set<string>();
    for (const key of keys) {
      const found = this.store.get(key)!;
      if (delimiter) {
        const rest = key.slice(prefix.length);
        const at = rest.indexOf(delimiter);
        if (at >= 0) {
          delimited.add(prefix + rest.slice(0, at + delimiter.length));
          continue;
        }
      }
      objects.push({ key, ...this.view(found) });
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
  let bucket: MemoryBucket;
  let aliceToken: string;
  let bobToken: string;
  let memberToken: string;
  let readOnlyToken: string;

  beforeEach(async () => {
    invalidateSpace("1984");
    ({ env, store, bucket } = makeHarness());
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
    expect(names).toContain("glob_files");
    expect(names).toContain("grep_files");
    expect(names).toContain("edit_file");
    expect(names).toContain("write_file");
    expect(names).toContain("query_csv");
    expect(names).toContain("edit_csv");
    expect(names).toContain("search_staches");
    expect(names).toContain("get_state");
    expect(names).toContain("patch_state");
    expect(names).toContain("ls");
    expect(names).toContain("stat");
    expect(names).toContain("mkdir");
    expect(names).toContain("mv");
    expect(names).toContain("cp");
    expect(names).toContain("rm");
    expect(names).toContain("share_directory");
    expect(names).toContain("list_shares");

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
      ["edit_file", { name: "shared-doc", path: "doc.md", oldString: "Shared", newString: "Nope" }],
      ["write_file", { name: "shared-doc", path: "extra.txt", content: "nope" }],
      ["edit_csv", { name: "shared-doc", path: "rows.csv", append: [["a"]] }],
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
      ["edit_file", { name: "shared-doc", path: "doc.md", oldString: "Shared", newString: "Nope" }],
      ["write_file", { name: "shared-doc", path: "extra.txt", content: "nope" }],
      ["edit_csv", { name: "shared-doc", path: "rows.csv", append: [["a"]] }],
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

  it("supports glob_files, grep_files, read_file slicing, edit_file and write_file", async () => {
    const published = await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "brain-notes",
      exact: true,
      title: "Brain notes",
      folder: "brain/notes",
      files: [
        {
          path: "docs/plan.md",
          content: "# Plan\n\nline one\nline two needs updating\nline three\n",
        },
        { path: "docs/archive/old.md", content: "# Old\n\nstale mention of line two\n" },
        {
          path: "data/rows.csv",
          content: 'id,title,status,notes\n1,"Fix, bug",open,"line one\nline two"\n2,Ship,done,\n',
        },
        { path: "notes.txt", content: "alpha alpha find me\n" },
        { path: "raw.html", content: "<!doctype html><html><body>hello</body></html>" },
        {
          path: "assets/chart.png",
          content: btoa("fake-png-bytes"),
          encoding: "base64",
          contentType: "image/png",
        },
      ],
    });
    expect(published.isError).toBe(false);
    expect((published.data.files as { path: string }[]).map((file) => file.path)).toContain(
      "docs/plan.html",
    );
    const startBuildId = String(published.data.buildId);

    await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "elsewhere",
      exact: true,
      title: "Elsewhere",
      folder: "misc",
      files: [{ path: "x.md", content: "# X\n" }],
    });

    // glob_files: cached listing, basename matching, generated HTML excluded.
    const globMd = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      pattern: "**/*.md",
    });
    expect(globMd.isError).toBe(false);
    const mdPaths = (globMd.data.matches as { stash: string; path: string }[]).map(
      (match) => `${match.stash}:${match.path}`,
    );
    expect(mdPaths).toContain("brain-notes:docs/plan.md");
    expect(mdPaths).toContain("brain-notes:docs/archive/old.md");
    expect(mdPaths).toContain("elsewhere:x.md");
    const globHtml = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      pattern: "**/*.html",
    });
    const htmlPaths = (globHtml.data.matches as { stash: string; path: string }[]).map(
      (match) => `${match.stash}:${match.path}`,
    );
    expect(htmlPaths).toContain("brain-notes:raw.html");
    expect(htmlPaths).not.toContain("brain-notes:docs/plan.html");

    const globCsv = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      pattern: "*.csv",
    });
    expect((globCsv.data.matches as { path: string }[])[0]?.path).toBe("data/rows.csv");
    expect(globCsv.data.matches).toHaveLength(1);

    const globFolder = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      folder: "brain/notes",
      pattern: "**/*",
    });
    expect((globFolder.data.matches as { stash: string }[]).every((m) => m.stash === "brain-notes")).toBe(
      true,
    );
    const globMisc = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      folder: "misc",
      pattern: "**/*",
    });
    expect((globMisc.data.matches as { stash: string }[]).map((m) => m.stash)).toEqual(["elsewhere"]);
    const globTruncated = await callTool(env, aliceToken, "glob_files", {
      space: "1984",
      pattern: "**/*",
      limit: 1,
    });
    expect(globTruncated.data.truncated).toBe(true);
    expect((globTruncated.data.matches as unknown[]).length).toBe(1);

    // grep_files: direct R2 scan, skips generated HTML and binaries.
    const grep = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      stash: "brain-notes",
      pattern: "needs updating",
    });
    expect(grep.isError).toBe(false);
    const grepMatches = grep.data.matches as {
      stash: string;
      path: string;
      line: number;
      column: number;
      text: string;
    }[];
    expect(grepMatches).toHaveLength(1);
    expect(grepMatches[0]).toMatchObject({
      stash: "brain-notes",
      path: "docs/plan.md",
      line: 4,
      column: 10,
      text: "line two needs updating",
    });
    expect(grep.data.truncated).toBe(false);

    const grepCase = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      stash: "brain-notes",
      pattern: "LINE TWO",
      literal: true,
      ignoreCase: true,
    });
    expect((grepCase.data.matches as { path: string }[]).map((m) => m.path).sort()).toEqual([
      "data/rows.csv",
      "docs/archive/old.md",
      "docs/plan.md",
    ]);
    const grepInclude = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      stash: "brain-notes",
      pattern: "line two",
      include: "notes/**",
    });
    expect(grepInclude.data.matches).toHaveLength(0);
    const grepLimit = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      stash: "brain-notes",
      pattern: "line",
      limit: 1,
    });
    expect(grepLimit.data.truncated).toBe(true);
    expect(grepLimit.data.matchLimitHit).toBe(true);
    const grepBadRegex = await callTool(env, aliceToken, "grep_files", { pattern: "(" });
    expect(grepBadRegex.data.error).toBe("bad_request");
    const badGlob = await callTool(env, aliceToken, "glob_files", { space: "1984", pattern: "[z-a]" });
    expect(badGlob.isError).toBe(true);
    expect(badGlob.data.error).toBe("bad_request");
    const badInclude = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      pattern: "line",
      include: "[z-a]",
    });
    expect(badInclude.isError).toBe(true);
    expect(badInclude.data.error).toBe("bad_request");
    const grepTrailing = await callTool(env, aliceToken, "grep_files", {
      space: "1984",
      stash: "brain-notes",
      pattern: "^$",
      include: "notes.txt",
    });
    expect(grepTrailing.isError).toBe(false);
    expect(grepTrailing.data.matches).toHaveLength(0);

    // Read scope can use glob/grep; personal space stays private to its owner.
    expect((await callTool(env, readOnlyToken, "glob_files", { space: "1984", pattern: "**/*" })).isError).toBe(
      false,
    );
    expect((await callTool(env, readOnlyToken, "grep_files", { space: "1984", pattern: "Plan" })).isError).toBe(
      false,
    );
    const alicePersonal = await callTool(env, aliceToken, "publish_stache", {
      space: "me",
      name: "alice-brain",
      exact: true,
      title: "Alice brain",
      files: [{ path: "secret.md", content: "personal secret token\n" }],
    });
    expect(alicePersonal.isError).toBe(false);
    const bobGlob = await callTool(env, bobToken, "glob_files", { pattern: "**/*" });
    expect(
      (bobGlob.data.matches as { stash: string }[]).some((match) => match.stash === "alice-brain"),
    ).toBe(false);
    const bobGrep = await callTool(env, bobToken, "grep_files", { pattern: "personal secret" });
    expect(bobGrep.data.matches).toHaveLength(0);
    const bobGlobStash = await callTool(env, bobToken, "glob_files", {
      stash: "alice-brain",
      pattern: "**/*",
    });
    expect(bobGlobStash.isError).toBe(true);
    expect(bobGlobStash.data.error).toBe("not_found");

    // read_file with 1-based offset/limit line slicing.
    const slice = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      offset: 4,
      limit: 2,
    });
    expect(slice.isError).toBe(false);
    expect(slice.data.content).toBe("line two needs updating\nline three");
    expect(slice.data.startLine).toBe(4);
    expect(slice.data.endLine).toBe(5);
    expect(slice.data.hasMore).toBe(false);
    expect(slice.data.totalLines).toBe(5);
    const firstSlice = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      offset: 1,
      limit: 2,
    });
    expect(firstSlice.data.content).toBe("# Plan\n");
    expect(firstSlice.data.hasMore).toBe(true);
    const badOffset = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      offset: 0,
    });
    expect(badOffset.data.error).toBe("bad_request");

    // edit_file: CAS, exact-match failures, unique replacement, version snapshot, markdown re-render.
    const staleEdit = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      oldString: "line three",
      newString: "line three updated",
      ifMatch: "wrong-build",
    });
    expect(staleEdit.isError).toBe(true);
    expect(staleEdit.data.error).toBe("conflict");
    expect(staleEdit.data.buildId).toBe(startBuildId);

    const ambiguous = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      oldString: "line",
      newString: "row",
    });
    expect(ambiguous.isError).toBe(true);
    expect(ambiguous.data.error).toBe("ambiguous_match");

    const missing = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      oldString: "does not exist",
      newString: "x",
    });
    expect(missing.isError).toBe(true);
    expect(missing.data.error).toBe("no_match");

    const edited = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "docs/plan.md",
      oldString: "line three",
      newString: "line three updated",
      ifMatch: startBuildId,
    });
    expect(edited.isError).toBe(false);
    expect(edited.data.replacements).toBe(1);
    expect(edited.data.versionId).toBeTruthy();
    expect(edited.data.buildId).not.toBe(startBuildId);
    const afterEdit = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "docs/plan.md",
    });
    expect(afterEdit.data.content).toContain("line three updated");
    const generated = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "docs/plan.html",
    });
    expect(generated.data.content).toContain("line three updated");

    const replacedAll = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "notes.txt",
      oldString: "alpha",
      newString: "beta",
      replaceAll: true,
    });
    expect(replacedAll.isError).toBe(false);
    expect(replacedAll.data.replacements).toBe(2);
    const sequenced = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "notes.txt",
      edits: [
        { oldString: "beta beta", newString: "gamma" },
        { oldString: "find me", newString: "found" },
      ],
    });
    expect(sequenced.isError).toBe(false);
    expect(sequenced.data.replacements).toBe(2);
    const appended = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "notes.txt",
      prepend: "top\n",
      append: "bottom\n",
    });
    expect(appended.isError).toBe(false);
    expect((await callTool(env, aliceToken, "read_file", { name: "brain-notes", path: "notes.txt" })).data.content).toBe(
      "top\ngamma found\nbottom\n",
    );
    const versionsBeforeNoop = await callTool(env, aliceToken, "list_versions", { name: "brain-notes" });
    const noopEdit = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "notes.txt",
      oldString: "top",
      newString: "top",
    });
    expect(noopEdit.isError).toBe(false);
    expect(noopEdit.data.unchanged).toBe(true);
    expect(noopEdit.data.versionId).toBeNull();
    expect(noopEdit.data.buildId).toBe(appended.data.buildId);
    const versionsAfterNoop = await callTool(env, aliceToken, "list_versions", { name: "brain-notes" });
    expect((versionsAfterNoop.data.versions as unknown[]).length).toBe(
      (versionsBeforeNoop.data.versions as unknown[]).length,
    );

    // CRLF files keep their line endings in read_file slices and edit_file.
    const crlfWrite = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "crlf.txt",
      content: "line one\r\nline two\r\nline three\r\n",
    });
    expect(crlfWrite.isError).toBe(false);
    const crlfSlice = await callTool(env, aliceToken, "read_file", {
      name: "brain-notes",
      path: "crlf.txt",
      offset: 2,
      limit: 2,
    });
    expect(crlfSlice.isError).toBe(false);
    expect(crlfSlice.data.content).toBe("line two\r\nline three");
    const crlfEdit = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "crlf.txt",
      oldString: String(crlfSlice.data.content),
      newString: "line two\r\nLINE THREE",
    });
    expect(crlfEdit.isError).toBe(false);
    expect(
      (await callTool(env, aliceToken, "read_file", { name: "brain-notes", path: "crlf.txt" })).data.content,
    ).toBe("line one\r\nline two\r\nLINE THREE\r\n");
    expect(
      (await callTool(env, aliceToken, "edit_file", {
        name: "brain-notes",
        path: "assets/chart.png",
        oldString: "a",
        newString: "b",
      })).data.error,
    ).toBe("bad_request");
    const editGenerated = await callTool(env, aliceToken, "edit_file", {
      name: "brain-notes",
      path: "docs/plan.html",
      oldString: "Plan",
      newString: "Nope",
    });
    expect(editGenerated.data.error).toBe("bad_request");
    expect(editGenerated.data.message).toContain("docs/plan.md");

    // write_file: create new markdown + generated html, overwrite with version, CAS, guards.
    const created = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "memory/todo.md",
      content: "# Todo\n\n- item\n",
    });
    expect(created.isError).toBe(false);
    expect(created.data.created).toBe(true);
    expect(created.data.versionId).toBeNull();
    expect((await callTool(env, aliceToken, "read_file", { name: "brain-notes", path: "memory/todo.md" })).data.content).toBe(
      "# Todo\n\n- item\n",
    );
    expect((await callTool(env, aliceToken, "read_file", { name: "brain-notes", path: "memory/todo.html" })).isError).toBe(
      false,
    );
    const overwritten = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "notes.txt",
      content: "replaced\n",
      ifMatch: String(created.data.buildId),
    });
    expect(overwritten.isError).toBe(false);
    expect(overwritten.data.created).toBe(false);
    expect(overwritten.data.versionId).toBeTruthy();
    const staleWrite = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "notes.txt",
      content: "stale\n",
      ifMatch: startBuildId,
    });
    expect(staleWrite.data.error).toBe("conflict");
    expect(
      (await callTool(env, aliceToken, "write_file", {
        name: "brain-notes",
        path: "docs/plan.html",
        content: "<html></html>",
      })).data.error,
    ).toBe("bad_request");
    expect(
      (await callTool(env, aliceToken, "write_file", {
        name: "brain-notes",
        path: "empty.txt",
        content: "",
      })).data.error,
    ).toBe("bad_request");
    const tooLargeWrite = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "huge.txt",
      content: "x".repeat(10 * 1024 * 1024 + 1),
    });
    expect(tooLargeWrite.isError).toBe(true);
    expect(tooLargeWrite.data.error).toBe("too_large");
    const noopWrite = await callTool(env, aliceToken, "write_file", {
      name: "brain-notes",
      path: "notes.txt",
      content: "replaced\n",
    });
    expect(noopWrite.isError).toBe(false);
    expect(noopWrite.data.unchanged).toBe(true);
    expect(noopWrite.data.versionId).toBeNull();
    expect(noopWrite.data.buildId).toBe(overwritten.data.buildId);

    const versions = await callTool(env, aliceToken, "list_versions", { name: "brain-notes" });
    expect(versions.isError).toBe(false);
    expect((versions.data.versions as unknown[]).length).toBeGreaterThanOrEqual(1);

    for (const name of ["brain-notes", "elsewhere", "alice-brain"]) invalidateManifest(name);
  });

  it("supports query_csv and edit_csv with CAS, RFC 4180 preservation and permissions", async () => {
    const csvContent =
      'id,title,status,notes\n1,"Fix, bug",open,"line one\nline two"\n2,Ship,done,\n';
    const published = await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "brain-csv",
      exact: true,
      title: "Brain CSV",
      files: [{ path: "data/tasks.csv", content: csvContent }],
    });
    expect(published.isError).toBe(false);
    const startBuildId = String(published.data.buildId);

    const initial = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      limit: 10,
    });
    expect(initial.isError).toBe(false);
    expect(initial.data.columns).toEqual(["id", "title", "status", "notes"]);
    expect(initial.data.totalRows).toBe(2);
    expect(initial.data.rowNumbers).toEqual([1, 2]);
    expect((initial.data.rows as Record<string, string>[])[0]).toEqual({
      id: "1",
      title: "Fix, bug",
      status: "open",
      notes: "line one\nline two",
    });

    const page = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      offset: 1,
      limit: 1,
    });
    expect((page.data.rows as Record<string, string>[])[0]?.id).toBe("2");
    expect(page.data.rowNumbers).toEqual([2]);
    expect(page.data.hasMore).toBe(false);

    const filtered = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      columns: ["id", "title"],
      filters: [{ column: "status", equals: "OPEN" }],
    });
    expect(filtered.data.selectedColumns).toEqual(["id", "title"]);
    expect(filtered.data.rows).toEqual([{ id: "1", title: "Fix, bug" }]);
    expect(filtered.data.rowNumbers).toEqual([1]);

    const emptyNotes = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      filters: [{ column: "notes", empty: true }],
    });
    expect((emptyNotes.data.rows as Record<string, string>[]).map((row) => row.id)).toEqual(["2"]);
    expect(
      (await callTool(env, aliceToken, "query_csv", {
        name: "brain-csv",
        path: "data/tasks.csv",
        columns: ["missing"],
      })).data.error,
    ).toBe("bad_request");

    // Read-only tokens and non-admin members can query.
    expect(
      (await callTool(env, readOnlyToken, "query_csv", {
        name: "brain-csv",
        path: "data/tasks.csv",
        limit: 1,
      })).isError,
    ).toBe(false);
    expect(
      (await callTool(env, memberToken, "query_csv", {
        name: "brain-csv",
        path: "data/tasks.csv",
        limit: 1,
      })).isError,
    ).toBe(false);

    const edited = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      ifMatch: startBuildId,
      addColumns: [{ name: "priority", defaultValue: "medium" }],
      updates: [{ row: 1, values: { status: "done" } }],
      upsert: {
        key: "id",
        rows: [
          { id: "2", status: "shipped" },
          { id: "3", title: "New task", status: "open", priority: "high" },
        ],
      },
      append: [{ id: 4, title: "Appended", status: "open", notes: "x", priority: "low" }],
    });
    expect(edited.isError).toBe(false);
    expect(edited.data.columns).toEqual(["id", "title", "status", "notes", "priority"]);
    expect(edited.data.rowCount).toBe(4);
    expect(edited.data.changes).toEqual({
      addedColumns: 1,
      updated: 1,
      deleted: 0,
      upserted: 1,
      inserted: 1,
      appended: 1,
    });
    expect(edited.data.versionId).toBeTruthy();

    const after = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      limit: 10,
    });
    expect(after.data.rowNumbers).toEqual([1, 2, 3, 4]);
    expect(after.data.rows).toEqual([
      { id: "1", title: "Fix, bug", status: "done", notes: "line one\nline two", priority: "medium" },
      { id: "2", title: "Ship", status: "shipped", notes: "", priority: "medium" },
      { id: "3", title: "New task", status: "open", notes: "", priority: "high" },
      { id: "4", title: "Appended", status: "open", notes: "x", priority: "low" },
    ]);
    const raw = await callTool(env, aliceToken, "read_file", {
      name: "brain-csv",
      path: "data/tasks.csv",
    });
    expect(raw.data.content).toBe(
      'id,title,status,notes,priority\n' +
        '1,"Fix, bug",done,"line one\nline two",medium\n' +
        "2,Ship,shipped,,medium\n" +
        "3,New task,open,,high\n" +
        "4,Appended,open,x,low\n",
    );

    const deleted = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      deleteRows: [4],
    });
    expect(deleted.isError).toBe(false);
    expect(deleted.data.rowCount).toBe(3);
    expect((deleted.data.changes as { deleted: number }).deleted).toBe(1);
    const csvVersionsBeforeNoop = await callTool(env, aliceToken, "list_versions", { name: "brain-csv" });
    const noopCsv = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      updates: [{ row: 1, values: { status: "done" } }],
    });
    expect(noopCsv.isError).toBe(false);
    expect(noopCsv.data.unchanged).toBe(true);
    expect(noopCsv.data.versionId).toBeNull();
    expect(noopCsv.data.buildId).toBe(deleted.data.buildId);
    const csvVersionsAfterNoop = await callTool(env, aliceToken, "list_versions", { name: "brain-csv" });
    expect((csvVersionsAfterNoop.data.versions as unknown[]).length).toBe(
      (csvVersionsBeforeNoop.data.versions as unknown[]).length,
    );

    const staleCsv = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      ifMatch: startBuildId,
      append: [{ id: 9, title: "Stale" }],
    });
    expect(staleCsv.isError).toBe(true);
    expect(staleCsv.data.error).toBe("conflict");

    const invalidEdit = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/tasks.csv",
      append: [{ nope: "x" }],
    });
    expect(invalidEdit.data.error).toBe("bad_request");
    expect(
      (await callTool(env, aliceToken, "query_csv", { name: "brain-csv", path: "data/tasks.csv" }))
        .data.totalRows,
    ).toBe(3);
    expect(
      (await callTool(env, aliceToken, "query_csv", {
        name: "brain-csv",
        path: "data/tasks.csv",
        delimiter: '"',
      })).data.error,
    ).toBe("bad_request");

    await callTool(env, aliceToken, "write_file", {
      name: "brain-csv",
      path: "data/broken.csv",
      content: 'a,b\n1,"unclosed\n',
    });
    const brokenQuery = await callTool(env, aliceToken, "query_csv", {
      name: "brain-csv",
      path: "data/broken.csv",
    });
    expect(brokenQuery.isError).toBe(true);
    expect(brokenQuery.data.error).toBe("bad_request");
    const brokenEdit = await callTool(env, aliceToken, "edit_csv", {
      name: "brain-csv",
      path: "data/broken.csv",
      append: [{ a: "2", b: "x" }],
    });
    expect(brokenEdit.isError).toBe(true);
    expect(brokenEdit.data.error).toBe("bad_request");

    // Personal CSV stays private even from another admin.
    await callTool(env, aliceToken, "publish_stache", {
      space: "me",
      name: "alice-csv",
      exact: true,
      title: "Alice CSV",
      files: [{ path: "data/secret.csv", content: "a,b\n1,2\n" }],
    });
    const bobQuery = await callTool(env, bobToken, "query_csv", {
      name: "alice-csv",
      path: "data/secret.csv",
    });
    expect(bobQuery.isError).toBe(true);
    expect(bobQuery.data.error).toBe("forbidden");

    for (const name of ["brain-csv", "alice-csv"]) invalidateManifest(name);
  });

  it("provides an admin filesystem with directory shares, apps and no nested staches", async () => {
    expect((await callTool(env, aliceToken, "mkdir", { path: "/team/reports/q4" })).isError).toBe(false);
    expect(
      (
        await callTool(env, aliceToken, "write_file", {
          path: "/team/reports/q4/notes.md",
          content: "# Q4\n\nhello\n",
        })
      ).isError,
    ).toBe(false);
    expect(
      (
        await callTool(env, aliceToken, "write_file", {
          path: "/team/reports/q4/q4/deck.txt",
          content: "nested deck\n",
        })
      ).isError,
    ).toBe(false);

    const listed = await callTool(env, aliceToken, "ls", { path: "/team/reports/q4" });
    expect(listed.isError).toBe(false);
    const names = (listed.data.entries as { name: string; type: string }[]).map((entry) => `${entry.type}:${entry.name}`);
    expect(names).toContain("file:notes.md");
    expect(names).toContain("dir:q4");
    expect(names).not.toContain("file:notes.html");

    const read = await callTool(env, aliceToken, "read_file", { path: "/team/reports/q4/notes.md" });
    expect(read.isError).toBe(false);
    expect(read.data.content).toBe("# Q4\n\nhello\n");
    const edited = await callTool(env, aliceToken, "edit_file", {
      path: "/team/reports/q4/notes.md",
      oldString: "hello",
      newString: "hi",
    });
    expect(edited.isError).toBe(false);
    expect(edited.data.replacements).toBe(1);

    const apiList = await worker.fetch(
      new Request("https://stache.example.com/api/fs/list?path=/team/reports", {
        headers: { authorization: `Bearer ${aliceToken}` },
      }),
      env,
      dummyCtx,
    );
    expect(apiList.status).toBe(200);
    const apiBody = (await apiList.json()) as { entries: { name: string }[] };
    expect(apiBody.entries.map((entry) => entry.name)).toContain("q4");
    const anonFs = await worker.fetch(
      new Request("https://stache.example.com/api/fs/list?path=/"),
      env,
      dummyCtx,
    );
    expect(anonFs.status).toBe(401);

    const session = await store.createWebSession(ADMIN_A, 3600);
    const home = await worker.fetch(
      new Request("https://stache.example.com/?path=/team/reports/q4", {
        headers: {
          cookie: `__Host-stache-session=stache_sess_${session.id}`,
          accept: "text/html",
        },
      }),
      env,
      dummyCtx,
    );
    expect(home.status).toBe(200);
    const homeHtml = await home.text();
    expect(homeHtml).toContain("notes.md");
    expect(homeHtml).toContain("Share this directory as a stache");

    const shared = await callTool(env, aliceToken, "share_directory", {
      path: "/team/reports/q4",
      slug: "q4-review",
      title: "Q4 review",
      public: true,
    });
    expect(shared.isError).toBe(false);
    expect(shared.data.created).toBe(true);
    expect((shared.data.share as { slug: string; url: string }).url).toBe("/s/q4-review/");

    const nested = await callTool(env, aliceToken, "share_directory", { path: "/team/reports/q4/q4" });
    expect(nested.isError).toBe(true);
    expect(nested.data.error).toBe("nested_share");

    const publicPage = await worker.fetch(
      new Request("https://stache.example.com/s/q4-review/notes.html"),
      env,
      dummyCtx,
    );
    expect(publicPage.status).toBe(200);
    expect(await publicPage.text()).toContain("hi");
    const nestedFile = await worker.fetch(
      new Request("https://stache.example.com/s/q4-review/q4/deck.txt"),
      env,
      dummyCtx,
    );
    expect(nestedFile.status).toBe(200);
    expect(await nestedFile.text()).toBe("nested deck\n");

    // State works through the share slug.
    expect((await callTool(env, aliceToken, "patch_state", { name: "q4-review", value: { votes: 1 } })).isError).toBe(false);
    const gotState = await callTool(env, aliceToken, "get_state", { name: "q4-review" });
    expect(gotState.isError).toBe(false);
    expect(gotState.data.value).toEqual({ votes: 1 });

    // Move follows the shared directory while the slug stays stable.
    const moved = await callTool(env, aliceToken, "mv", {
      from: "/team/reports/q4",
      to: "/archive/q4",
    });
    expect(moved.isError).toBe(false);
    const movedShare = await callTool(env, aliceToken, "get_share", { path: "/archive/q4" });
    expect(movedShare.isError).toBe(false);
    expect((movedShare.data.share as { slug: string }).slug).toBe("q4-review");
    const afterMove = await worker.fetch(
      new Request("https://stache.example.com/s/q4-review/q4/deck.txt"),
      env,
      dummyCtx,
    );
    expect(afterMove.status).toBe(200);

    // Directory copy/remove semantics; removing a shared directory drops its stache.
    const copied = await callTool(env, aliceToken, "cp", {
      from: "/archive/q4",
      to: "/archive/copy",
      recursive: true,
    });
    expect(copied.isError).toBe(false);
    const rmFailed = await callTool(env, aliceToken, "rm", { path: "/archive/q4" });
    expect(rmFailed.isError).toBe(true);
    expect(rmFailed.data.error).toBe("not_empty");
    const removed = await callTool(env, aliceToken, "rm", {
      path: "/archive/q4",
      recursive: true,
    });
    expect(removed.isError).toBe(false);
    expect((removed.data.shares as string[]).includes("q4-review")).toBe(true);
    const gone = await worker.fetch(
      new Request("https://stache.example.com/s/q4-review/"),
      env,
      dummyCtx,
    );
    expect(gone.status).toBe(404);

    const shares = await callTool(env, aliceToken, "list_shares");
    expect(shares.isError).toBe(false);
    expect(shares.data.shares).toEqual([]);
    invalidateManifest("q4-review");
    invalidateSpace("fs");
  });

  it("rejects stale read-modify-write writes against the fresh manifest", async () => {
    const published = await callTool(env, aliceToken, "publish_stache", {
      space: "1984",
      name: "cas-doc",
      exact: true,
      title: "CAS doc",
      files: [{ path: "a.txt", content: "v1\n" }],
    });
    expect(published.isError).toBe(false);
    const { loadManifest } = await import("../src/manifests");
    const { applyFileChanges } = await import("../src/publish");
    const stale = await loadManifest(env, "cas-doc", { fresh: true });
    expect(stale).not.toBeNull();

    const changed = await callTool(env, aliceToken, "write_file", {
      name: "cas-doc",
      path: "a.txt",
      content: "v2\n",
    });
    expect(changed.isError).toBe(false);
    expect(changed.data.buildId).not.toBe(stale!.buildId);

    const result = await applyFileChanges(env, stale!, "alice@1984.vc", {
      uploads: [{ path: "a.txt", bytes: new TextEncoder().encode("stale overwrite\n"), contentType: "text/plain" }],
      ifMatch: stale!.buildId,
    });
    expect(result.ok).toBe(false);
    if (!result.ok) {
      expect(result.status).toBe(409);
      expect(result.error).toBe("conflict");
      expect(result.buildId).toBe(changed.data.buildId);
    }
    const stored = bucket.store.get("spaces/1984/stashes/cas-doc/files/a.txt");
    expect(new TextDecoder().decode(stored!.bytes)).toBe("v2\n");
    invalidateManifest("cas-doc");
  });
});
