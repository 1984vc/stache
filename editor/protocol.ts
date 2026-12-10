/**
 * Framing shared by the browser provider and the `StashState` Durable Object.
 *
 * Binary frames use the standard `y-protocols` layout: a varUint message type
 * (`0` sync, `1` awareness) followed by the y-protocols payload. Text frames are
 * JSON control messages, which keeps stache-specific coordination (seeding,
 * snapshots, flushes) out of the CRDT protocol entirely.
 */
import * as encoding from "lib0/encoding";
import * as decoding from "lib0/decoding";
import * as syncProtocol from "y-protocols/sync";
import * as awarenessProtocol from "y-protocols/awareness";
import type * as Y from "yjs";

export const MESSAGE_SYNC = 0;
export const MESSAGE_AWARENESS = 1;

export interface SeedMessage {
  type: "seed";
  /** Base64 `Y.encodeStateAsUpdate()` of the freshly parsed markdown. */
  update: string;
  /** SHA-256 of the `.md` this seed was built from, so the server can reject stale seeds. */
  sourceSha: string;
}

export interface SnapshotMessage {
  type: "snapshot";
  /** Markdown body (no front matter); the server owns front matter. */
  markdown: string;
  /** SHA-256 of `markdown`, so duplicate snapshots are dropped. */
  digest: string;
}

export interface FlushMessage {
  type: "flush";
}

export type ClientControl = SeedMessage | SnapshotMessage | FlushMessage;

export interface HelloMessage {
  type: "hello";
  stash: string;
  path: string;
  /** SHA-256 of the `.md` currently in R2. */
  sourceSha: string;
  /** True once the Yjs document exists in the Durable Object. */
  seeded: boolean;
  /** Only one connection is allowed to seed; this one was chosen. */
  canSeed: boolean;
  /** Full `.md` body, sent only to the seeder candidate. */
  markdown?: string | null;
  /** Raw `---` front matter block, echoed back on every save. */
  frontmatter?: string | null;
  user: { email: string; name: string; color: string };
}

export type ServerControl =
  | HelloMessage
  | { type: "can_seed"; markdown: string; frontmatter: string; sourceSha: string }
  | { type: "seeded" }
  | { type: "saved"; buildId: string; at: string }
  | { type: "external_update"; sourceSha: string }
  | { type: "error"; message: string };

export function encodeSyncStep1(doc: Y.Doc): Uint8Array {
  const encoder = encoding.createEncoder();
  encoding.writeVarUint(encoder, MESSAGE_SYNC);
  syncProtocol.writeSyncStep1(encoder, doc);
  return encoding.toUint8Array(encoder);
}

export function encodeUpdate(update: Uint8Array): Uint8Array {
  const encoder = encoding.createEncoder();
  encoding.writeVarUint(encoder, MESSAGE_SYNC);
  syncProtocol.writeUpdate(encoder, update);
  return encoding.toUint8Array(encoder);
}

export function encodeAwareness(
  awareness: awarenessProtocol.Awareness,
  clientIds: number[],
): Uint8Array {
  const encoder = encoding.createEncoder();
  encoding.writeVarUint(encoder, MESSAGE_AWARENESS);
  encoding.writeVarUint8Array(
    encoder,
    awarenessProtocol.encodeAwarenessUpdate(awareness, clientIds),
  );
  return encoding.toUint8Array(encoder);
}

export interface DecodedAwareness {
  clientId: number;
  clock: number;
  /** Raw JSON state, or `null` when the peer signalled removal. */
  state: string | null;
}

/**
 * Minimal awareness decoder. `y-protocols` only exports the encoder, and the
 * server needs the client ids and clocks so it can retire cursors on disconnect.
 */
export function decodeAwareness(payload: Uint8Array): DecodedAwareness[] {
  const decoder = decoding.createDecoder(payload);
  const count = decoding.readVarUint(decoder);
  const out: DecodedAwareness[] = [];
  for (let index = 0; index < count; index += 1) {
    const clientId = decoding.readVarUint(decoder);
    const clock = decoding.readVarUint(decoder);
    const state = decoding.readVarString(decoder);
    out.push({ clientId, clock, state: state === "null" || state === "" ? null : state });
  }
  return out;
}

export function toBase64(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

export function fromBase64(value: string): Uint8Array {
  const binary = atob(value);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
  return bytes;
}
