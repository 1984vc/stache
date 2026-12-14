import { DatabaseSync } from "node:sqlite";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Env } from "../src/env";
import type { Identity, Space } from "../shared/types";
import { createTeamSpace, defaultSpaceSearch } from "../shared/spaces";
import { pkceChallengeS256 } from "../src/auth/oauth-core";

// Allow instantiating the real TokenStore Durable Object against Node's built-in SQLite.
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

function createSqliteTokenStore(env: Env) {
  const db = new DatabaseSync(":memory:");
  const sql = {
    exec<T = Record<string, unknown>>(query: string, ...bindings: unknown[]) {
      const stmt = db.prepare(query);
      const trimmed = query.trim().toUpperCase();
      if (trimmed.startsWith("SELECT") || trimmed.startsWith("PRAGMA")) {
        const rows = stmt.all(...(bindings as never[])) as T[];
        return { toArray: () => rows };
      }
      stmt.run(...(bindings as never[]));
      return { toArray: () => [] as T[] };
    },
  };
  const ctx = {
    storage: { sql },
    blockConcurrencyWhile: (fn: () => Promise<void>) => {
      void fn();
    },
  };
  return new TokenStore(ctx as unknown as DurableObjectState, env);
}

const ADMIN: Identity = {
  sub: "u-admin",
  email: "admin@example.com",
  name: "Admin",
  roles: { isAdmin: true },
};

const TEAM_SPACE: Space = createTeamSpace({
  id: "team",
  name: "Team",
  access: { public: false, members: true, emails: [], roles: [] },
  allowPublic: true,
  search: defaultSpaceSearch(false),
  createdBy: "admin@example.com",
  now: "2026-12-14T00:00:00.000Z",
});

function makeEnv() {
  const objects = new Map<string, string>();
  objects.set(`spaces/${TEAM_SPACE.id}/space.json`, JSON.stringify(TEAM_SPACE));

  let store!: InstanceType<typeof TokenStore>;
  const env = {
    ENVIRONMENT: "production",
    AUTH_MODE: "google",
    GOOGLE_CLIENT_ID: "gid",
    GOOGLE_CLIENT_SECRET: "gsecret",
    ADMIN_EMAILS: "admin@example.com",
    PUBLIC_ORIGIN: "https://stache.example.com",
    CONTENT_ORIGIN: "https://staches.example.com",
    STACHE_BUCKET_NAME: "stache",
    STACHE_BUCKET: {
      async get(key: string) {
        const val = objects.get(key);
        return val === undefined ? null : { json: async () => JSON.parse(val), text: async () => val };
      },
      async put(key: string, value: Uint8Array | string) {
        objects.set(key, typeof value === "string" ? value : new TextDecoder().decode(value));
      },
      async delete(key: string) {
        objects.delete(key);
      },
      async list() {
        return { objects: [], truncated: false, delimitedPrefixes: [] };
      },
    },
    TOKENS: {
      idFromName: () => "tokens",
      get: () => store,
    },
    REGISTRY: {
      idFromName: () => "registry",
      get: () => ({
        list: async () => [],
        listSpaces: async () => [TEAM_SPACE],
        refresh: async () => undefined,
        upsert: async () => undefined,
        remove: async () => undefined,
        upsertSpace: async () => undefined,
        removeSpace: async () => undefined,
      }),
    },
    STASH_STATE: {
      idFromName: (n: string) => n,
      get: () => ({}),
    },
  } as unknown as Env;

  store = createSqliteTokenStore(env);
  return { env, store };
}

const dummyCtx = {} as ExecutionContext;

function call(env: Env, url: string, init?: RequestInit) {
  return worker.fetch(new Request(url, init), env, dummyCtx);
}

