import { DurableObject } from "cloudflare:workers";
import * as decoding from "lib0/decoding";
import * as encoding from "lib0/encoding";
import * as awarenessProtocol from "y-protocols/awareness";
import * as syncProtocol from "y-protocols/sync";
import * as Y from "yjs";
import type { Env } from "../env";
import type { StateDocument } from "../../shared/types";
import {
  MESSAGE_AWARENESS,
  MESSAGE_SYNC,
  decodeAwareness,
  encodeUpdate,
  fromBase64,
  type ClientControl,
  type ServerControl,
  type SnapshotMessage,
} from "../../editor/protocol";
import { loadManifest } from "../manifests";
import { manifestBase } from "../../shared/manifest";
import {
  frontMatterBlock,
  markdownSourceFile,
  publishMarkdownBody,
} from "../markdown-publish";
import { splitSimpleFrontMatter } from "../../shared/markdown";
import { MAX_COMMENTS_PER_STACHE } from "../../shared/comments";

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

/** A review note attached to a stache (or one of its files). */
export interface CommentRecord {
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

export interface CommentInput {
  id: string;
  file: string;
  anchor: string;
  body: string;
  authorEmail: string;
  authorName: string;
}

interface CommentRow {
  id: string;
  file: string;
  anchor: string;
  body: string;
  author_email: string;
  author_name: string;
  created_at: number;
  resolved_at: number | null;
  resolved_by: string | null;
  [key: string]: SqlStorageValue;
}

function toComment(row: CommentRow): CommentRecord {
  return {
    id: row.id,
    file: row.file,
    anchor: row.anchor,
    body: row.body,
    authorEmail: row.author_email,
    authorName: row.author_name,
    createdAt: new Date(row.created_at).toISOString(),
    resolvedAt: row.resolved_at === null ? null : new Date(row.resolved_at).toISOString(),
    resolvedBy: row.resolved_by,
  };
}

const WRITE_LIMIT_PER_MINUTE = 120;
const AUDIT_ROWS = 500;

/** Compact the append-only Yjs log once it carries this many rows. */
const COMPACT_THRESHOLD = 120;
const MAX_PENDING_UPDATES = 5000;
/** A markdown body larger than this is refused rather than written to R2. */
const MAX_COLLAB_MARKDOWN = 512 * 1024;
const FLUSH_DELAY_MS = 2500;
const PERSIST_ORIGIN = "stash-persist";

interface CollabRow {
  stash: string;
  state: ArrayBuffer | null;
  source_path: string;
  source_sha256: string;
  frontmatter: string;
  updated_at: number;
  [key: string]: SqlStorageValue;
}

interface SocketAttachment {
  kind?: "collab" | "state";
  email: string;
  name: string;
  color: string;
  seeder?: boolean;
  /** clientID -> last awareness clock seen from this socket. */
  clients: Record<string, number>;
}

export interface FlushResult {
  ok: boolean;
  buildId?: string | null;
  at?: string | null;
  message?: string | null;
}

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

function toBytes(value: ArrayBuffer | ArrayBufferView | Uint8Array): Uint8Array {
  if (value instanceof Uint8Array) return value;
  if (ArrayBuffer.isView(value)) {
    return new Uint8Array(value.buffer, value.byteOffset, value.byteLength);
  }
  return new Uint8Array(value);
}

const USER_COLORS = [
  "#7c7bf7",
  "#f59e0b",
  "#22d3ee",
  "#f472b6",
  "#4ade80",
  "#a78bfa",
  "#fb7185",
  "#38bdf8",
];

function colorFor(email: string): string {
  let hash = 0;
  for (let index = 0; index < email.length; index += 1) {
    hash = (hash * 31 + email.charCodeAt(index)) >>> 0;
  }
  return USER_COLORS[hash % USER_COLORS.length] as string;
}

/** A framed awareness message carrying only a raw awareness payload. */
function frameAwareness(payload: Uint8Array): Uint8Array {
  const encoder = encoding.createEncoder();
  encoding.writeVarUint(encoder, MESSAGE_AWARENESS);
  encoding.writeVarUint8Array(encoder, payload);
  return encoding.toUint8Array(encoder);
}

export class StashState extends DurableObject<Env> {
  /**
   * In-memory mirror of the collaborative document. Hibernation drops it; it is
   * rebuilt from SQLite on the next message.
   */
  private collabDoc: Y.Doc | null = null;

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

