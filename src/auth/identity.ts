import type { Env } from "../env";
import { getSession, parseCookies } from "./session";
import { sha256Hex, verifyToken } from "./jwt";
import { authMode } from "./google";
import { requestOrigin } from "../http";
import type { Identity } from "../../shared/types";
import type { OAuthGrantSummary, TokenSummary } from "../durable/tokens";
import { tokenStub } from "../clients";
import { scopeAllows, type OAuthScope } from "./oauth-core";

export type AuthVia = "cookie" | "bearer" | "dev" | null;

export interface AuthContext {
  identity: Identity | null;
  via: AuthVia;
  /** OAuth scopes granted to this bearer token, or null/undefined for full account access. */
  scope?: string | null;
  /** RFC 8707 audience bound to this token, or null/undefined for general API tokens. */
  audience?: string | null;
}

export interface AuthenticateOptions {
  /** Whether to fall back to browser session cookies when no Authorization header is sent. */
  allowCookie?: boolean;
  /**
   * Expected RFC 8707 audience URL (e.g. `<origin>/mcp`). When unset, tokens
   * bound to an audience (such as `stache_mcp_…`) are rejected.
   */
  expectedAudience?: string | null;
}

const UNAUTHENTICATED: AuthContext = { identity: null, via: null, scope: null, audience: null };

function tokenStore(env: Env) {
  return tokenStub(env);
}

export function hasScope(auth: AuthContext, required: OAuthScope): boolean {
  return scopeAllows(auth.scope ?? null, required);
}

export async function authenticate(
  request: Request,
  env: Env,
  options: AuthenticateOptions = {},
): Promise<AuthContext> {
  const allowCookie = options.allowCookie !== false;
  const expectedAudience = options.expectedAudience ?? null;

  const header = request.headers.get("authorization");
  if (header?.toLowerCase().startsWith("bearer ")) {
    const token = header.slice(7).trim();
    if (token.split(".").length === 3) {
      // Raw broker JWTs are a broker-mode credential. Google id_tokens are
      // audience-bound to the OAuth client and must not authenticate an API
      // request, even if one is presented as a bearer token.
      if (authMode(env) !== "broker") return UNAUTHENTICATED;
      const claims = await verifyToken(token, env, requestOrigin(request, env));
      if (claims) {
        return {
          identity: {
            sub: claims.sub,
            email: claims.email,
            name: claims.name,
            picture: claims.picture,
            roles: claims.roles ?? {},
          },
          via: "bearer",
          scope: null,
          audience: null,
        };
      }
      return UNAUTHENTICATED;
    }
    if (token.startsWith("stache_")) {
      const found = await tokenStore(env).verify(await sha256Hex(token));
      if (!found) return UNAUTHENTICATED;
      const tokenAudience = found.audience ?? null;
      if (tokenAudience !== null && tokenAudience !== expectedAudience) {
        return UNAUTHENTICATED;
      }
      return {
        identity: { sub: found.sub, email: found.email, roles: found.roles },
        via: "bearer",
        scope: found.scope ?? null,
        audience: tokenAudience,
      };
    }
    return UNAUTHENTICATED;
  }

  if (!allowCookie) return UNAUTHENTICATED;

  const identity = await getSession(request, env);
  if (!identity) return UNAUTHENTICATED;
  const isDev = Boolean(parseCookies(request.headers.get("cookie")).get("stache-session"));
  return { identity, via: isDev ? "dev" : "cookie", scope: null, audience: null };
}

export async function createToken(
  env: Env,
  identity: Identity,
  name: string,
  ttlSeconds?: number | null,
): Promise<{ token: string; summary: TokenSummary }> {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  const token = `stache_${btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "")}`;
  const id = await sha256Hex(token);
  const expiresAt =
    typeof ttlSeconds === "number" && ttlSeconds > 0 ? Date.now() + ttlSeconds * 1000 : null;
  const summary = await tokenStore(env).create({
    id,
    name: name.slice(0, 80) || "token",
    prefix: token.slice(0, 13),
    email: identity.email,
    sub: identity.sub,
    roles: identity.roles ?? {},
    expiresAt,
  });
  return { token, summary };
}

export function listTokens(env: Env, email: string): Promise<TokenSummary[]> {
  return tokenStore(env).list(email);
}

export function revokeToken(env: Env, email: string, id: string): Promise<boolean> {
  return tokenStore(env).revoke(id, email);
}

export function listOAuthGrants(env: Env, email: string): Promise<OAuthGrantSummary[]> {
  return tokenStore(env).listOAuthGrants(email);
}

export function revokeOAuthGrant(env: Env, email: string, grantId: string): Promise<boolean> {
  return tokenStore(env).revokeOAuthGrant(grantId, email);
}
