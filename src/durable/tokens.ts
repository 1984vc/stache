import { DurableObject } from "cloudflare:workers";
import type { Env } from "../env";
import type { Identity } from "../../shared/types";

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

      // Older databases predate token expiry.
      const columns = sql
        .exec<{ name: string }>("PRAGMA table_info(tokens)")
        .toArray()
        .map((row) => row.name);
      if (!columns.includes("expires_at")) {
        sql.exec("ALTER TABLE tokens ADD COLUMN expires_at INTEGER");
      }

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
  }): TokenSummary {
    const now = Date.now();
    this.ctx.storage.sql.exec(
      "INSERT INTO tokens (id, name, prefix, email, sub, roles, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
      input.id,
      input.name,
      input.prefix,
      input.email,
      input.sub,
      JSON.stringify(input.roles ?? {}),
      now,
      input.expiresAt ?? null,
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

    if (!row.last_used_at || now - row.last_used_at > 5 * 60 * 1000) {
      this.ctx.storage.sql.exec("UPDATE tokens SET last_used_at = ? WHERE id = ?", now, id);
    }

    let roles: Record<string, boolean> = {};
    try {
      roles = JSON.parse(row.roles) as Record<string, boolean>;
    } catch {
      roles = {};
    }
    return { email: row.email, sub: row.sub, roles };
  }

  list(email: string): TokenSummary[] {
    return this.ctx.storage.sql
      .exec<TokenRow>("SELECT * FROM tokens WHERE email = ? ORDER BY created_at DESC LIMIT 100", email)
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
}