      // Collaborative markdown editing. `state` is a compacted Yjs update;
      // `collab_updates` is the append-only log between compactions, so the DO
      // never has to understand the CRDT payloads beyond opaque byte strings.
      sql.exec(`
        CREATE TABLE IF NOT EXISTS collab (
          id INTEGER PRIMARY KEY CHECK (id = 1),
          stash TEXT NOT NULL,
          state BLOB,
          source_path TEXT NOT NULL,
          source_sha256 TEXT NOT NULL,
          frontmatter TEXT NOT NULL,
          updated_at INTEGER NOT NULL
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS collab_updates (
          id INTEGER PRIMARY KEY AUTOINCREMENT,
          data BLOB NOT NULL,
          actor TEXT NOT NULL,
          ts INTEGER NOT NULL
        );
      `);
      sql.exec(`
        CREATE TABLE IF NOT EXISTS collab_draft (
          id INTEGER PRIMARY KEY CHECK (id = 1),
          markdown TEXT NOT NULL,
          dirty INTEGER NOT NULL,
          updated_at INTEGER NOT NULL,
          updated_by TEXT NOT NULL
        );
      `);

      // Review notes. Discussion lives in the DO, never in R2: it is not part
      // of the published artifact.
      sql.exec(`
        CREATE TABLE IF NOT EXISTS comments (
          id TEXT PRIMARY KEY,
          file TEXT NOT NULL,
          anchor TEXT NOT NULL,
          body TEXT NOT NULL,
          author_email TEXT NOT NULL,
          author_name TEXT NOT NULL,
          created_at INTEGER NOT NULL,
          resolved_at INTEGER,
          resolved_by TEXT
        );
      `);
      sql.exec(`CREATE INDEX IF NOT EXISTS comments_created ON comments(created_at);`);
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
    const doc: StateDocument = {
      value: JSON.parse(input.json),
      version,
      updatedAt: new Date(now).toISOString(),
      updatedBy: input.actor,
    };
    this.broadcastState(doc);
    return { ok: true, doc };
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
    const doc: StateDocument = {
      value: merged,
      version,
      updatedAt: new Date(now).toISOString(),
      updatedBy: input.actor,
    };
    this.broadcastState(doc);
    return { ok: true, doc };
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

  // ---------------------------------------------------------------------
  // Review notes (comments)
  // ---------------------------------------------------------------------

  listComments(): CommentRecord[] {
    return this.ctx.storage.sql
      .exec<CommentRow>(
        "SELECT id, file, anchor, body, author_email, author_name, created_at, resolved_at, resolved_by FROM comments ORDER BY created_at ASC",
      )
      .toArray()
      .map(toComment);
  }

  /** Returns null when the stache has reached its comment cap. */
  addComment(input: CommentInput): CommentRecord | null {
    const sql = this.ctx.storage.sql;
    const count =
      sql.exec<{ n: number }>("SELECT COUNT(*) AS n FROM comments").toArray()[0]?.n ?? 0;
    if (count >= MAX_COMMENTS_PER_STACHE) return null;

    const now = Date.now();
    sql.exec(
      `INSERT INTO comments (id, file, anchor, body, author_email, author_name, created_at, resolved_at, resolved_by)
       VALUES (?, ?, ?, ?, ?, ?, ?, NULL, NULL)`,
      input.id,
      input.file,
      input.anchor,
      input.body,
      input.authorEmail,
      input.authorName,
      now,
    );
    return {
      id: input.id,
      file: input.file,
      anchor: input.anchor,
      body: input.body,
      authorEmail: input.authorEmail,
      authorName: input.authorName,
      createdAt: new Date(now).toISOString(),
      resolvedAt: null,
      resolvedBy: null,
    };
  }

