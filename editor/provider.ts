/**
 * Yjs provider for a stache collaboration room.
 *
 * Speaks the protocol in `protocol.ts` over a plain `WebSocket` to
 * `/api/staches/<name>/collab`. It deliberately implements only what the editor
 * needs: sync, awareness relay, seeding, and debounced markdown snapshots.
 */
import * as Y from "yjs";
import * as encoding from "lib0/encoding";
import * as decoding from "lib0/decoding";
import * as syncProtocol from "y-protocols/sync";
import * as awarenessProtocol from "y-protocols/awareness";
import {
  MESSAGE_AWARENESS,
  MESSAGE_SYNC,
  encodeAwareness,
  encodeSyncStep1,
  encodeUpdate,
  fromBase64,
  toBase64,
  type HelloMessage,
  type ServerControl,
} from "./protocol";

export type ProviderStatus =
  | "connecting"
  | "synced"
  | "offline"
  | "error"
  | "saved"
  | "dirty";

export interface ProviderOptions {
  url: string;
  doc: Y.Doc;
  awareness: awarenessProtocol.Awareness;
  onStatus?: (status: ProviderStatus, detail?: string) => void;
  /** Fires once the server says this connection is the one that may seed. */
  onSeed?: (hello: HelloMessage) => void;
  /** Fires when the `.md` in R2 was replaced by a CLI/API push. */
  onExternalUpdate?: () => void;
  /** Fires after a save round-trip. */
  onSaved?: (buildId: string) => void;
}

const SNAPSHOT_DEBOUNCE_MS = 1800;
const RECONNECT_MIN_MS = 500;
const RECONNECT_MAX_MS = 8000;

export class StacheCollabProvider {
  private socket: WebSocket | null = null;
  private closed = false;
  private attempts = 0;
  private reconnectTimer: number | null = null;
  private snapshotTimer: number | null = null;
  private pendingSnapshot: string | null = null;
  private lastSentDigest = "";
  private hello: HelloMessage | null = null;

  constructor(private readonly options: ProviderOptions) {
    this.options.doc.on("update", this.handleDocUpdate);
    this.attachAwareness();
    this.connect();
  }

  get ready(): boolean {
    return this.hello !== null;
  }

  get isSeeded(): boolean {
    return Boolean(this.hello?.seeded);
  }

  /** The `.md` body handed to this client for seeding, if it was chosen. */
  get seedMarkdown(): string | null {
    return this.hello?.markdown ?? null;
  }

  private attachAwareness(): void {
    this.options.awareness.on("update", this.handleAwarenessUpdate);
  }

  private handleDocUpdate = (update: Uint8Array, origin: unknown): void => {
    // Remote updates arrive already applied; only local edits are sent on and
    // snapshotted. That also stops a freshly seeded document from immediately
    // rewriting its own R2 object.
    if (origin === this) return;
    if (!this.canSendUpdates) return;
    this.hasLocalEdits = true;
    if (this.socket && this.socket.readyState === WebSocket.OPEN) {
      this.socket.send(encodeUpdate(update));
    }
    this.scheduleSnapshot();
  };

  private get canSendUpdates(): boolean {
    return Boolean(this.hello?.seeded) || this.seedSent;
  }

  private handleAwarenessUpdate = (
    changes: { added: number[]; updated: number[]; removed: number[] },
    origin: unknown,
  ): void => {
    if (origin === "remote") return;
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return;
    const ids = [...changes.added, ...changes.updated, ...changes.removed];
    if (ids.length === 0) return;
    this.socket.send(encodeAwareness(this.options.awareness, ids));
  };

  private connect(): void {
    if (this.closed) return;

    // A page served over https cannot open a plain ws:// socket: the browser
    // blocks it as mixed content, the socket never opens, and the editor sits
    // empty at "Reconnecting". Always follow the page's own security.
    let target: URL;
    try {
      target = new URL(this.options.url, window.location.href);
    } catch {
      this.options.onStatus?.("error", "That collaboration URL is not valid.");
      return;
    }
    const pageIsSecure = window.location.protocol === "https:";
    const wantsSecure =
      pageIsSecure || target.protocol === "https:" || target.protocol === "wss:";
    target.protocol = wantsSecure ? "wss:" : "ws:";

    this.options.onStatus?.("connecting");
    let socket: WebSocket;
    try {
      socket = new WebSocket(target.toString());
    } catch {
      this.scheduleReconnect();
      return;
    }
    socket.binaryType = "arraybuffer";
    this.socket = socket;

    socket.onopen = () => {
      this.attempts = 0;
      this.sendSyncStep1();
      // The local user's awareness state was set before the socket opened.
      this.socket?.send(
        encodeAwareness(this.options.awareness, [this.options.awareness.clientID]),
      );
    };
    socket.onmessage = (event) => this.receive(event.data);
    socket.onclose = () => {
      this.socket = null;
      if (this.closed) return;
      this.options.onStatus?.("offline");
      this.scheduleReconnect();
    };
    socket.onerror = () => {
      this.options.onStatus?.("offline");
    };
  }

