import { DurableObject } from "cloudflare:workers";
import type { Env } from "../env";
import type { Identity } from "../../shared/types";
import { constantTimeEqual, pkceChallengeS256 } from "../auth/oauth-core";

interface TokenRow {
  id: string;
  name: string;
  prefix: string;
  email: string;
  sub: string;
  roles: string;
  created_at: number;
  last_used_at: number | null;
  revoked_at: number | null;
  expires_at: number | null;
  scope: string | null;
  audience: string | null;
  grant_id: string | null;
  [key: string]: SqlStorageValue;
}

interface OAuthClientRow {
  client_id: string;
  client_name: string;
  redirect_uris: string;
  token_endpoint_auth_method: string;
  client_secret_hash: string | null;
  created_at: number;
  last_used_at: number | null;
  [key: string]: SqlStorageValue;
}

interface OAuthRequestRow {
  id: string;
  client_id: string;
  redirect_uri: string;
  code_challenge: string;
  state: string | null;
  scope: string;
  resource: string;
  created_at: number;
  expires_at: number;
  [key: string]: SqlStorageValue;
}

interface OAuthCodeRow {
  code_hash: string;
  client_id: string;
  redirect_uri: string;
  code_challenge: string;
  resource: string;
  scope: string;
  email: string;
  sub: string;
  roles: string;
  created_at: number;
  expires_at: number;
  consumed_at: number | null;
  grant_id: string | null;
  [key: string]: SqlStorageValue;
}

interface OAuthGrantRow {
  id: string;
  client_id: string;
  client_name: string;
  email: string;
  sub: string;
  roles: string;
  scope: string;
  resource: string;
  created_at: number;
  last_used_at: number | null;
  expires_at: number;
  revoked_at: number | null;
  [key: string]: SqlStorageValue;
}

interface OAuthRefreshRow {
  token_hash: string;
  grant_id: string;
  client_id: string;
  created_at: number;
  expires_at: number;
  rotated_at: number | null;
  revoked_at: number | null;
  [key: string]: SqlStorageValue;
}

interface WebSessionRow {
  id_hash: string;
  email: string;
  sub: string;
  name: string | null;
  picture: string | null;
  roles: string;
  created_at: number;
  expires_at: number;
  [key: string]: SqlStorageValue;
}

interface DeviceRow {
  code_hash: string;
  user_code: string;
  name: string;
  ttl_seconds: number;
  created_at: number;
  expires_at: number;
  approved_at: number | null;
  consumed_at: number | null;
  token: string | null;
  token_expires_at: number | null;
  email: string | null;
  sub: string | null;
  roles: string | null;
  [key: string]: SqlStorageValue;
}

export interface TokenIdentity {
  email: string;
  sub: string;
  roles: Record<string, boolean>;
  /** Space-separated OAuth scopes, or null for unrestricted personal tokens. */
  scope?: string | null;
  /** RFC 8707 audience URL for OAuth tokens (e.g. `<origin>/mcp`), or null. */
  audience?: string | null;
  /** OAuth grant id when minted by OAuth 2.1, or null. */
  grantId?: string | null;
}

export interface TokenSummary {
  id: string;
  name: string;
  prefix: string;
  email: string;
  createdAt: string;
  lastUsedAt: string | null;
  expiresAt: string | null;
  revokedAt: string | null;
}

export interface OAuthClientRecord {
  clientId: string;
  clientName: string;
  redirectUris: string[];
  tokenEndpointAuthMethod: "none" | "client_secret_post" | "client_secret_basic";
  createdAt: string;
}

export interface OAuthPendingRequest {
  id: string;
  clientId: string;
  redirectUri: string;
  codeChallenge: string;
  state: string | null;
  scope: string;
  resource: string;
  expiresAt: string;
}

export interface OAuthGrantSummary {
  id: string;
  clientId: string;
  clientName: string;
  email: string;
  scope: string;
  resource: string;
  createdAt: string;
  lastUsedAt: string | null;
  expiresAt: string;
  revokedAt: string | null;
}

export type OAuthTokenExchangeResult =
  | {
      ok: true;
      accessToken: string;
      refreshToken: string;
      expiresIn: number;
      scope: string;
    }
  | {
      ok: false;
      error: "invalid_grant" | "invalid_client" | "invalid_request";
      description: string;
    };

export interface DeviceInfo {
  userCode: string;
  name: string;
  ttlSeconds: number;
  expiresAt: string;
  approved: boolean;
}

export type DeviceApproval =
  | { ok: true; token: string; name: string; expiresAt: string }
  | { ok: false; reason: "unknown" | "expired" | "used" };

export type DevicePoll =
  | { status: "pending" }
  | { status: "approved"; token: string; name: string; expiresAt: string }
  | { status: "expired" };

