import { DurableObject } from "cloudflare:workers";
import type { Env } from "../env";
import type { StateDocument } from "../../shared/types";

interface DocRow {
  version: number;
  value: string;
  updated_at: number;
  updated_by: string;
  [key: string]: SqlStorageValue;
}

export interface WriteInput {
  /** Serialized JSON document. */
  json: string;
  actor: string;
  maxBytes: number;
  /** Expected current version; null/undefined means "force". */
  ifMatch?: number | null;
}

export type WriteOutcome =
  | { ok: true; doc: StateDocument }
  | { ok: false; reason: "conflict"; doc: StateDocument }
  | { ok: false; reason: "too_large"; maxBytes: number }
  | { ok: false; reason: "bad_request"; message: string }
  | { ok: false; reason: "rate_limited"; retryAfterSeconds: number };

export interface AuditEntry {
  at: string;
  actor: string;
  version: number;
  action: string;
  bytes: number;
}

const WRITE_LIMIT_PER_MINUTE = 120;
const AUDIT_ROWS = 500;

function toDocument(row: DocRow | undefined): StateDocument {
  if (!row) return { value: null, version: 0, updatedAt: null, updatedBy: null };
  let value: unknown = null;
  try {
    value = JSON.parse(row.value);
  } catch {
    value = null;
  }
  return {
    value,
    version: row.version,
    updatedAt: new Date(row.updated_at).toISOString(),
    updatedBy: row.updated_by,
  };
}

/** RFC 7396 JSON Merge Patch. */
function mergePatch(target: unknown, patch: unknown): unknown {
  if (patch === null || typeof patch !== "object" || Array.isArray(patch)) return patch;
  const base =
    target && typeof target === "object" && !Array.isArray(target)
      ? { ...(target as Record<string, unknown>) }
      : {};
  for (const [key, value] of Object.entries(patch as Record<string, unknown>)) {
    if (value === null) {
      delete base[key];
    } else {
      base[key] = mergePatch(base[key], value);
    }
  }
  return base;
}

export class StashState extends DurableObject<Env> {
  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    ctx.blockConcurrencyWhile(async () => {
      const sql = this.ctx.storage.sql;
      sql.exec(`
        CREATE TABLE IF NOT EXISTS docs (
          id INTEGER PRIMARY KEY CHECK (id = 1),
          version INTEGER NOT NULL,
          value TEXT NOT NULL,
          updated_at INTEGER NOT NULL,
          updated_by TEXT NOT NULL
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS audit (
          id INTEGER PRIMARY KEY AUTOINCREMENT,
          ts INTEGER NOT NULL,
          actor TEXT NOT NULL,
          version INTEGER NOT NULL,
          action TEXT NOT NULL,
          bytes INTEGER NOT NULL
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS rate (
          actor TEXT NOT NULL,
          ts INTEGER NOT NULL
        );
      `);
      sql.exec(`CREATE INDEX IF NOT EXISTS rate_actor_ts ON rate(actor, ts);`);
    });
  }

  get(): StateDocument {
    const row = this.ctx.storage.sql
      .exec<DocRow>("SELECT version, value, updated_at, updated_by FROM docs WHERE id = 1")
      .toArray()[0];
    return toDocument(row);
  }

  private checkRate(actor: string, now: number): boolean {
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM rate WHERE ts < ?", now - 60_000);
    const row = sql
      .exec<{ n: number }>("SELECT COUNT(*) AS n FROM rate WHERE actor = ? AND ts >= ?", actor, now - 60_000)
      .toArray()[0];
    return (row?.n ?? 0) < WRITE_LIMIT_PER_MINUTE;
  }

  private record(actor: string, now: number, version: number, action: string, bytes: number): void {
    const sql = this.ctx.storage.sql;
    sql.exec("INSERT INTO rate (actor, ts) VALUES (?, ?)", actor, now);
    sql.exec(
      "INSERT INTO audit (ts, actor, version, action, bytes) VALUES (?, ?, ?, ?, ?)",
      now,
      actor,
      version,
      action,
      bytes,
    );
    sql.exec("DELETE FROM audit WHERE id <= (SELECT MAX(id) - ? FROM audit)", AUDIT_ROWS);
  }

  put(input: WriteInput): WriteOutcome {
    const now = Date.now();
    const bytes = new TextEncoder().encode(input.json).byteLength;
    const current = this.get();

    if (bytes > input.maxBytes) {
      return { ok: false, reason: "too_large", maxBytes: input.maxBytes };
    }
    if (input.ifMatch != null && input.ifMatch !== current.version) {
      return { ok: false, reason: "conflict", doc: current };
    }
    if (!this.checkRate(input.actor, now)) {
      return { ok: false, reason: "rate_limited", retryAfterSeconds: 60 };
    }

    const version = current.version + 1;
    this.ctx.storage.sql.exec(
      `INSERT INTO docs (id, version, value, updated_at, updated_by) VALUES (1, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET
         version = excluded.version,
         value = excluded.value,
         updated_at = excluded.updated_at,
         updated_by = excluded.updated_by`,
      version,
      input.json,
      now,
      input.actor,
    );
    this.record(input.actor, now, version, "put", bytes);
    return {
      ok: true,
      doc: { value: JSON.parse(input.json), version, updatedAt: new Date(now).toISOString(), updatedBy: input.actor },
    };
  }

  patch(input: WriteInput): WriteOutcome {
    let patchValue: unknown;
    try {
      patchValue = JSON.parse(input.json);
    } catch {
      return { ok: false, reason: "bad_request", message: "The patch is not valid JSON." };
    }
    const current = this.get();
    if (input.ifMatch != null && input.ifMatch !== current.version) {
      return { ok: false, reason: "conflict", doc: current };
    }
    const merged = mergePatch(current.value, patchValue);
    const json = JSON.stringify(merged);
    const now = Date.now();
    const bytes = new TextEncoder().encode(json).byteLength;
    if (bytes > input.maxBytes) {
      return { ok: false, reason: "too_large", maxBytes: input.maxBytes };
    }
    if (!this.checkRate(input.actor, now)) {
      return { ok: false, reason: "rate_limited", retryAfterSeconds: 60 };
    }

    const version = current.version + 1;
    this.ctx.storage.sql.exec(
      `INSERT INTO docs (id, version, value, updated_at, updated_by) VALUES (1, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET
         version = excluded.version,
         value = excluded.value,
         updated_at = excluded.updated_at,
         updated_by = excluded.updated_by`,
      version,
      json,
      now,
      input.actor,
    );
    this.record(input.actor, now, version, "patch", bytes);
    return {
      ok: true,
      doc: { value: merged, version, updatedAt: new Date(now).toISOString(), updatedBy: input.actor },
    };
  }

  reset(actor: string): StateDocument {
    const outcome = this.put({ json: "null", actor, maxBytes: 4 * 1024 * 1024 });
    return outcome.ok ? outcome.doc : this.get();
  }

  audit(limit = 50): AuditEntry[] {
    const rows = this.ctx.storage.sql
      .exec<{ ts: number; actor: string; version: number; action: string; bytes: number }>(
        "SELECT ts, actor, version, action, bytes FROM audit ORDER BY id DESC LIMIT ?",
        Math.max(1, Math.min(200, limit)),
      )
      .toArray();
    return rows.map((row) => ({
      at: new Date(row.ts).toISOString(),
      actor: row.actor,
      version: row.version,
      action: row.action,
      bytes: row.bytes,
    }));
  }
}
