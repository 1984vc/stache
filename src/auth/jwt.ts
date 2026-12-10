import type { Env } from "../env";

export interface Claims {
  iss: string;
  aud: string;
  sub: string;
  email: string;
  email_verified?: boolean | string;
  name?: string;
  picture?: string;
  provider?: string;
  amr?: string[];
  roles?: Record<string, boolean>;
  /** Google Workspace hosted-domain claim, when the account belongs to one. */
  hd?: string;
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

const JWKS_TTL_MS = 60 * 60 * 1000;

interface JwksKey {
  key: CryptoKey;
  alg: "ES256" | "RS256";
}

interface JwksCache {
  at: number;
  keys: Map<string, JwksKey>;
}

const jwksCaches = new Map<string, JwksCache>();
const jwksInflight = new Map<string, Promise<JwksCache>>();

async function importJwk(jwk: JsonWebKey & { kid?: string; alg?: string }): Promise<JwksKey | null> {
  // The broker signs with ES256; Google signs id_tokens with RS256.
  if (jwk.kty === "EC") {
    try {
      const key = await crypto.subtle.importKey(
        "jwk",
        jwk,
        { name: "ECDSA", namedCurve: "P-256" },
        false,
        ["verify"],
      );
      return { key, alg: "ES256" };
    } catch {
      return null;
    }
  }
  if (jwk.kty === "RSA") {
    try {
      const key = await crypto.subtle.importKey(
        "jwk",
        jwk,
        { name: "RSASSA-PKCS1-v1_5", hash: "SHA-256" },
        false,
        ["verify"],
      );
      return { key, alg: "RS256" };
    } catch {
      return null;
    }
  }
  return null;
}

async function loadJwks(url: string, force = false): Promise<JwksCache> {
  const cached = jwksCaches.get(url);
  if (!force && cached && Date.now() - cached.at < JWKS_TTL_MS) return cached;
  const inflight = jwksInflight.get(url);
  if (inflight) return inflight;

  const pending = (async () => {
    const response = await fetch(url, { headers: { accept: "application/json" } });
    if (!response.ok) throw new Error(`jwks fetch failed: ${response.status}`);
    const body = (await response.json()) as { keys?: (JsonWebKey & { kid?: string })[] };
    const keys = new Map<string, JwksKey>();
    for (const jwk of body.keys ?? []) {
      if (!jwk.kid) continue;
      const imported = await importJwk(jwk);
      if (imported) keys.set(jwk.kid, imported);
    }
    if (keys.size === 0) throw new Error("jwks has no usable keys");
    const cache = { at: Date.now(), keys };
    jwksCaches.set(url, cache);
    return cache;
  })();

  jwksInflight.set(url, pending);
  try {
    return await pending;
  } finally {
    jwksInflight.delete(url);
  }
}

interface VerifyCacheEntry {
  claims: Claims;
}

const verifyCache = new Map<string, VerifyCacheEntry>();
const VERIFY_CACHE_LIMIT = 200;

function cacheVerified(cacheKey: string, claims: Claims): void {
  if (verifyCache.size >= VERIFY_CACHE_LIMIT) {
    const oldest = verifyCache.keys().next().value;
    if (oldest !== undefined) verifyCache.delete(oldest);
  }
  verifyCache.set(cacheKey, { claims });
}

function cacheGet(cacheKey: string): Claims | null {
  const hit = verifyCache.get(cacheKey);
  if (!hit) return null;
  if (hit.claims.exp * 1000 <= Date.now()) {
    verifyCache.delete(cacheKey);
    return null;
  }
  return hit.claims;
}



/**
 * Verify a compact JWT against a JWKS endpoint and return its claims, without
 * applying issuer/audience policy. Callers decide what a token is allowed to
 * mean, which keeps one signature/caching path for both the broker (ES256) and
 * Google (RS256).
 */
export async function verifyJwtSignature(
  token: string,
  jwksUrl: string,
  allowedAlgorithms: JwksKey["alg"][],
): Promise<Claims | null> {
  if (!token || token.length > 8192) return null;
  const cacheKey = `${jwksUrl}|${allowedAlgorithms.join(",")}\n${token}`;

  const cached = cacheGet(cacheKey);
  if (cached) return cached;

  const parts = token.split(".");
  if (parts.length !== 3) return null;
  const [headerPart, payloadPart, signaturePart] = parts as [string, string, string];

  let header: { alg?: string; kid?: string };
  try {
    header = JSON.parse(new TextDecoder().decode(b64urlDecode(headerPart))) as typeof header;
  } catch {
    return null;
  }
  if (!header.alg || !header.kid) return null;
  if (!allowedAlgorithms.includes(header.alg as JwksKey["alg"])) return null;

  const signature = b64urlDecode(signaturePart);
  const signed = new TextEncoder().encode(`${headerPart}.${payloadPart}`);

  let jwks: JwksCache;
  try {
    jwks = await loadJwks(jwksUrl);
    let key = jwks.keys.get(header.kid);
    if (!key) {
      // Key rotation: refetch once before giving up.
      jwks = await loadJwks(jwksUrl, true);
      key = jwks.keys.get(header.kid);
    }
    if (!key || key.alg !== header.alg) return null;

    const params =
      key.alg === "ES256"
        ? ({ name: "ECDSA", hash: "SHA-256" } as const)
        : ({ name: "RSASSA-PKCS1-v1_5" } as const);
    const valid = await crypto.subtle.verify(params, key.key, signature, signed);
    if (!valid) return null;
  } catch (error) {
    console.error("jwks verify failed", error instanceof Error ? error.message : error);
    return null;
  }

  let claims: Claims;
  try {
    claims = JSON.parse(new TextDecoder().decode(b64urlDecode(payloadPart))) as Claims;
  } catch {
    return null;
  }
  if (typeof claims.exp !== "number" || claims.exp * 1000 <= Date.now()) return null;

  cacheVerified(cacheKey, claims);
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
  if (!env.AUTH_URL) return null;
  const claims = await verifyJwtSignature(
    token,
    new URL("/.well-known/jwks.json", env.AUTH_URL).toString(),
    ["ES256"],
  );
  if (!claims) return null;

  const now = Math.floor(Date.now() / 1000);
  if (claims.iss !== env.AUTH_ISSUER) return null;
  if (claims.aud !== expectedAud) return null;
  if (claims.exp <= now) return null;
  if (!claims.sub || typeof claims.email !== "string" || !claims.email.includes("@")) return null;
  return claims;
}

/** Test-only: drop cached JWKS documents and verified tokens. */
export function __resetJwtCaches(): void {
  jwksCaches.clear();
  jwksInflight.clear();
  verifyCache.clear();
}
