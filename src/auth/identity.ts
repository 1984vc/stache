import type { Env } from "../env";
import { getSession, parseCookies } from "./session";
import { sha256Hex, verifyToken } from "./jwt";
import { authMode } from "./google";
import { requestOrigin } from "../http";
import type { Identity } from "../../shared/types";
import type { TokenSummary } from "../durable/tokens";
import { tokenStub } from "../clients";

export type AuthVia = "cookie" | "bearer" | "dev" | null;

export interface AuthContext {
  identity: Identity | null;
  via: AuthVia;
}

function tokenStore(env: Env) {
  return tokenStub(env);
}

export async function authenticate(request: Request, env: Env): Promise<AuthContext> {
  const header = request.headers.get("authorization");
  if (header?.toLowerCase().startsWith("bearer ")) {
    const token = header.slice(7).trim();
    if (token.split(".").length === 3) {
      // Raw broker JWTs are a broker-mode credential. Google id_tokens are
      // audience-bound to the OAuth client and must not authenticate an API
      // request, even if one is presented as a bearer token.
      if (authMode(env) !== "broker") return { identity: null, via: null };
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
        };
      }
      return { identity: null, via: null };
    }
    if (token.startsWith("stache_")) {
      const found = await tokenStore(env).verify(await sha256Hex(token));
      if (!found) return { identity: null, via: null };
      return {
        identity: { sub: found.sub, email: found.email, roles: found.roles },
        via: "bearer",
      };
    }
    return { identity: null, via: null };
  }

  const identity = await getSession(request, env);
  if (!identity) return { identity: null, via: null };
  const isDev = Boolean(parseCookies(request.headers.get("cookie")).get("stache-session"));
  return { identity, via: isDev ? "dev" : "cookie" };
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
