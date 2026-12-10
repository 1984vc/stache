import { isDevelopment, type Env } from "../env";
import { tokenStub } from "../clients";
import { parseCookies } from "./session";
import { signViewGrant, verifyViewGrant, type ViewGrant, type ViewGrantKind } from "../../shared/view-grant";
import type { Identity } from "../../shared/types";

export { signViewGrant, verifyViewGrant, type ViewGrant, type ViewGrantKind };

export const VIEW_COOKIE_NAME = "stache-view";
/** Short-lived handoff token carried in the iframe's `/_open?t=…` URL. */
export const OPEN_GRANT_TTL_SECONDS = 120;
/** Stash-scoped cookie on the content origin so subresources load smoothly. */
export const VIEW_COOKIE_TTL_SECONDS = 60 * 60;

let cachedSecret: string | null = null;

export async function getSigningSecret(env: Env): Promise<string> {
  if (env.EMBED_SECRET) return env.EMBED_SECRET;
  if (cachedSecret) return cachedSecret;
  cachedSecret = await tokenStub(env).signingSecret();
  return cachedSecret;
}

export function serializeViewCookie(env: Env, stash: string, value: string, maxAge = VIEW_COOKIE_TTL_SECONDS): string {
  const secure = !isDevelopment(env);
  const parts = [
    `${VIEW_COOKIE_NAME}=${value}`,
    `Path=/s/${encodeURIComponent(stash)}/`,
    `Max-Age=${maxAge}`,
    "SameSite=Lax",
    "HttpOnly",
  ];
  if (secure) parts.push("Secure");
  return parts.join("; ");
}

export async function readViewCookie(request: Request, env: Env, stash: string): Promise<Identity | null> {
  const token = parseCookies(request.headers.get("cookie")).get(VIEW_COOKIE_NAME);
  if (!token) return null;
  const secret = await getSigningSecret(env);
  const grant = await verifyViewGrant(token, secret, "view", stash);
  return grant ? grant.identity : null;
}