  setCommentResolved(id: string, resolved: boolean, actor: string): CommentRecord | null {
    const sql = this.ctx.storage.sql;
    const existing = sql
      .exec<CommentRow>(
        "SELECT id, file, anchor, body, author_email, author_name, created_at, resolved_at, resolved_by FROM comments WHERE id = ?",
        id,
      )
      .toArray()[0];
    if (!existing) return null;
    sql.exec(
      "UPDATE comments SET resolved_at = ?, resolved_by = ? WHERE id = ?",
      resolved ? Date.now() : null,
      resolved ? actor : null,
      id,
    );
    const row = sql
      .exec<CommentRow>(
        "SELECT id, file, anchor, body, author_email, author_name, created_at, resolved_at, resolved_by FROM comments WHERE id = ?",
        id,
      )
      .toArray()[0];
    return row ? toComment(row) : null;
  }

  deleteComment(id: string): boolean {
    const existing =
      this.ctx.storage.sql
        .exec<{ id: string }>("SELECT id FROM comments WHERE id = ?", id)
        .toArray()[0];
    if (!existing) return false;
    this.ctx.storage.sql.exec("DELETE FROM comments WHERE id = ?", id);
    return true;
  }

  // ---------------------------------------------------------------------
  // Collaborative markdown editing
  // ---------------------------------------------------------------------

  private collabRow(): CollabRow | undefined {
    return this.ctx.storage.sql
      .exec<CollabRow>(
        "SELECT stash, state, source_path, source_sha256, frontmatter, updated_at FROM collab WHERE id = 1",
      )
      .toArray()[0];
  }

  private resetCollab(stash: string, path: string, sha256: string): void {
    const sql = this.ctx.storage.sql;
    sql.exec("DELETE FROM collab_updates");
    sql.exec("DELETE FROM collab_draft");
    const row = this.collabRow();
    if (row) {
      sql.exec(
        "UPDATE collab SET stash = ?, state = NULL, source_path = ?, source_sha256 = ?, frontmatter = '', updated_at = ? WHERE id = 1",
        stash,
        path,
        sha256,
        Date.now(),
      );
    } else {
      sql.exec(
        "INSERT INTO collab (id, stash, state, source_path, source_sha256, frontmatter, updated_at) VALUES (1, ?, NULL, ?, ?, '', ?)",
        stash,
        path,
        sha256,
        Date.now(),
      );
    }
    this.collabDoc = null;
  }

  /**
   * Make the stored document match the `.md` that is live in R2. A mismatch
   * means a CLI/API push replaced the source, so the Yjs document is dropped and
   * the next editor re-seeds from the new markdown.
   */
  private ensureCollab(stash: string, path: string, sha256: string): CollabRow {
    const row = this.collabRow();
    if (!row || row.stash !== stash || row.source_path !== path || row.source_sha256 !== sha256) {
      this.resetCollab(stash, path, sha256);
      return this.collabRow() as CollabRow;
    }
    return row;
  }

  private getCollabDoc(): Y.Doc {
    if (this.collabDoc) return this.collabDoc;
    const doc = new Y.Doc();
    const row = this.collabRow();
    if (row?.state) Y.applyUpdate(doc, toBytes(row.state), PERSIST_ORIGIN);
    for (const update of this.ctx.storage.sql
      .exec<{ data: ArrayBuffer }>("SELECT data FROM collab_updates ORDER BY id")
      .toArray()) {
      Y.applyUpdate(doc, toBytes(update.data), PERSIST_ORIGIN);
    }
    this.collabDoc = doc;
    return doc;
  }

  private appendUpdates(updates: Uint8Array[], actor: string): void {
    if (updates.length === 0) return;
    const sql = this.ctx.storage.sql;
    const now = Date.now();
    for (const update of updates) {
      sql.exec("INSERT INTO collab_updates (data, actor, ts) VALUES (?, ?, ?)", update, actor, now);
    }
  }

