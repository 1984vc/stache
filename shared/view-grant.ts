import type { Identity } from "./types";

export type ViewGrantKind = "open" | "view";

export interface ViewGrant {
  v: 1;
  kind: ViewGrantKind;
  stash: string;
  identity: Identity;
  /** Epoch seconds. */
  exp: number;
}

function b64urlEncode(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function b64urlDecode(value: string): Uint8Array<ArrayBuffer> {
  const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((value.length + 3) % 4);
  const binary = atob(padded);
  const bytes = new Uint8Array(new ArrayBuffer(binary.length));
  for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
  return bytes;
}

async function importHmacKey(secret: string): Promise<CryptoKey> {
  return crypto.subtle.importKey(
    "raw",
    new TextEncoder().encode(secret),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign", "verify"],
  );
}

export async function signViewGrant(grant: ViewGrant, secret: string): Promise<string> {
  const payload = b64urlEncode(new TextEncoder().encode(JSON.stringify(grant)));
  const key = await importHmacKey(secret);
  const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(payload));
  return `${payload}.${b64urlEncode(new Uint8Array(sig))}`;
}

export async function verifyViewGrant(
  token: string,
  secret: string,
  expectedKind: ViewGrantKind,
  expectedStash?: string,
  nowMs = Date.now(),
): Promise<ViewGrant | null> {
  const dot = token.indexOf(".");
  if (dot <= 0 || dot === token.length - 1 || token.indexOf(".", dot + 1) !== -1) return null;

  const payload = token.slice(0, dot);
  const sigPart = token.slice(dot + 1);
  let sigBytes: Uint8Array<ArrayBuffer>;
  try {
    sigBytes = b64urlDecode(sigPart);
  } catch {
    return null;
  }

  const key = await importHmacKey(secret);
  const valid = await crypto.subtle.verify(
    "HMAC",
    key,
    sigBytes,
    new TextEncoder().encode(payload),
  );
  if (!valid) return null;

  let parsed: unknown;
  try {
    parsed = JSON.parse(new TextDecoder().decode(b64urlDecode(payload)));
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object") return null;
  const grant = parsed as Partial<ViewGrant>;
  if (grant.v !== 1 || grant.kind !== expectedKind) return null;
  if (typeof grant.stash !== "string" || !grant.stash) return null;
  if (expectedStash && grant.stash !== expectedStash) return null;
  if (typeof grant.exp !== "number" || grant.exp * 1000 <= nowMs) return null;
  if (!grant.identity || typeof grant.identity.email !== "string" || typeof grant.identity.sub !== "string") {
    return null;
  }
  return grant as ViewGrant;
}
