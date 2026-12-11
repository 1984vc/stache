import { DurableObject } from "cloudflare:workers";
import type { Env } from "../env";
import type { IndexEntry } from "../../shared/types";
import { STASH_NAME_RE } from "../../shared/types";
import { indexEntryFor, isStashManifest } from "../../shared/manifest";

const PREFIX = "stashes/";
/** How stale a listing may be before the object store is rescanned. */
const FRESH_MS = 15_000;
const SCAN_CONCURRENCY = 8;

interface EntryRow {
  name: string;
  json: string;
  [key: string]: SqlStorageValue;
}

interface MetaRow {
  value: string;
  [key: string]: SqlStorageValue;
}

/**
 * The stash index.
 *
 * R2 is the source of truth: `stashes/<name>/latest.json` is the manifest the
 * Worker serves from. This Durable Object only materialises a list of those
 * manifests so the home page and `/api/stashes` do not have to fan out on
 * every request. A scan runs at most once a minute, and uploads push their
 * entry directly so they appear immediately.
 *
 * Deleting a manifest from R2 removes the stash from the next scan; there is
 * no separate index to keep in sync.
 */
export class StashRegistry extends DurableObject<Env> {
  private scanning: Promise<void> | null = null;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    ctx.blockConcurrencyWhile(async () => {
      const sql = this.ctx.storage.sql;
      sql.exec(`
        CREATE TABLE IF NOT EXISTS entries (
          name TEXT PRIMARY KEY,
          json TEXT NOT NULL
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS meta (
          key TEXT PRIMARY KEY,
          value TEXT NOT NULL
        );
      `);
    });
  }

  private lastScanAt(): number {
    const row = this.ctx.storage.sql
      .exec<MetaRow>("SELECT value FROM meta WHERE key = 'synced_at'")
      .toArray()[0];
    return row ? Number(row.value) || 0 : 0;
  }

  private setLastScan(at: number): void {
    this.ctx.storage.sql.exec(
      "INSERT INTO meta (key, value) VALUES ('synced_at', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
      String(at),
    );
  }

  private readRows(): IndexEntry[] {
    return this.ctx.storage.sql
      .exec<EntryRow>("SELECT name, json FROM entries ORDER BY name")
      .toArray()
      .flatMap((row) => {
        try {
          const parsed = JSON.parse(row.json) as IndexEntry;
          return [{ ...parsed, folder: parsed.folder ?? "" }];
        } catch {
          return [];
        }
      });
  }

  async list(force = false): Promise<IndexEntry[]> {
    if (!force && Date.now() - this.lastScanAt() < FRESH_MS) return this.readRows();
    await this.refresh();
    return this.readRows();
  }

  async refresh(): Promise<void> {
    if (!this.scanning) {
      this.scanning = (async () => {
        try {
          await this.scan();
        } catch (error) {
          // Keep the last good listing if R2 is unreachable.
          console.error("registry scan failed", error instanceof Error ? error.message : error);
        } finally {
          this.scanning = null;
        }
      })();
    }
    await this.scanning;
  }

  async upsert(entry: IndexEntry): Promise<void> {
    if (!STASH_NAME_RE.test(entry.name)) return;
    this.ctx.storage.sql.exec(
      "INSERT INTO entries (name, json) VALUES (?, ?) ON CONFLICT(name) DO UPDATE SET json = excluded.json",
      entry.name,
      JSON.stringify(entry),
    );
  }

  async remove(name: string): Promise<void> {
    this.ctx.storage.sql.exec("DELETE FROM entries WHERE name = ?", name);
  }

  private async scan(): Promise<void> {
    const names = await this.listNames();
    const entries: IndexEntry[] = [];

    for (let index = 0; index < names.length; index += SCAN_CONCURRENCY) {
      const batch = names.slice(index, index + SCAN_CONCURRENCY);
      const found = await Promise.all(
        batch.map(async (name) => {
          try {
            const object = await this.env.STACHE_BUCKET.get(`stashes/${name}/latest.json`);
            if (!object) return null;
            const parsed = (await object.json()) as unknown;
            return isStashManifest(parsed) && parsed.name === name ? indexEntryFor(parsed) : null;
          } catch {
            return null;
          }
        }),
      );
      for (const entry of found) if (entry) entries.push(entry);
    }

    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM entries");
    for (const entry of entries) {
      sql.exec("INSERT INTO entries (name, json) VALUES (?, ?)", entry.name, JSON.stringify(entry));
    }
    this.setLastScan(Date.now());
  }

  private async listNames(): Promise<string[]> {
    const names = new Set<string>();
    let cursor: string | undefined;
    for (;;) {
      const page = await this.env.STACHE_BUCKET.list({ prefix: PREFIX, delimiter: "/", cursor });
      for (const prefix of page.delimitedPrefixes ?? []) {
        const name = prefix.startsWith(PREFIX) ? prefix.slice(PREFIX.length).replace(/\/$/, "") : "";
        if (name && STASH_NAME_RE.test(name)) names.add(name);
      }
      if (!page.truncated || !page.cursor) break;
      cursor = page.cursor;
    }
    return [...names].sort();
  }
}