  private maybeCompact(force = false): void {
    const count =
      this.ctx.storage.sql
        .exec<{ n: number }>("SELECT COUNT(*) AS n FROM collab_updates")
        .toArray()[0]?.n ?? 0;
    if (count === 0) return;
    if (!force && count < COMPACT_THRESHOLD) return;
    const doc = this.getCollabDoc();
    const snapshot = Y.encodeStateAsUpdate(doc);
    this.ctx.storage.sql.exec(
      "UPDATE collab SET state = ?, updated_at = ? WHERE id = 1",
      snapshot,
      Date.now(),
    );
    this.ctx.storage.sql.exec("DELETE FROM collab_updates");
  }

  private collabSockets(): WebSocket[] {
    return this.ctx
      .getWebSockets()
      .filter((socket) => this.attachmentOf(socket)?.kind !== "state");
  }

  private broadcastState(doc: StateDocument): void {
    const sockets = this.ctx.getWebSockets("state");
    if (sockets.length === 0) return;
    const payload = JSON.stringify({ type: "state", doc });
    for (const socket of sockets) {
      try {
        socket.send(payload);
      } catch {
        /* the socket is already gone */
      }
    }
  }

  private broadcast(payload: string | Uint8Array, except?: WebSocket): void {
    for (const socket of this.collabSockets()) {
      if (socket === except) continue;
      try {
        socket.send(payload);
      } catch {
        /* the socket is already gone */
      }
    }
  }

  private attachmentOf(socket: WebSocket): SocketAttachment | null {
    try {
      return (socket.deserializeAttachment() as SocketAttachment | null) ?? null;
    } catch {
      return null;
    }
  }

  private seeder(): WebSocket | null {
    for (const socket of this.collabSockets()) {
      if (this.attachmentOf(socket)?.seeder) return socket;
    }
    return null;
  }

  /** Read the `.md` currently live in R2, split into front matter + body. */
  private async readSource(
    stash: string,
    path: string,
  ): Promise<{ found: boolean; body: string; frontmatter: string }> {
    const manifest = await loadManifest(this.env, stash);
    if (!manifest) return { found: false, body: "", frontmatter: "" };
    let object: R2ObjectBody | null;
    try {
      object = await this.env.STACHE_BUCKET.get(`${manifestBase(manifest)}/${path}`);
    } catch {
      return { found: false, body: "", frontmatter: "" };
    }
    if (!object) return { found: false, body: "", frontmatter: "" };
    const source = await object.text();
    return {
      found: true,
      body: splitSimpleFrontMatter(source).content,
      frontmatter: frontMatterBlock(source),
    };
  }

  async fetch(request: Request): Promise<Response> {
    if ((request.headers.get("upgrade") ?? "").toLowerCase() !== "websocket") {
      return new Response("Expected a WebSocket upgrade.", { status: 426 });
    }

    if (request.headers.get("x-stache-ws-kind") === "state") {
      const pair = new WebSocketPair();
      const client = pair[0] as WebSocket;
      const server = pair[1] as WebSocket;
      this.ctx.acceptWebSocket(server, ["state"]);
      server.serializeAttachment({
        kind: "state",
        email: "",
        name: "",
        color: "",
        clients: {},
      } satisfies SocketAttachment);
      server.send(JSON.stringify({ type: "state", doc: this.get() }));
      return new Response(null, { status: 101, webSocket: client });
    }

    const stash = request.headers.get("x-stache-name") ?? "";
    const path = request.headers.get("x-stache-source-path") ?? "";
    const sha256 = request.headers.get("x-stache-source-sha") ?? "";
    const email = request.headers.get("x-stache-actor-email") ?? "unknown@localhost";
    const name = request.headers.get("x-stache-actor-name") || email;
    if (!stash || !path) {
      return new Response("Missing stache metadata.", { status: 400 });
    }

    const row = this.ensureCollab(stash, path, sha256);
    const seeded = row.state !== null;
    const canSeed = !seeded && this.seeder() === null;

    const pair = new WebSocketPair();
    const client = pair[0] as WebSocket;
    const server = pair[1] as WebSocket;
    this.ctx.acceptWebSocket(server, ["collab"]);

    const attachment: SocketAttachment = {
      kind: "collab",
      email,
      name,
      color: colorFor(email),
      seeder: canSeed,
      clients: {},
    };
    server.serializeAttachment(attachment);

    let markdown: string | null = null;
    let frontmatter = row.frontmatter;
    if (canSeed) {
      const source = await this.readSource(stash, path);
      frontmatter = source.frontmatter;
      if (source.found) {
        markdown = source.body;
      } else {
        // Never seed an empty document over a missing object: that would look
        // like "the editor opened a blank doc" and would overwrite the source
        // on the first save.
        server.send(
          JSON.stringify({
            type: "error",
            message: "Could not read the markdown source from R2, so nothing was loaded.",
          } satisfies ServerControl),
        );
      }
    }

    const hello: ServerControl = {
      type: "hello",
      stash,
      path,
      sourceSha: sha256,
      seeded,
      canSeed,
      markdown,
      frontmatter,
      user: { email, name, color: attachment.color },
    };
    server.send(JSON.stringify(hello));

    return new Response(null, { status: 101, webSocket: client });
  }

