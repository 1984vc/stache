import { b64urlEncode, sha256Bytes } from "./jwt";

export const OAUTH_SCOPES = ["stache:read", "stache:write"] as const;
export type OAuthScope = (typeof OAUTH_SCOPES)[number];
export const DEFAULT_OAUTH_SCOPE = "stache:read stache:write";

const BLOCKED_SCHEMES = new Set([
  "javascript:",
  "data:",
  "vbscript:",
  "file:",
  "blob:",
  "about:",
  "ftp:",
  "mailto:",
  "tel:",
]);

const LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "::1", "[::1]"]);
const VERIFIER_RE = /^[A-Za-z0-9._~-]{43,128}$/;
const CHALLENGE_RE = /^[A-Za-z0-9_-]{43,128}$/;

export function mcpResourceUrl(origin: string): string {
  return `${origin.replace(/\/+$/, "")}/mcp`;
}

/**
 * Validate an OAuth 2.1 / RFC 8252 redirect URI.
 *
 * Allows:
 * - `https://` web callbacks (Claude.ai, web agents, etc.)
 * - `http://127.0.0.1`, `http://localhost`, `http://[::1]` loopback callbacks
 *   for native CLIs and editors (Claude Code, OpenCode, Codex, Cursor)
 * - safe custom app schemes (e.g. `cursor://`, `vscode://`, `claude://`)
 *
 * Refuses fragments, control characters, non-loopback `http://`, and
 * script/file schemes.
 */
export function validateRedirectUri(raw: unknown): string | null {
  if (typeof raw !== "string") return null;
  const value = raw.trim();
  if (!value || value.length > 1024) return null;
  if (/[\u0000-\u001f\u007f\s#]/.test(value)) return null;

  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return null;
  }

  const protocol = url.protocol.toLowerCase();
  if (BLOCKED_SCHEMES.has(protocol)) return null;

  if (protocol === "https:") {
    if (!url.hostname) return null;
    return value;
  }

  if (protocol === "http:") {
    if (!LOOPBACK_HOSTS.has(url.hostname.toLowerCase())) return null;
    return value;
  }

  // RFC 8252 custom private-use URI scheme (e.g. cursor://..., vscode://...).
  if (/^[a-z][a-z0-9+.-]*:$/.test(protocol)) {
    return value;
  }
  return null;
}

/**
 * Normalize an OAuth `scope` parameter into stache's canonical scope string.
 * Returns `null` only for malformed characters/length.
 */
export function normalizeRequestedScope(raw: string | null | undefined): string | null {
  if (raw === null || raw === undefined || raw.trim() === "") {
    return DEFAULT_OAUTH_SCOPE;
  }
  if (raw.length > 256 || /[\u0000-\u001f\u007f]/.test(raw)) return null;

  const requested = new Set(raw.trim().split(/\s+/).filter(Boolean));
  const hasRead = requested.has("stache:read");
  const hasWrite = requested.has("stache:write");

  if (hasWrite) return "stache:read stache:write";
  if (hasRead) return "stache:read";
  // Clients that send a generic scope (like `openid` or `mcp`) still get the
  // default scope, and live server permissions remain the real boundary.
  return DEFAULT_OAUTH_SCOPE;
}

/**
 * Validate an RFC 8707 `resource` indicator against this server's `/mcp`
 * endpoint. Accepts `<origin>/mcp` (with optional trailing slash) or `<origin>`
 * and normalizes both to `<origin>/mcp`.
 */
export function validateResourceIndicator(
  raw: string | null | undefined,
  origin: string,
): string | null {
  const canonical = mcpResourceUrl(origin);
  if (raw === null || raw === undefined || raw.trim() === "") return canonical;
  const value = raw.trim();
  if (value.length > 512 || value.includes("#")) return null;

  let parsed: URL;
  let expected: URL;
  try {
    parsed = new URL(value);
    expected = new URL(canonical);
  } catch {
    return null;
  }

  if (parsed.origin !== expected.origin) return null;
  const pathname = parsed.pathname.replace(/\/+$/, "");
  if (pathname === "" || pathname === "/mcp") return canonical;
  return null;
}

export function isValidCodeChallenge(value: string | null | undefined): value is string {
  return typeof value === "string" && CHALLENGE_RE.test(value);
}

export function isValidCodeVerifier(value: string | null | undefined): value is string {
  return typeof value === "string" && VERIFIER_RE.test(value);
}

export async function pkceChallengeS256(verifier: string): Promise<string> {
  return b64urlEncode(await sha256Bytes(verifier));
}

export function constantTimeEqual(a: string, b: string): boolean {
  const left = new TextEncoder().encode(a);
  const right = new TextEncoder().encode(b);
  if (left.byteLength !== right.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < left.byteLength; i += 1) {
    diff |= (left[i] ?? 0) ^ (right[i] ?? 0);
  }
  return diff === 0;
}

/** Decode RFC 6749 §2.3.1 `Authorization: Basic` client credentials. */
export function parseBasicAuth(
  header: string | null,
): { clientId: string; clientSecret: string } | null {
  if (!header || !header.toLowerCase().startsWith("basic ")) return null;
  const encoded = header.slice(6).trim();
  if (!encoded) return null;
  let decoded: string;
  try {
    decoded = atob(encoded);
  } catch {
    return null;
  }
  const colon = decoded.indexOf(":");
  if (colon < 0) return null;
  const rawId = decoded.slice(0, colon);
  const rawSecret = decoded.slice(colon + 1);
  const decodeForm = (value: string): string => {
    try {
      return decodeURIComponent(value.replace(/\+/g, " "));
    } catch {
      return value;
    }
  };
  return { clientId: decodeForm(rawId), clientSecret: decodeForm(rawSecret) };
}

export function defaultClientName(redirectUris: string[]): string {
  const first = redirectUris[0];
  if (!first) return "MCP client";
  try {
    const url = new URL(first);
    if (url.protocol === "https:") return url.hostname;
    if (url.protocol === "http:") return `Local client (${url.host})`;
    return `${url.protocol.replace(/:$/, "")} client`;
  } catch {
    return "MCP client";
  }
}

export function scopeAllows(scope: string | null, required: OAuthScope): boolean {
  if (scope === null) return true;
  const parts = scope.split(/\s+/).filter(Boolean);
  if (required === "stache:read") {
    return parts.includes("stache:read") || parts.includes("stache:write");
  }
  return parts.includes(required);
}