  private scheduleReconnect(): void {
    if (this.closed || this.reconnectTimer !== null) return;
    const delay = Math.min(RECONNECT_MAX_MS, RECONNECT_MIN_MS * 2 ** this.attempts);
    this.attempts += 1;
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = null;
      this.connect();
    }, delay);
  }

  private sendSyncStep1(): void {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return;
    this.socket.send(encodeSyncStep1(this.options.doc));
  }

  private receive(data: unknown): void {
    if (typeof data === "string") {
      this.receiveControl(data);
      return;
    }
    const bytes =
      data instanceof ArrayBuffer
        ? new Uint8Array(data)
        : data instanceof Uint8Array
          ? data
          : null;
    if (!bytes) return;

    const decoder = decoding.createDecoder(bytes);
    const messageType = decoding.readVarUint(decoder);
    if (messageType === MESSAGE_SYNC) {
      const encoder = encoding.createEncoder();
      encoding.writeVarUint(encoder, MESSAGE_SYNC);
      syncProtocol.readSyncMessage(decoder, encoder, this.options.doc, this);
      if (encoding.length(encoder) > 1 && this.socket?.readyState === WebSocket.OPEN) {
        this.socket.send(encoding.toUint8Array(encoder));
      }
      if (!this.syncedOnce) {
        this.syncedOnce = true;
        this.options.onStatus?.(this.isSeeded ? "synced" : "connecting");
      }
      return;
    }
    if (messageType === MESSAGE_AWARENESS) {
      const payload = decoding.readVarUint8Array(decoder);
      awarenessProtocol.applyAwarenessUpdate(this.options.awareness, payload, "remote");
    }
  }

  private syncedOnce = false;
  private seedSent = false;
  private hasLocalEdits = false;

  private receiveControl(raw: string): void {
    let msg: ServerControl;
    try {
      msg = JSON.parse(raw) as ServerControl;
    } catch {
      return;
    }
    switch (msg.type) {
      case "hello":
        this.hello = msg;
        this.options.onStatus?.("connecting");
        if (msg.canSeed) this.options.onSeed?.(msg);
        if (msg.seeded) this.syncedOnce = true;
        break;
      case "seeded":
        if (this.hello) this.hello.seeded = true;
        this.syncedOnce = true;
        this.options.onStatus?.("synced");
        break;
      case "saved":
        this.options.onStatus?.("saved");
        this.options.onSaved?.(msg.buildId);
        break;
      case "external_update":
        this.options.onExternalUpdate?.();
        break;
      case "error":
        this.options.onStatus?.("error", msg.message);
        break;
      default:
        break;
    }
  }

  /** Tell the server this client has built the initial Yjs document. */
  sendSeed(update: Uint8Array, sourceSha: string): void {
    this.seedSent = true;
    this.sendControl({ type: "seed", update: toBase64(update), sourceSha });
  }

  private scheduleSnapshot(): void {
    this.snapshotTimer = window.setTimeout(() => {
      this.snapshotTimer = null;
      this.flushSnapshot();
    }, SNAPSHOT_DEBOUNCE_MS);
    this.options.onStatus?.("dirty");
  }

  private flushSnapshot(): void {
    if (this.pendingSnapshot === null) return;
    const markdown = this.pendingSnapshot;
    this.pendingSnapshot = null;
    this.sendControl({ type: "snapshot", markdown, digest: digestOf(markdown) });
  }

  /**
   * Queue the current markdown for saving. Identical content is skipped so two
   * tabs editing the same document do not fight over the draft row.
   */
  queueSnapshot(markdown: string): void {
    // `editor.onUpdate` also fires for remote and seed-time renders; only
    // snapshots triggered by this client's own edits are worth writing.
    if (!this.hasLocalEdits) return;
    const digest = digestOf(markdown);
    if (digest === this.lastSentDigest) return;
    this.lastSentDigest = digest;
    this.pendingSnapshot = markdown;
    if (this.snapshotTimer === null) {
      this.snapshotTimer = window.setTimeout(() => {
        this.snapshotTimer = null;
        this.flushSnapshot();
      }, SNAPSHOT_DEBOUNCE_MS);
    }
    this.options.onStatus?.("dirty");
  }

  /** Force the pending markdown out and ask the server to write R2 now. */
  async flush(): Promise<void> {
    if (this.snapshotTimer !== null) {
      window.clearTimeout(this.snapshotTimer);
      this.snapshotTimer = null;
    }
    this.flushSnapshot();
    this.sendControl({ type: "flush" });
    await new Promise((resolve) => window.setTimeout(resolve, 250));
  }

  private sendControl(message: Record<string, unknown>): void {
    if (!this.socket || this.socket.readyState !== WebSocket.OPEN) return;
    this.socket.send(JSON.stringify(message));
  }

  destroy(): void {
    this.closed = true;
    if (this.reconnectTimer !== null) window.clearTimeout(this.reconnectTimer);
    if (this.snapshotTimer !== null) window.clearTimeout(this.snapshotTimer);
    this.options.doc.off("update", this.handleDocUpdate);
    this.options.awareness.off("update", this.handleAwarenessUpdate);
    try {
      this.socket?.close();
    } catch {
      /* already gone */
    }
  }
}

export function digestOf(value: string): string {
  // Cheap, stable, non-cryptographic digest is enough to dedupe snapshots.
  let hash = 0x811c9dc5;
  for (let index = 0; index < value.length; index += 1) {
    hash ^= value.charCodeAt(index);
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return `${value.length.toString(36)}-${hash.toString(36)}`;
}

export { fromBase64 };