  async webSocketMessage(socket: WebSocket, message: string | ArrayBuffer): Promise<void> {
    if (this.attachmentOf(socket)?.kind === "state") {
      if (message === "ping") {
        try {
          socket.send("pong");
        } catch {
          /* closed */
        }
      }
      return;
    }
    if (typeof message === "string") {
      await this.handleControl(socket, message);
      return;
    }
    this.handleBinary(socket, toBytes(message));
  }

  private handleBinary(socket: WebSocket, bytes: Uint8Array): void {
    const decoder = decoding.createDecoder(bytes);
    const messageType = decoding.readVarUint(decoder);

    if (messageType === MESSAGE_SYNC) {
      const doc = this.getCollabDoc();
      const collected: Uint8Array[] = [];
      const listener = (update: Uint8Array, origin: unknown): void => {
        if (origin !== PERSIST_ORIGIN) collected.push(update);
      };
      doc.on("update", listener);
      const encoder = encoding.createEncoder();
      encoding.writeVarUint(encoder, MESSAGE_SYNC);
      try {
        syncProtocol.readSyncMessage(decoder, encoder, doc, socket);
      } finally {
        doc.off("update", listener);
      }

      if (collected.length > 0) {
        if (this.collabRow()?.state === null) {
          // The document has not been seeded yet; never persist edits that
          // belong to a document nobody agreed on.
          collected.length = 0;
        } else {
          this.appendUpdates(collected, this.attachmentOf(socket)?.email ?? "unknown");
          for (const update of collected) {
            this.broadcast(encodeUpdate(update), socket);
          }
          this.maybeCompact();
        }
      }

      if (encoding.length(encoder) > 1) {
        try {
          socket.send(encoding.toUint8Array(encoder));
        } catch {
          /* closed */
        }
      }
      return;
    }

    if (messageType === MESSAGE_AWARENESS) {
      const payload = decoding.readVarUint8Array(decoder);
      this.trackAwareness(socket, payload);
      // Re-frame once and relay to every other editor.
      this.broadcast(frameAwareness(payload), socket);
    }
  }

  private trackAwareness(socket: WebSocket, payload: Uint8Array): void {
    const attachment = this.attachmentOf(socket);
    if (!attachment) return;
    let changed = false;
    for (const entry of decodeAwareness(payload)) {
      if (entry.clock >= (attachment.clients[entry.clientId] ?? -1)) {
        attachment.clients[entry.clientId] = entry.clock;
        changed = true;
      }
    }
    if (changed) socket.serializeAttachment(attachment);
  }

  private async handleControl(socket: WebSocket, raw: string): Promise<void> {
    let message: ClientControl;
    try {
      message = JSON.parse(raw) as ClientControl;
    } catch {
      return;
    }

    if (message.type === "seed") {
      await this.handleSeed(socket, message.update, message.sourceSha);
      return;
    }
    if (message.type === "snapshot") {
      await this.handleSnapshot(socket, message);
      return;
    }
    if (message.type === "flush") {
      await this.flushCollab();
    }
  }

