import type { Env } from "../env";

export interface Claims {
  iss: string;
  aud: string;
  sub: string;
  email: string;
  email_verified?: boolean;
  name?: string;
  picture?: string;
  provider?: string;
  amr?: string[];
  roles?: Record<string, boolean>;
  nonce?: string;
  iat: number;
  exp: number;
  jti?: string;
}

export function b64urlDecode(value: string): Uint8Array {
  const normalized = value.replace(/-/g, "+").replace(/_/g, "/");
  const padded = normalized + "=".repeat((4 - (normalized.length % 4)) % 4);
  const binary = atob(padded);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

export function b64urlEncode(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

export async function sha256Bytes(value: string | Uint8Array): Promise<Uint8Array> {
  const data = typeof value === "string" ? new TextEncoder().encode(value) : value;
  return new Uint8Array(await crypto.subtle.digest("SHA-256", data));
}

export async function sha256Hex(value: string | Uint8Array): Promise<string> {
  const bytes = await sha256Bytes(value);
  return [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

interface JwksCache {
  at: number;
  keys: Map<string, CryptoKey>;
}

const JWKS_TTL_MS = 60 * 60 * 1000;
let jwksCache: JwksCache | null = null;
let jwksInflight: Promise<JwksCache> | null = null;

async function loadJwks(env: Env, force = false): Promise<JwksCache> {
  if (!force && jwksCache && Date.now() - jwksCache.at < JWKS_TTL_MS) return jwksCache;
  if (jwksInflight) return jwksInflight;

  jwksInflight = (async () => {
    const response = await fetch(new URL("/.well-known/jwks.json", env.AUTH_URL), {
      headers: { accept: "application/json" },
    });
    if (!response.ok) throw new Error(`jwks fetch failed: ${response.status}`);
    const body = (await response.json()) as { keys?: (JsonWebKey & { kid?: string })[] };
    const keys = new Map<string, CryptoKey>();
    for (const jwk of body.keys ?? []) {
      if (!jwk.kid) continue;
      const key = await crypto.subtle.importKey(
        "jwk",
        jwk,
        { name: "ECDSA", namedCurve: "P-256" },
        false,
        ["verify"],
      );
      keys.set(jwk.kid, key);
    }
    if (keys.size === 0) throw new Error("jwks has no usable keys");
    jwksCache = { at: Date.now(), keys };
    return jwksCache;
  })();

  try {
    return await jwksInflight;
  } finally {
    jwksInflight = null;
  }
}

interface VerifyCacheEntry {
  claims: Claims;
}

const verifyCache = new Map<string, VerifyCacheEntry>();
const VERIFY_CACHE_LIMIT = 200;

function cacheVerified(token: string, claims: Claims): void {
  if (verifyCache.size >= VERIFY_CACHE_LIMIT) {
    const oldest = verifyCache.keys().next().value;
    if (oldest !== undefined) verifyCache.delete(oldest);
  }
  verifyCache.set(token, { claims });
}

function cacheGet(token: string): Claims | null {
  const hit = verifyCache.get(token);
  if (!hit) return null;
  if (hit.claims.exp * 1000 <= Date.now()) {
    verifyCache.delete(token);
    return null;
  }
  return hit.claims;
}

async function verifySignature(token: string, env: Env): Promise<Claims | null> {
  const parts = token.split(".");
  if (parts.length !== 3) return null;
  const [headerPart, payloadPart, signaturePart] = parts as [string, string, string];

  let header: { alg?: string; kid?: string };
  try {
    header = JSON.parse(new TextDecoder().decode(b64urlDecode(headerPart))) as typeof header;
  } catch {
    return null;
  }
  if (header.alg !== "ES256" || !header.kid) return null;

  const signature = b64urlDecode(signaturePart);
  const signed = new TextEncoder().encode(`${headerPart}.${payloadPart}`);

  let jwks = await loadJwks(env);
  let key = jwks.keys.get(header.kid);
  if (!key) {
    // Key rotation: refetch once before giving up.
    jwks = await loadJwks(env, true);
    key = jwks.keys.get(header.kid);
  }
  if (!key) return null;

  const valid = await crypto.subtle.verify(
    { name: "ECDSA", hash: "SHA-256" },
    key,
    signature,
    signed,
  );
  if (!valid) return null;

  let claims: Claims;
  try {
    claims = JSON.parse(new TextDecoder().decode(b64urlDecode(payloadPart))) as Claims;
  } catch {
    return null;
  }
  return claims;
}

/**
 * Verify a broker JWT locally. `expectedAud` must be this deployment's own
 * origin; the broker derives `aud` from the validated callback URL.
 */
export async function verifyToken(
  token: string,
  env: Env,
  expectedAud: string,
): Promise<Claims | null> {
  if (!token || token.length > 4096) return null;

  const cached = cacheGet(token);
  if (cached) {
    if (cached.aud !== expectedAud || cached.iss !== env.AUTH_ISSUER) return null;
    return cached;
  }

  let claims: Claims;
  try {
    const verified = await verifySignature(token, env);
    if (!verified) return null;
    claims = verified;
  } catch (error) {
    console.error("jwt verify failed", error instanceof Error ? error.message : error);
    return null;
  }

  const now = Math.floor(Date.now() / 1000);
  if (claims.iss !== env.AUTH_ISSUER) return null;
  if (claims.aud !== expectedAud) return null;
  if (typeof claims.exp !== "number" || claims.exp <= now) return null;
  if (!claims.sub || typeof claims.email !== "string" || !claims.email.includes("@")) return null;

  cacheVerified(token, claims);
  return claims;
}