/** Device codes live for ten minutes; the token they mint lives longer. */
export const DEVICE_CODE_TTL_SECONDS = 600;
export const OAUTH_ACCESS_TTL_SECONDS = 60 * 60;
export const OAUTH_REFRESH_TTL_SECONDS = 30 * 24 * 60 * 60;
export const OAUTH_CODE_TTL_SECONDS = 120;
export const OAUTH_REQUEST_TTL_SECONDS = 600;
const MAX_OAUTH_CLIENTS = 500;
const STALE_OAUTH_CLIENT_MS = 30 * 24 * 60 * 60 * 1000;

const USER_CODE_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

function toSummary(row: TokenRow): TokenSummary {
  return {
    id: row.id,
    name: row.name,
    prefix: row.prefix,
    email: row.email,
    createdAt: new Date(row.created_at).toISOString(),
    lastUsedAt: row.last_used_at ? new Date(row.last_used_at).toISOString() : null,
    expiresAt: row.expires_at ? new Date(row.expires_at).toISOString() : null,
    revokedAt: row.revoked_at ? new Date(row.revoked_at).toISOString() : null,
  };
}

function toGrantSummary(row: OAuthGrantRow): OAuthGrantSummary {
  return {
    id: row.id,
    clientId: row.client_id,
    clientName: row.client_name,
    email: row.email,
    scope: row.scope,
    resource: row.resource,
    createdAt: new Date(row.created_at).toISOString(),
    lastUsedAt: row.last_used_at ? new Date(row.last_used_at).toISOString() : null,
    expiresAt: new Date(row.expires_at).toISOString(),
    revokedAt: row.revoked_at ? new Date(row.revoked_at).toISOString() : null,
  };
}

function toClientRecord(row: OAuthClientRow): OAuthClientRecord {
  let redirectUris: string[] = [];
  try {
    const parsed = JSON.parse(row.redirect_uris) as unknown;
    if (Array.isArray(parsed)) redirectUris = parsed.filter((v): v is string => typeof v === "string");
  } catch {
    redirectUris = [];
  }
  const method =
    row.token_endpoint_auth_method === "client_secret_post" ||
    row.token_endpoint_auth_method === "client_secret_basic"
      ? row.token_endpoint_auth_method
      : "none";
  return {
    clientId: row.client_id,
    clientName: row.client_name,
    redirectUris,
    tokenEndpointAuthMethod: method,
    createdAt: new Date(row.created_at).toISOString(),
  };
}

function base64url(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

async function sha256Hex(value: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value));
  return [...new Uint8Array(digest)].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

export function newToken(): string {
  return `stache_${base64url(crypto.getRandomValues(new Uint8Array(32)))}`;
}

export function newMcpAccessToken(): string {
  return `stache_mcp_${base64url(crypto.getRandomValues(new Uint8Array(32)))}`;
}

export function newOAuthRefreshToken(): string {
  return `stache_rt_${base64url(crypto.getRandomValues(new Uint8Array(32)))}`;
}

export function newUserCode(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(8));
  let code = "";
  for (const byte of bytes) code += USER_CODE_ALPHABET[byte % USER_CODE_ALPHABET.length] ?? "A";
  return `${code.slice(0, 4)}-${code.slice(4)}`;
}

export function normalizeUserCode(value: string): string {
  return value.toUpperCase().replace(/[^A-Z0-9]/g, "").slice(0, 8);
}

/**
 * Personal access tokens and the device-authorization codes that mint them.
 * The worker never stores a token itself, only the SHA-256 of it, so a dump of
 * this object cannot be replayed. A device code is escrowed for at most the
 * ten minutes it takes a terminal to poll it.
 */