  private async handleSeed(socket: WebSocket, updateBase64: string, sourceSha: string): Promise<void> {
    const row = this.collabRow();
    if (!row) return;
    if (row.state !== null) {
      socket.send(JSON.stringify({ type: "error", message: "seed_taken" } satisfies ServerControl));
      return;
    }
    if (sourceSha !== row.source_sha256) {
      socket.send(JSON.stringify({ type: "error", message: "seed_stale" } satisfies ServerControl));
      return;
    }

    let update: Uint8Array;
    try {
      update = fromBase64(updateBase64);
    } catch {
      socket.send(JSON.stringify({ type: "error", message: "seed_invalid" } satisfies ServerControl));
      return;
    }
    if (update.byteLength === 0) return;

    const source = await this.readSource(row.stash, row.source_path);
    if (!source.found) {
      socket.send(
        JSON.stringify({
          type: "error",
          message: "Could not read the markdown source from R2, so nothing was loaded.",
        } satisfies ServerControl),
      );
      return;
    }
    this.ctx.storage.sql.exec(
      "UPDATE collab SET state = ?, frontmatter = ?, updated_at = ? WHERE id = 1",
      update,
      source.frontmatter,
      Date.now(),
    );
    this.collabDoc = null;

    const attachment = this.attachmentOf(socket);
    if (attachment) {
      attachment.seeder = false;
      socket.serializeAttachment(attachment);
    }

    for (const other of this.collabSockets()) {
      if (other === socket) continue;
      try {
        other.send(encodeUpdate(update));
      } catch {
        /* closed */
      }
    }
    this.broadcast(JSON.stringify({ type: "seeded" } satisfies ServerControl));
  }

  private async handleSnapshot(socket: WebSocket, message: SnapshotMessage): Promise<void> {
    const row = this.collabRow();
    if (!row || row.state === null) return;
    const markdown = typeof message.markdown === "string" ? message.markdown : "";
    if (new TextEncoder().encode(markdown).byteLength > MAX_COLLAB_MARKDOWN) {
      socket.send(
        JSON.stringify({ type: "error", message: "too_large" } satisfies ServerControl),
      );
      return;
    }

    const existing = this.ctx.storage.sql
      .exec<{ markdown: string }>("SELECT markdown FROM collab_draft WHERE id = 1")
      .toArray()[0];
    if (existing?.markdown === markdown) return;

    this.ctx.storage.sql.exec(
      `INSERT INTO collab_draft (id, markdown, dirty, updated_at, updated_by) VALUES (1, ?, 1, ?, ?)
       ON CONFLICT(id) DO UPDATE SET
         markdown = excluded.markdown,
         dirty = 1,
         updated_at = excluded.updated_at,
         updated_by = excluded.updated_by`,
      markdown,
      Date.now(),
      this.attachmentOf(socket)?.email ?? "unknown",
    );

    await this.scheduleFlush();
  }

  private async scheduleFlush(): Promise<void> {
    const pending = await this.ctx.storage.getAlarm();
    if (pending === null) {
      await this.ctx.storage.setAlarm(Date.now() + FLUSH_DELAY_MS);
    }
  }

  async alarm(): Promise<void> {
    const result = await this.flushCollab();
    if (!result.ok) await this.scheduleFlush();
  }