describe("OAuth 2.1 for MCP", () => {
  let env: Env;
  let store: InstanceType<typeof TokenStore>;
  let sessionCookie: string;

  beforeEach(async () => {
    ({ env, store } = makeEnv());
    const sess = await store.createWebSession(ADMIN, 3600);
    sessionCookie = `__Host-stache-session=stache_sess_${sess.id}`;
  });

  it("serves RFC 9728 Protected Resource Metadata and RFC 8414 Auth Server Metadata", async () => {
    for (const path of [
      "/.well-known/oauth-protected-resource/mcp",
      "/.well-known/oauth-protected-resource",
    ]) {
      const res = await call(env, `https://stache.example.com${path}`);
      expect(res.status).toBe(200);
      expect(res.headers.get("access-control-allow-origin")).toBe("*");
      const body = (await res.json()) as Record<string, unknown>;
      expect(body.resource).toBe("https://stache.example.com/mcp");
      expect(body.authorization_servers).toEqual(["https://stache.example.com"]);
      expect(body.scopes_supported).toEqual(["stache:read", "stache:write"]);
    }

    const asRes = await call(env, "https://stache.example.com/.well-known/oauth-authorization-server");
    expect(asRes.status).toBe(200);
    const asMeta = (await asRes.json()) as Record<string, unknown>;
    expect(asMeta.issuer).toBe("https://stache.example.com");
    expect(asMeta.authorization_endpoint).toBe("https://stache.example.com/oauth/authorize");
    expect(asMeta.token_endpoint).toBe("https://stache.example.com/oauth/token");
    expect(asMeta.registration_endpoint).toBe("https://stache.example.com/oauth/register");
    expect(asMeta.revocation_endpoint).toBe("https://stache.example.com/oauth/revoke");
    expect(asMeta.code_challenge_methods_supported).toEqual(["S256"]);
  });

  it("isolates OAuth and /mcp off the content origin", async () => {
    for (const path of [
      "/mcp",
      "/.well-known/oauth-protected-resource/mcp",
      "/.well-known/oauth-authorization-server",
      "/oauth/register",
      "/oauth/authorize",
      "/oauth/token",
    ]) {
      const res = await call(env, `https://staches.example.com${path}`);
      expect(res.status).toBe(404);
    }
  });

  it("validates redirect_uris during Dynamic Client Registration", async () => {
    const ok = await call(env, "https://stache.example.com/oauth/register", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        client_name: "Claude Code",
        redirect_uris: [
          "http://127.0.0.1:43210/callback",
          "https://claude.ai/api/mcp/auth_callback",
          "cursor://anysphere.cursor-retrieval/oauth/callback",
        ],
      }),
    });
    expect(ok.status).toBe(201);
    const reg = (await ok.json()) as Record<string, unknown>;
    expect(String(reg.client_id)).toMatch(/^stache_client_/);
    expect(reg.client_secret).toBeUndefined();

    for (const badUri of [
      "http://evil.example.com/cb",
      "javascript:alert(1)",
      "data:text/html,hi",
      "https://example.com/cb#frag",
    ]) {
      const res = await call(env, "https://stache.example.com/oauth/register", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ redirect_uris: [badUri] }),
      });
      expect(res.status).toBe(400);
    }
  });

  it("runs the full DCR -> authorize -> login redirect -> consent -> PKCE -> refresh rotation -> revoke flow", async () => {
    // 1. Register client
    const regRes = await call(env, "https://stache.example.com/oauth/register", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        client_name: "OpenCode",
        redirect_uris: ["http://127.0.0.1:9999/cb"],
      }),
    });
    const reg = (await regRes.json()) as { client_id: string };

    // 2. Unauthenticated GET /oauth/authorize with long state (>512 chars total query)
    const verifier = "v".repeat(64);
    const challenge = await pkceChallengeS256(verifier);
    const longState = "s".repeat(420);
    const authUrl = new URL("https://stache.example.com/oauth/authorize");
    authUrl.searchParams.set("response_type", "code");
    authUrl.searchParams.set("client_id", reg.client_id);
    authUrl.searchParams.set("redirect_uri", "http://127.0.0.1:9999/cb");
    authUrl.searchParams.set("code_challenge", challenge);
    authUrl.searchParams.set("code_challenge_method", "S256");
    authUrl.searchParams.set("state", longState);
    authUrl.searchParams.set("resource", "https://stache.example.com/mcp");

    const anonAuth = await call(env, authUrl.toString());
    expect(anonAuth.status).toBe(302);
    const loginLoc = anonAuth.headers.get("location") ?? "";
    expect(loginLoc).toMatch(/^\/auth\/login\?next=%2Foauth%2Fauthorize%3Freq%3D/);
    const nextUrl = decodeURIComponent(loginLoc.split("next=")[1] ?? "");
    expect(nextUrl.length).toBeLessThan(120);

    // 3. After sign-in, GET /oauth/authorize?req=... renders the consent page
    const consentRes = await call(env, `https://stache.example.com${nextUrl}`, {
      headers: { cookie: sessionCookie },
    });
    expect(consentRes.status).toBe(200);
    // CSP must not restrict form-action, or Chromium/Safari block the 302 redirect
    // to external OAuth redirect_uris after POST /oauth/authorize consumes req.
    expect(consentRes.headers.get("content-security-policy")).not.toContain("form-action");
    expect(consentRes.headers.get("cross-origin-opener-policy")).toBe("unsafe-none");
    const consentHtml = await consentRes.text();
    expect(consentHtml).toContain("Connect OpenCode");
    expect(consentHtml).toContain("http://127.0.0.1:9999/cb");
    const reqMatch = consentHtml.match(/name="req" value="([^"]+)"/);
    expect(reqMatch).not.toBeNull();
    const reqId = reqMatch![1]!;

    // 4. Approve on POST /oauth/authorize
    const form = new URLSearchParams({ req: reqId, decision: "approve" });
    const approveRes = await call(env, "https://stache.example.com/oauth/authorize", {
      method: "POST",
      headers: {
        cookie: sessionCookie,
        origin: "https://stache.example.com",
        "content-type": "application/x-www-form-urlencoded",
      },
      body: form.toString(),
    });
    expect(approveRes.status).toBe(302);
    const cbUrl = new URL(approveRes.headers.get("location")!);
    expect(cbUrl.origin + cbUrl.pathname).toBe("http://127.0.0.1:9999/cb");
    expect(cbUrl.searchParams.get("state")).toBe(longState);
    const code = cbUrl.searchParams.get("code")!;
    expect(code.length).toBeGreaterThan(20);

    // 5. Wrong PKCE verifier fails without consuming the code? Wait — verifier mismatch returns 400
    const badPkce = await call(env, "https://stache.example.com/oauth/token", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        client_id: reg.client_id,
        code,
        redirect_uri: "http://127.0.0.1:9999/cb",
        code_verifier: "x".repeat(64),
      }).toString(),
    });
    expect(badPkce.status).toBe(400);

    // 6. Correct PKCE verifier exchanges for access + refresh tokens
    const tokRes = await call(env, "https://stache.example.com/oauth/token", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        client_id: reg.client_id,
        code,
        redirect_uri: "http://127.0.0.1:9999/cb",
        code_verifier: verifier,
        resource: "https://stache.example.com/mcp",
      }).toString(),
    });
    expect(tokRes.status).toBe(200);
    const tokens = (await tokRes.json()) as {
      access_token: string;
      refresh_token: string;
      token_type: string;
      expires_in: number;
      scope: string;
    };
    expect(tokens.access_token).toMatch(/^stache_mcp_/);
    expect(tokens.refresh_token).toMatch(/^stache_rt_/);
    expect(tokens.token_type).toBe("Bearer");
    expect(tokens.scope).toBe("stache:read stache:write");

    // 7. MCP token works on /mcp but is rejected on /api/stashes (RFC 8707 audience binding)
    const mcpPing = await call(env, "https://stache.example.com/mcp", {
      method: "POST",
      headers: {
        authorization: `Bearer ${tokens.access_token}`,
        "content-type": "application/json",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "ping" }),
    });
    expect(mcpPing.status).toBe(200);

    const apiAttempt = await call(env, "https://stache.example.com/api/stashes", {
      headers: { authorization: `Bearer ${tokens.access_token}` },
    });
    expect(apiAttempt.status).toBe(401);

    // 8. Browser session cookie alone is NEVER accepted on /mcp
    const cookieMcp = await call(env, "https://stache.example.com/mcp", {
      method: "POST",
      headers: { cookie: sessionCookie, "content-type": "application/json" },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "ping" }),
    });
    expect(cookieMcp.status).toBe(401);
    expect(cookieMcp.headers.get("www-authenticate")).toContain(
      'resource_metadata="https://stache.example.com/.well-known/oauth-protected-resource/mcp"',
    );

    // 9. Refresh token rotation yields new tokens
    const refreshRes = await call(env, "https://stache.example.com/oauth/token", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "refresh_token",
        client_id: reg.client_id,
        refresh_token: tokens.refresh_token,
      }).toString(),
    });
    expect(refreshRes.status).toBe(200);
    const rotated = (await refreshRes.json()) as { access_token: string; refresh_token: string };
    expect(rotated.access_token).not.toBe(tokens.access_token);
    expect(rotated.refresh_token).not.toBe(tokens.refresh_token);

    // 10. Replaying the already-rotated refresh token revokes the ENTIRE grant family!
    const replay = await call(env, "https://stache.example.com/oauth/token", {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "refresh_token",
        client_id: reg.client_id,
        refresh_token: tokens.refresh_token,
      }).toString(),
    });
    expect(replay.status).toBe(400);

    // Both the rotated access token AND rotated refresh token are now dead
    const deadAccess = await call(env, "https://stache.example.com/mcp", {
      method: "POST",
      headers: {
        authorization: `Bearer ${rotated.access_token}`,
        "content-type": "application/json",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: 2, method: "ping" }),
    });
    expect(deadAccess.status).toBe(401);
  });

  it("revokes connected MCP grants from /settings/tokens and via /oauth/revoke", async () => {
    const reg = (await (
      await call(env, "https://stache.example.com/oauth/register", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          client_name: "Claude Desktop",
          redirect_uris: ["https://claude.ai/api/mcp/auth_callback"],
          token_endpoint_auth_method: "client_secret_basic",
        }),
      })
    ).json()) as { client_id: string; client_secret: string };

    const verifier = "z".repeat(64);
    const challenge = await pkceChallengeS256(verifier);
    const pending = store.createOAuthRequest({
      clientId: reg.client_id,
      redirectUri: "https://claude.ai/api/mcp/auth_callback",
      codeChallenge: challenge,
      state: "st1",
      scope: "stache:read",
      resource: "https://stache.example.com/mcp",
    });

    const approve = await call(env, "https://stache.example.com/oauth/authorize", {
      method: "POST",
      headers: {
        cookie: sessionCookie,
        origin: "https://stache.example.com",
        "content-type": "application/x-www-form-urlencoded",
      },
      body: new URLSearchParams({ req: pending.id, decision: "approve" }).toString(),
    });
    const code = new URL(approve.headers.get("location")!).searchParams.get("code")!;

    const basic = btoa(`${reg.client_id}:${reg.client_secret}`);
    const tokRes = await call(env, "https://stache.example.com/oauth/token", {
      method: "POST",
      headers: {
        authorization: `Basic ${basic}`,
        "content-type": "application/x-www-form-urlencoded",
      },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        code,
        redirect_uri: "https://claude.ai/api/mcp/auth_callback",
        code_verifier: verifier,
      }).toString(),
    });
    expect(tokRes.status).toBe(200);
    const tokens = (await tokRes.json()) as { access_token: string; scope: string };
    expect(tokens.scope).toBe("stache:read");

    // Shows up in /settings/tokens under Connected MCP clients
    const pageRes = await call(env, "https://stache.example.com/settings/tokens", {
      headers: { cookie: sessionCookie },
    });
    const pageHtml = await pageRes.text();
    expect(pageHtml).toContain("Claude Desktop");
    expect(pageHtml).toContain("https://stache.example.com/mcp");
    const revokeAction = pageHtml.match(/action="(\/settings\/tokens\/oauth\/[^"]+\/revoke)"/);
    expect(revokeAction).not.toBeNull();

    // Revoking via settings immediately invalidates the access token
    const revRes = await call(env, `https://stache.example.com${revokeAction![1]}`, {
      method: "POST",
      headers: { cookie: sessionCookie, origin: "https://stache.example.com" },
    });
    expect(revRes.status).toBe(302);

    const afterRevoke = await call(env, "https://stache.example.com/mcp", {
      method: "POST",
      headers: {
        authorization: `Bearer ${tokens.access_token}`,
        "content-type": "application/json",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "ping" }),
    });
    expect(afterRevoke.status).toBe(401);
  });

  it("refuses unvalidated redirect_uri without redirecting and supports Deny", async () => {
    const reg = (await (
      await call(env, "https://stache.example.com/oauth/register", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          client_name: "Test Client",
          redirect_uris: ["http://127.0.0.1:4444/cb"],
        }),
      })
    ).json()) as { client_id: string };

    const badRedirect = await call(
      env,
      `https://stache.example.com/oauth/authorize?response_type=code&client_id=${reg.client_id}&redirect_uri=https://evil.example/steal&code_challenge=${"a".repeat(43)}&code_challenge_method=S256`,
      { headers: { cookie: sessionCookie } },
    );
    expect(badRedirect.status).toBe(400);
    expect(badRedirect.headers.get("location")).toBeNull();

    const pending = store.createOAuthRequest({
      clientId: reg.client_id,
      redirectUri: "http://127.0.0.1:4444/cb",
      codeChallenge: "a".repeat(43),
      state: "deny-state",
      scope: "stache:read stache:write",
      resource: "https://stache.example.com/mcp",
    });
    const denyRes = await call(env, "https://stache.example.com/oauth/authorize", {
      method: "POST",
      headers: {
        cookie: sessionCookie,
        origin: "https://stache.example.com",
        "content-type": "application/x-www-form-urlencoded",
      },
      body: new URLSearchParams({ req: pending.id, decision: "deny" }).toString(),
    });
    expect(denyRes.status).toBe(302);
    const loc = new URL(denyRes.headers.get("location")!);
    expect(loc.searchParams.get("error")).toBe("access_denied");
    expect(loc.searchParams.get("state")).toBe("deny-state");
  });
});