export class TokenStore extends DurableObject<Env> {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    ctx.blockConcurrencyWhile(async () => {
      const sql = this.ctx.storage.sql;
      sql.exec(`
        CREATE TABLE IF NOT EXISTS tokens (
          id TEXT PRIMARY KEY,
          name TEXT NOT NULL,
          prefix TEXT NOT NULL,
          email TEXT NOT NULL,
          sub TEXT NOT NULL,
          roles TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          last_used_at INTEGER,
          revoked_at INTEGER
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS tokens_email ON tokens(email);");

      // Older databases predate token expiry and OAuth scope/audience columns.
      const columns = sql
        .exec<{ name: string }>("PRAGMA table_info(tokens)")
        .toArray()
        .map((row) => row.name);
      if (!columns.includes("expires_at")) {
        sql.exec("ALTER TABLE tokens ADD COLUMN expires_at INTEGER");
      }
      if (!columns.includes("scope")) {
        sql.exec("ALTER TABLE tokens ADD COLUMN scope TEXT");
      }
      if (!columns.includes("audience")) {
        sql.exec("ALTER TABLE tokens ADD COLUMN audience TEXT");
      }
      if (!columns.includes("grant_id")) {
        sql.exec("ALTER TABLE tokens ADD COLUMN grant_id TEXT");
      }
      sql.exec("CREATE INDEX IF NOT EXISTS tokens_grant_id ON tokens(grant_id);");

      sql.exec(`
        CREATE TABLE IF NOT EXISTS devices (
          code_hash TEXT PRIMARY KEY,
          user_code TEXT NOT NULL UNIQUE,
          name TEXT NOT NULL,
          ttl_seconds INTEGER NOT NULL,
          created_at INTEGER NOT NULL,
          expires_at INTEGER NOT NULL,
          approved_at INTEGER,
          consumed_at INTEGER,
          token TEXT,
          token_expires_at INTEGER,
          email TEXT,
          sub TEXT,
          roles TEXT
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS devices_user_code ON devices(user_code);");
      sql.exec(`
        CREATE TABLE IF NOT EXISTS meta (
          key TEXT PRIMARY KEY,
          value TEXT NOT NULL
        );
      `);

      // Browser sessions are opaque, server-side and long-lived. The cookie
      // carries a random id; this table stores only its SHA-256, so a dump of
      // the Durable Object cannot be replayed as a session.
      sql.exec(`
        CREATE TABLE IF NOT EXISTS web_sessions (
          id_hash TEXT PRIMARY KEY,
          email TEXT NOT NULL,
          sub TEXT NOT NULL,
          name TEXT,
          picture TEXT,
          roles TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          expires_at INTEGER NOT NULL
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS web_sessions_expiry ON web_sessions(expires_at);");

      // OAuth 2.1 tables for remote MCP clients (DCR, PKCE auth codes, rotating refresh tokens).
      sql.exec(`
        CREATE TABLE IF NOT EXISTS oauth_clients (
          client_id TEXT PRIMARY KEY,
          client_name TEXT NOT NULL,
          redirect_uris TEXT NOT NULL,
          token_endpoint_auth_method TEXT NOT NULL,
          client_secret_hash TEXT,
          created_at INTEGER NOT NULL,
          last_used_at INTEGER
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS oauth_requests (
          id TEXT PRIMARY KEY,
          client_id TEXT NOT NULL,
          redirect_uri TEXT NOT NULL,
          code_challenge TEXT NOT NULL,
          state TEXT,
          scope TEXT NOT NULL,
          resource TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          expires_at INTEGER NOT NULL
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS oauth_requests_expiry ON oauth_requests(expires_at);");
      sql.exec(`
        CREATE TABLE IF NOT EXISTS oauth_codes (
          code_hash TEXT PRIMARY KEY,
          client_id TEXT NOT NULL,
          redirect_uri TEXT NOT NULL,
          code_challenge TEXT NOT NULL,
          resource TEXT NOT NULL,
          scope TEXT NOT NULL,
          email TEXT NOT NULL,
          sub TEXT NOT NULL,
          roles TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          expires_at INTEGER NOT NULL,
          consumed_at INTEGER,
          grant_id TEXT
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS oauth_grants (
          id TEXT PRIMARY KEY,
          client_id TEXT NOT NULL,
          client_name TEXT NOT NULL,
          email TEXT NOT NULL,
          sub TEXT NOT NULL,
          roles TEXT NOT NULL,
          scope TEXT NOT NULL,
          resource TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          last_used_at INTEGER,
          expires_at INTEGER NOT NULL,
          revoked_at INTEGER
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS oauth_grants_email ON oauth_grants(email);");
      sql.exec(`
        CREATE TABLE IF NOT EXISTS oauth_refresh_tokens (
          token_hash TEXT PRIMARY KEY,
          grant_id TEXT NOT NULL,
          client_id TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          expires_at INTEGER NOT NULL,
          rotated_at INTEGER,
          revoked_at INTEGER
        );
      `);
      sql.exec("CREATE INDEX IF NOT EXISTS oauth_refresh_grant ON oauth_refresh_tokens(grant_id);");
    });
  }

  /**
   * Return the HMAC signing key for short-lived stash view grants, generating
   * and persisting one on first use so no manual secret provisioning is needed.
   */
  signingSecret(): string {
    const sql = this.ctx.storage.sql;
    const row = sql
      .exec<{ value: string }>("SELECT value FROM meta WHERE key = 'view_grant_key'")
      .toArray()[0];
    if (row?.value) return row.value;
    const generated = base64url(crypto.getRandomValues(new Uint8Array(32)));
    sql.exec("INSERT INTO meta (key, value) VALUES ('view_grant_key', ?)", generated);
    return generated;
  }

  /** Create a browser session and return the raw id for the cookie. */
  async createWebSession(
    identity: Identity,
    ttlSeconds: number,
  ): Promise<{ id: string; expiresAt: string }> {
    const now = Date.now();
    const expiresAt = now + Math.max(60, Math.floor(ttlSeconds)) * 1000;
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM web_sessions WHERE expires_at <= ?", now);

    const id = base64url(crypto.getRandomValues(new Uint8Array(32)));
    const idHash = await sha256Hex(id);
    sql.exec(
      `INSERT INTO web_sessions (id_hash, email, sub, name, picture, roles, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
      idHash,
      identity.email,
      identity.sub,
      identity.name ?? null,
      identity.picture ?? null,
      JSON.stringify(identity.roles ?? {}),
      now,
      expiresAt,
    );
    return { id, expiresAt: new Date(expiresAt).toISOString() };
  }

  async getWebSession(id: string): Promise<Identity | null> {
    if (!id) return null;
    const idHash = await sha256Hex(id);
    const row = this.ctx.storage.sql
      .exec<WebSessionRow>("SELECT * FROM web_sessions WHERE id_hash = ?", idHash)
      .toArray()[0];
    if (!row) return null;
    if (row.expires_at <= Date.now()) {
      this.ctx.storage.sql.exec("DELETE FROM web_sessions WHERE id_hash = ?", idHash);
      return null;
    }
    let roles: Record<string, boolean> = {};
    try {
      roles = JSON.parse(row.roles) as Record<string, boolean>;
    } catch {
      roles = {};
    }
    return {
      sub: row.sub,
      email: row.email,
      name: row.name ?? undefined,
      picture: row.picture ?? undefined,
      roles,
    };
  }

  async revokeWebSession(id: string): Promise<boolean> {
    if (!id) return false;
    this.ctx.storage.sql.exec(
      "DELETE FROM web_sessions WHERE id_hash = ?",
      await sha256Hex(id),
    );
    return true;
  }

  create(input: {
    id: string;
    name: string;
    prefix: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
    expiresAt?: number | null;
    scope?: string | null;
    audience?: string | null;
    grantId?: string | null;
  }): TokenSummary {
    const now = Date.now();
    this.ctx.storage.sql.exec(
      `INSERT INTO tokens (id, name, prefix, email, sub, roles, created_at, expires_at, scope, audience, grant_id)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      input.id,
      input.name,
      input.prefix,
      input.email,
      input.sub,
      JSON.stringify(input.roles ?? {}),
      now,
      input.expiresAt ?? null,
      input.scope ?? null,
      input.audience ?? null,
      input.grantId ?? null,
    );
    const row = this.ctx.storage.sql
      .exec<TokenRow>("SELECT * FROM tokens WHERE id = ?", input.id)
      .toArray()[0];
    if (!row) throw new Error("token insert failed");
    return toSummary(row);
  }

  verify(id: string): TokenIdentity | null {
    const row = this.ctx.storage.sql
      .exec<TokenRow>("SELECT * FROM tokens WHERE id = ?", id)
      .toArray()[0];
    if (!row || row.revoked_at) return null;

    const now = Date.now();
    if (row.expires_at && row.expires_at <= now) return null;

    if (row.grant_id) {
      const grant = this.ctx.storage.sql
        .exec<OAuthGrantRow>("SELECT * FROM oauth_grants WHERE id = ?", row.grant_id)
        .toArray()[0];
      if (!grant || grant.revoked_at || grant.expires_at <= now) return null;
      if (!grant.last_used_at || now - grant.last_used_at > 5 * 60 * 1000) {
        this.ctx.storage.sql.exec("UPDATE oauth_grants SET last_used_at = ? WHERE id = ?", now, row.grant_id);
      }
    }

    if (!row.last_used_at || now - row.last_used_at > 5 * 60 * 1000) {
      this.ctx.storage.sql.exec("UPDATE tokens SET last_used_at = ? WHERE id = ?", now, id);
    }

    let roles: Record<string, boolean> = {};
    try {
      roles = JSON.parse(row.roles) as Record<string, boolean>;
    } catch {
      roles = {};
    }
    return {
      email: row.email,
      sub: row.sub,
      roles,
      scope: row.scope ?? null,
      audience: row.audience ?? null,
      grantId: row.grant_id ?? null,
    };
  }

  list(email: string): TokenSummary[] {
    return this.ctx.storage.sql
      .exec<TokenRow>(
        "SELECT * FROM tokens WHERE email = ? AND grant_id IS NULL ORDER BY created_at DESC LIMIT 100",
        email,
      )
      .toArray()
      .map(toSummary);
  }

  revoke(id: string, email: string): boolean {
    const row = this.ctx.storage.sql
      .exec<TokenRow>("SELECT * FROM tokens WHERE id = ? AND email = ?", id, email)
      .toArray()[0];
    if (!row) return false;
    if (!row.revoked_at) {
      this.ctx.storage.sql.exec("UPDATE tokens SET revoked_at = ? WHERE id = ?", Date.now(), id);
    }
    return true;
  }

  // ---- Device authorization -------------------------------------------------

  async startDevice(input: { name: string; ttlSeconds: number }): Promise<{
    deviceCode: string;
    userCode: string;
    expiresIn: number;
  }> {
    const now = Date.now();
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM devices WHERE expires_at < ?", now - 60 * 60 * 1000);

    for (let attempt = 0; attempt < 5; attempt += 1) {
      const userCode = newUserCode();
      const deviceCode = base64url(crypto.getRandomValues(new Uint8Array(32)));
      const codeHash = await sha256Hex(deviceCode);
      try {
        sql.exec(
          `INSERT INTO devices (code_hash, user_code, name, ttl_seconds, created_at, expires_at)
           VALUES (?, ?, ?, ?, ?, ?)`,
          codeHash,
          normalizeUserCode(userCode),
          input.name,
          input.ttlSeconds,
          now,
          now + DEVICE_CODE_TTL_SECONDS * 1000,
        );
        return { deviceCode, userCode, expiresIn: DEVICE_CODE_TTL_SECONDS };
      } catch {
        // A user-code collision (or a repeated hash) is vanishingly unlikely;
        // just draw again.
      }
    }
    throw new Error("could not allocate a device code");
  }

  deviceFor(userCode: string): DeviceInfo | null {
    const row = this.ctx.storage.sql
      .exec<DeviceRow>("SELECT * FROM devices WHERE user_code = ?", normalizeUserCode(userCode))
      .toArray()[0];
    if (!row) return null;
    return {
      userCode: row.user_code,
      name: row.name,
      ttlSeconds: row.ttl_seconds,
      expiresAt: new Date(row.expires_at).toISOString(),
      approved: Boolean(row.approved_at),
    };
  }

  /** Turn a pending device code into a token. Returns the plaintext once. */
  async approveDevice(input: {
    userCode: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
  }): Promise<DeviceApproval> {
    const sql = this.ctx.storage.sql;
    const row = sql
      .exec<DeviceRow>("SELECT * FROM devices WHERE user_code = ?", normalizeUserCode(input.userCode))
      .toArray()[0];
    if (!row) return { ok: false, reason: "unknown" };
    if (row.expires_at <= Date.now()) return { ok: false, reason: "expired" };
    if (row.approved_at) return { ok: false, reason: "used" };

    const token = newToken();
    const id = await sha256Hex(token);
    const now = Date.now();
    const expiresAt = now + row.ttl_seconds * 1000;

    this.create({
      id,
      name: row.name,
      prefix: token.slice(0, 13),
      email: input.email,
      sub: input.sub,
      roles: input.roles,
      expiresAt,
    });

    sql.exec(
      `UPDATE devices
          SET approved_at = ?, token = ?, token_expires_at = ?, email = ?, sub = ?, roles = ?
        WHERE code_hash = ?`,
      now,
      token,
      expiresAt,
      input.email,
      input.sub,
      JSON.stringify(input.roles ?? {}),
      row.code_hash,
    );

    return {
      ok: true,
      token,
      name: row.name,
      expiresAt: new Date(expiresAt).toISOString(),
    };
  }

  async pollDevice(deviceCode: string): Promise<DevicePoll> {
    const sql = this.ctx.storage.sql;
    const codeHash = await sha256Hex(deviceCode);
    const row = sql
      .exec<DeviceRow>("SELECT * FROM devices WHERE code_hash = ?", codeHash)
      .toArray()[0];
    if (!row) return { status: "expired" };
    if (!row.approved_at) {
      if (row.expires_at <= Date.now()) return { status: "expired" };
      return { status: "pending" };
    }
    // Approved but the token was already collected: the code is spent.
    if (!row.token) return { status: "expired" };

    // Hand the token over exactly once.
    sql.exec("UPDATE devices SET token = NULL, consumed_at = ? WHERE code_hash = ?", Date.now(), codeHash);
    return {
      status: "approved",
      token: row.token,
      name: row.name,
      expiresAt: new Date(row.token_expires_at ?? Date.now()).toISOString(),
    };
  }

  // ---- OAuth 2.1 (MCP clients) ----------------------------------------------

  private revokeGrantFamily(grantId: string, now: number): void {
    const sql = this.ctx.storage.sql;
    sql.exec(
      "UPDATE oauth_grants SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?",
      now,
      grantId,
    );
    sql.exec(
      "UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE grant_id = ?",
      now,
      grantId,
    );
    sql.exec(
      "UPDATE tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE grant_id = ?",
      now,
      grantId,
    );
  }

  private async verifyClientAuth(
    client: OAuthClientRow,
    clientSecret: string | null | undefined,
  ): Promise<boolean> {
    if (client.token_endpoint_auth_method === "none") return true;
    if (!client.client_secret_hash || !clientSecret) return false;
    const providedHash = await sha256Hex(clientSecret);
    return constantTimeEqual(client.client_secret_hash, providedHash);
  }

  async registerOAuthClient(input: {
    clientName: string;
    redirectUris: string[];
    tokenEndpointAuthMethod: "none" | "client_secret_post" | "client_secret_basic";
  }): Promise<{ client: OAuthClientRecord; clientSecret?: string }> {
    const now = Date.now();
    const sql = this.ctx.storage.sql;

    // Evict stale clients with no active grants so unauthenticated DCR cannot grow unboundedly.
    sql.exec(
      `DELETE FROM oauth_clients
        WHERE COALESCE(last_used_at, created_at) < ?
          AND client_id NOT IN (
            SELECT DISTINCT client_id FROM oauth_grants WHERE revoked_at IS NULL AND expires_at > ?
          )`,
      now - STALE_OAUTH_CLIENT_MS,
      now,
    );
    const countRow = sql.exec<{ n: number }>("SELECT COUNT(*) AS n FROM oauth_clients").toArray()[0];
    if ((countRow?.n ?? 0) >= MAX_OAUTH_CLIENTS) {
      sql.exec(
        `DELETE FROM oauth_clients
          WHERE client_id IN (
            SELECT client_id FROM oauth_clients
             WHERE client_id NOT IN (
               SELECT DISTINCT client_id FROM oauth_grants WHERE revoked_at IS NULL AND expires_at > ?
             )
             ORDER BY COALESCE(last_used_at, created_at) ASC
             LIMIT ?
          )`,
        now,
        Math.max(1, (countRow?.n ?? 0) - MAX_OAUTH_CLIENTS + 1),
      );
    }

    const clientId = `stache_client_${base64url(crypto.getRandomValues(new Uint8Array(18)))}`;
    let clientSecret: string | undefined;
    let secretHash: string | null = null;
    if (input.tokenEndpointAuthMethod !== "none") {
      clientSecret = `stache_cs_${base64url(crypto.getRandomValues(new Uint8Array(32)))}`;
      secretHash = await sha256Hex(clientSecret);
    }

    sql.exec(
      `INSERT INTO oauth_clients
         (client_id, client_name, redirect_uris, token_endpoint_auth_method, client_secret_hash, created_at)
       VALUES (?, ?, ?, ?, ?, ?)`,
      clientId,
      input.clientName.slice(0, 120) || "MCP client",
      JSON.stringify(input.redirectUris),
      input.tokenEndpointAuthMethod,
      secretHash,
      now,
    );

    const row = sql
      .exec<OAuthClientRow>("SELECT * FROM oauth_clients WHERE client_id = ?", clientId)
      .toArray()[0];
    if (!row) throw new Error("oauth client insert failed");
    return clientSecret ? { client: toClientRecord(row), clientSecret } : { client: toClientRecord(row) };
  }

  getOAuthClient(clientId: string): OAuthClientRecord | null {
    if (!clientId) return null;
    const row = this.ctx.storage.sql
      .exec<OAuthClientRow>("SELECT * FROM oauth_clients WHERE client_id = ?", clientId)
      .toArray()[0];
    return row ? toClientRecord(row) : null;
  }

  createOAuthRequest(input: {
    clientId: string;
    redirectUri: string;
    codeChallenge: string;
    state: string | null;
    scope: string;
    resource: string;
  }): OAuthPendingRequest {
    const now = Date.now();
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM oauth_requests WHERE expires_at <= ?", now);

    const id = base64url(crypto.getRandomValues(new Uint8Array(24)));
    const expiresAt = now + OAUTH_REQUEST_TTL_SECONDS * 1000;
    sql.exec(
      `INSERT INTO oauth_requests
         (id, client_id, redirect_uri, code_challenge, state, scope, resource, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      id,
      input.clientId,
      input.redirectUri,
      input.codeChallenge,
      input.state,
      input.scope,
      input.resource,
      now,
      expiresAt,
    );
    return {
      id,
      clientId: input.clientId,
      redirectUri: input.redirectUri,
      codeChallenge: input.codeChallenge,
      state: input.state,
      scope: input.scope,
      resource: input.resource,
      expiresAt: new Date(expiresAt).toISOString(),
    };
  }

  getOAuthRequest(id: string): OAuthPendingRequest | null {
    if (!id) return null;
    const row = this.ctx.storage.sql
      .exec<OAuthRequestRow>("SELECT * FROM oauth_requests WHERE id = ?", id)
      .toArray()[0];
    if (!row) return null;
    if (row.expires_at <= Date.now()) {
      this.ctx.storage.sql.exec("DELETE FROM oauth_requests WHERE id = ?", id);
      return null;
    }
    return {
      id: row.id,
      clientId: row.client_id,
      redirectUri: row.redirect_uri,
      codeChallenge: row.code_challenge,
      state: row.state,
      scope: row.scope,
      resource: row.resource,
      expiresAt: new Date(row.expires_at).toISOString(),
    };
  }

  consumeOAuthRequest(id: string): OAuthPendingRequest | null {
    const pending = this.getOAuthRequest(id);
    if (!pending) return null;
    this.ctx.storage.sql.exec("DELETE FROM oauth_requests WHERE id = ?", id);
    return pending;
  }

  async createOAuthCode(input: {
    clientId: string;
    redirectUri: string;
    codeChallenge: string;
    resource: string;
    scope: string;
    email: string;
    sub: string;
    roles: Record<string, boolean>;
  }): Promise<string> {
    const now = Date.now();
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM oauth_codes WHERE expires_at < ?", now - 60 * 60 * 1000);

    const code = base64url(crypto.getRandomValues(new Uint8Array(32)));
    const codeHash = await sha256Hex(code);
    sql.exec(
      `INSERT INTO oauth_codes
         (code_hash, client_id, redirect_uri, code_challenge, resource, scope, email, sub, roles, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      codeHash,
      input.clientId,
      input.redirectUri,
      input.codeChallenge,
      input.resource,
      input.scope,
      input.email,
      input.sub,
      JSON.stringify(input.roles ?? {}),
      now,
      now + OAUTH_CODE_TTL_SECONDS * 1000,
    );
    return code;
  }

  async exchangeOAuthCode(input: {
    code: string;
    clientId: string;
    clientSecret?: string | null;
    redirectUri: string;
    codeVerifier: string;
    resource?: string | null;
  }): Promise<OAuthTokenExchangeResult> {
    const now = Date.now();
    const sql = this.ctx.storage.sql;

    const client = sql
      .exec<OAuthClientRow>("SELECT * FROM oauth_clients WHERE client_id = ?", input.clientId)
      .toArray()[0];
    if (!client) {
      return { ok: false, error: "invalid_client", description: "Unknown client_id." };
    }
    if (!(await this.verifyClientAuth(client, input.clientSecret))) {
      return { ok: false, error: "invalid_client", description: "Client authentication failed." };
    }

    const codeHash = await sha256Hex(input.code);
    const row = sql
      .exec<OAuthCodeRow>("SELECT * FROM oauth_codes WHERE code_hash = ?", codeHash)
      .toArray()[0];
    if (!row) {
      return { ok: false, error: "invalid_grant", description: "Authorization code is invalid." };
    }
    if (row.consumed_at) {
      // RFC 6749 §4.1.2: replay of a spent authorization code revokes its grant.
      if (row.grant_id) this.revokeGrantFamily(row.grant_id, now);
      return { ok: false, error: "invalid_grant", description: "Authorization code was already used." };
    }
    if (row.expires_at <= now) {
      return { ok: false, error: "invalid_grant", description: "Authorization code expired." };
    }
    if (row.client_id !== input.clientId) {
      return { ok: false, error: "invalid_grant", description: "client_id does not match the code." };
    }
    if (row.redirect_uri !== input.redirectUri) {
      return { ok: false, error: "invalid_grant", description: "redirect_uri does not match the code." };
    }
    if (input.resource && input.resource !== row.resource) {
      return { ok: false, error: "invalid_grant", description: "resource does not match the code." };
    }

    const derivedChallenge = await pkceChallengeS256(input.codeVerifier);
    if (!constantTimeEqual(derivedChallenge, row.code_challenge)) {
      return { ok: false, error: "invalid_grant", description: "PKCE code_verifier did not match." };
    }

    const grantId = base64url(crypto.getRandomValues(new Uint8Array(18)));
    const accessToken = newMcpAccessToken();
    const accessId = await sha256Hex(accessToken);
    const refreshToken = newOAuthRefreshToken();
    const refreshHash = await sha256Hex(refreshToken);

    const accessExpiresAt = now + OAUTH_ACCESS_TTL_SECONDS * 1000;
    const refreshExpiresAt = now + OAUTH_REFRESH_TTL_SECONDS * 1000;

    sql.exec(
      "UPDATE oauth_codes SET consumed_at = ?, grant_id = ? WHERE code_hash = ?",
      now,
      grantId,
      codeHash,
    );
    sql.exec("UPDATE oauth_clients SET last_used_at = ? WHERE client_id = ?", now, client.client_id);

    sql.exec(
      `INSERT INTO oauth_grants
         (id, client_id, client_name, email, sub, roles, scope, resource, created_at, last_used_at, expires_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      grantId,
      client.client_id,
      client.client_name,
      row.email,
      row.sub,
      row.roles,
      row.scope,
      row.resource,
      now,
      now,
      refreshExpiresAt,
    );

    let roles: Record<string, boolean> = {};
    try {
      roles = JSON.parse(row.roles) as Record<string, boolean>;
    } catch {
      roles = {};
    }

    this.create({
      id: accessId,
      name: `MCP: ${client.client_name}`.slice(0, 80),
      prefix: accessToken.slice(0, 17),
      email: row.email,
      sub: row.sub,
      roles,
      expiresAt: accessExpiresAt,
      scope: row.scope,
      audience: row.resource,
      grantId,
    });

    sql.exec(
      `INSERT INTO oauth_refresh_tokens
         (token_hash, grant_id, client_id, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?)`,
      refreshHash,
      grantId,
      client.client_id,
      now,
      refreshExpiresAt,
    );

    return {
      ok: true,
      accessToken,
      refreshToken,
      expiresIn: OAUTH_ACCESS_TTL_SECONDS,
      scope: row.scope,
    };
  }

  async refreshOAuthToken(input: {
    refreshToken: string;
    clientId: string;
    clientSecret?: string | null;
    resource?: string | null;
  }): Promise<OAuthTokenExchangeResult> {
    const now = Date.now();
    const sql = this.ctx.storage.sql;

    const client = sql
      .exec<OAuthClientRow>("SELECT * FROM oauth_clients WHERE client_id = ?", input.clientId)
      .toArray()[0];
    if (!client) {
      return { ok: false, error: "invalid_client", description: "Unknown client_id." };
    }
    if (!(await this.verifyClientAuth(client, input.clientSecret))) {
      return { ok: false, error: "invalid_client", description: "Client authentication failed." };
    }

    const tokenHash = await sha256Hex(input.refreshToken);
    const refreshRow = sql
      .exec<OAuthRefreshRow>("SELECT * FROM oauth_refresh_tokens WHERE token_hash = ?", tokenHash)
      .toArray()[0];
    if (!refreshRow) {
      return { ok: false, error: "invalid_grant", description: "Refresh token is invalid." };
    }
    if (refreshRow.client_id !== input.clientId) {
      return { ok: false, error: "invalid_grant", description: "client_id does not match the token." };
    }
    if (refreshRow.rotated_at) {
      // OAuth 2.1 refresh token reuse detection: revoke the whole grant family.
      this.revokeGrantFamily(refreshRow.grant_id, now);
      return { ok: false, error: "invalid_grant", description: "Refresh token was already rotated." };
    }
    if (refreshRow.revoked_at || refreshRow.expires_at <= now) {
      return { ok: false, error: "invalid_grant", description: "Refresh token expired or revoked." };
    }

    const grant = sql
      .exec<OAuthGrantRow>("SELECT * FROM oauth_grants WHERE id = ?", refreshRow.grant_id)
      .toArray()[0];
    if (!grant || grant.revoked_at || grant.expires_at <= now) {
      return { ok: false, error: "invalid_grant", description: "Grant expired or revoked." };
    }
    if (input.resource && input.resource !== grant.resource) {
      return { ok: false, error: "invalid_grant", description: "resource does not match the grant." };
    }

    const nextAccess = newMcpAccessToken();
    const nextAccessId = await sha256Hex(nextAccess);
    const nextRefresh = newOAuthRefreshToken();
    const nextRefreshHash = await sha256Hex(nextRefresh);
    const accessExpiresAt = now + OAUTH_ACCESS_TTL_SECONDS * 1000;
    const refreshExpiresAt = now + OAUTH_REFRESH_TTL_SECONDS * 1000;

    sql.exec("UPDATE oauth_refresh_tokens SET rotated_at = ? WHERE token_hash = ?", now, tokenHash);
    sql.exec(
      "UPDATE oauth_grants SET last_used_at = ?, expires_at = ? WHERE id = ?",
      now,
      refreshExpiresAt,
      grant.id,
    );
    sql.exec("UPDATE oauth_clients SET last_used_at = ? WHERE client_id = ?", now, client.client_id);

    let roles: Record<string, boolean> = {};
    try {
      roles = JSON.parse(grant.roles) as Record<string, boolean>;
    } catch {
      roles = {};
    }

    this.create({
      id: nextAccessId,
      name: `MCP: ${grant.client_name}`.slice(0, 80),
      prefix: nextAccess.slice(0, 17),
      email: grant.email,
      sub: grant.sub,
      roles,
      expiresAt: accessExpiresAt,
      scope: grant.scope,
      audience: grant.resource,
      grantId: grant.id,
    });

    sql.exec(
      `INSERT INTO oauth_refresh_tokens
         (token_hash, grant_id, client_id, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?)`,
      nextRefreshHash,
      grant.id,
      client.client_id,
      now,
      refreshExpiresAt,
    );

    return {
      ok: true,
      accessToken: nextAccess,
      refreshToken: nextRefresh,
      expiresIn: OAUTH_ACCESS_TTL_SECONDS,
      scope: grant.scope,
    };
  }

  async revokeOAuthToken(input: { token: string; clientId?: string | null }): Promise<boolean> {
    if (!input.token) return false;
    const now = Date.now();
    const sql = this.ctx.storage.sql;
    const hash = await sha256Hex(input.token);

    const refreshRow = sql
      .exec<OAuthRefreshRow>("SELECT * FROM oauth_refresh_tokens WHERE token_hash = ?", hash)
      .toArray()[0];
    if (refreshRow) {
      if (input.clientId && refreshRow.client_id !== input.clientId) return false;
      this.revokeGrantFamily(refreshRow.grant_id, now);
      return true;
    }

    const tokenRow = sql
      .exec<TokenRow>("SELECT * FROM tokens WHERE id = ?", hash)
      .toArray()[0];
    if (tokenRow) {
      if (tokenRow.grant_id) {
        if (input.clientId) {
          const grant = sql
            .exec<OAuthGrantRow>("SELECT * FROM oauth_grants WHERE id = ?", tokenRow.grant_id)
            .toArray()[0];
          if (grant && grant.client_id !== input.clientId) return false;
        }
        this.revokeGrantFamily(tokenRow.grant_id, now);
        return true;
      }
      sql.exec("UPDATE tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?", now, hash);
      return true;
    }
    return false;
  }

  listOAuthGrants(email: string): OAuthGrantSummary[] {
    return this.ctx.storage.sql
      .exec<OAuthGrantRow>(
        "SELECT * FROM oauth_grants WHERE email = ? ORDER BY created_at DESC LIMIT 100",
        email,
      )
      .toArray()
      .map(toGrantSummary);
  }

  revokeOAuthGrant(grantId: string, email: string): boolean {
    const row = this.ctx.storage.sql
      .exec<OAuthGrantRow>("SELECT * FROM oauth_grants WHERE id = ? AND email = ?", grantId, email)
      .toArray()[0];
    if (!row) return false;
    this.revokeGrantFamily(grantId, Date.now());
    return true;
  }
}