  /** Write the pending markdown draft back to R2 and re-render the doc page. */
  async flushCollab(): Promise<FlushResult> {
    const draft = this.ctx.storage.sql
      .exec<{ markdown: string; dirty: number; updated_by: string }>(
        "SELECT markdown, dirty, updated_by FROM collab_draft WHERE id = 1",
      )
      .toArray()[0];
    const row = this.collabRow();
    if (!row) return { ok: true, buildId: null, at: null };
    if (!draft || !draft.dirty) {
      return { ok: true, buildId: null, at: new Date(row.updated_at).toISOString() };
    }

    // Fold any updates that arrived since the last snapshot into the stored
    // document before it is written out.
    this.maybeCompact(false);

    const manifest = await loadManifest(this.env, row.stash);
    if (!manifest) return { ok: false, message: "missing_manifest" };
    const source = manifest.files.find((file) => file.path === row.source_path)
      ?? markdownSourceFile(manifest);
    if (!source) return { ok: false, message: "missing_source" };

    try {
      const published = await publishMarkdownBody(
        this.env,
        manifest,
        source.path,
        draft.markdown,
        row.frontmatter,
      );
      const now = Date.now();
      this.ctx.storage.sql.exec(
        "UPDATE collab SET source_path = ?, source_sha256 = ?, updated_at = ? WHERE id = 1",
        source.path,
        published.sha256,
        now,
      );
      this.ctx.storage.sql.exec(
        "UPDATE collab_draft SET dirty = 0, updated_at = ? WHERE id = 1",
        now,
      );
      const at = new Date(now).toISOString();
      this.broadcast(
        JSON.stringify({ type: "saved", buildId: published.buildId, at } satisfies ServerControl),
      );
      return { ok: true, buildId: published.buildId, at };
    } catch (error) {
      console.error(
        "collab flush failed",
        error instanceof Error ? error.message : error,
      );
      return {
        ok: false,
        message: error instanceof Error ? error.message : "flush_failed",
      };
    }
  }

  /**
   * Called by the upload API when a `.md` file is overwritten outside the
   * editor. Drops the Yjs document so the next open re-seeds from R2.
   */
  async onExternalMarkdownUpdate(sha256: string): Promise<void> {
    const row = this.collabRow();
    if (!row) return;
    this.ctx.storage.sql.exec("DELETE FROM collab_updates");
    this.ctx.storage.sql.exec("DELETE FROM collab_draft");
    this.ctx.storage.sql.exec(
      "UPDATE collab SET state = NULL, source_sha256 = ?, frontmatter = '', updated_at = ? WHERE id = 1",
      sha256,
      Date.now(),
    );
    this.collabDoc = null;
    this.broadcast(
      JSON.stringify({ type: "external_update", sourceSha: sha256 } satisfies ServerControl),
    );
  }

  async webSocketClose(socket: WebSocket): Promise<void> {
    if (this.attachmentOf(socket)?.kind === "state") return;
    this.retireSocket(socket);
    if (this.collabSockets().length === 0) {
      await this.flushCollab();
    }
  }

  async webSocketError(socket: WebSocket): Promise<void> {
    if (this.attachmentOf(socket)?.kind === "state") return;
    this.retireSocket(socket);
  }

  private retireSocket(socket: WebSocket): void {
    const attachment = this.attachmentOf(socket);
    if (attachment?.kind === "state") return;
    const ids = Object.keys(attachment?.clients ?? {}).map(Number);
    if (ids.length > 0) {
      // Publish a removal so peers drop this user's carets immediately.
      const scratch = new Y.Doc();
      const awareness = new awarenessProtocol.Awareness(scratch);
      for (const id of ids) {
        awareness.meta.set(id, {
          clock: (attachment?.clients[String(id)] ?? 0) + 1,
          lastUpdated: Date.now(),
        });
      }
      this.broadcast(frameAwareness(awarenessProtocol.encodeAwarenessUpdate(awareness, ids)));
      awareness.destroy();
      scratch.destroy();
    }

    const row = this.collabRow();
    if (!row || row.state !== null) return;

    // The seeder left before producing the document: hand the job to the next
    // connection so the room does not stay empty forever.
    if (attachment?.seeder) {
      const next = this.collabSockets().find((other) => other !== socket);
      if (next) {
        const nextAttachment = this.attachmentOf(next) ?? { email: "", name: "", color: "", clients: {} };
        nextAttachment.seeder = true;
        next.serializeAttachment(nextAttachment);
        void this.readSource(row.stash, row.source_path).then((source) => {
          try {
            next.send(
              JSON.stringify({
                type: "can_seed",
                markdown: source.body,
                frontmatter: source.frontmatter,
                sourceSha: row.source_sha256,
              } satisfies ServerControl),
            );
          } catch {
            /* closed */
          }
        });
      }
    }
  }
}
