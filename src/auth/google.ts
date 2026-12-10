import type { Env } from "../env";
import type { Identity } from "../../shared/types";
import { globMatch, splitList } from "../../shared/permissions";
import { verifyJwtSignature, type Claims } from "./jwt";

export const GOOGLE_AUTHORIZE_URL = "https://accounts.google.com/o/oauth2/v2/auth";
export const GOOGLE_TOKEN_URL = "https://oauth2.googleapis.com/token";
export const GOOGLE_JWKS_URL = "https://www.googleapis.com/oauth2/v3/certs";

/** Google has used both spellings in `iss` over the years. */
const GOOGLE_ISSUERS = new Set(["accounts.google.com", "https://accounts.google.com"]);

export type AuthMode = "google" | "broker";

/**
 * `AUTH_MODE` wins. Otherwise a deployment that has Google credentials uses
 * Google, and everything else keeps the original broker contract.
 */
export function authMode(env: Env): AuthMode {
  const explicit = env.AUTH_MODE?.trim().toLowerCase();
  if (explicit === "google" || explicit === "broker") return explicit;
  if (env.GOOGLE_CLIENT_ID && env.GOOGLE_CLIENT_SECRET) return "google";
  return "broker";
}

export function googleConfigured(env: Env): boolean {
  return Boolean(env.GOOGLE_CLIENT_ID && env.GOOGLE_CLIENT_SECRET);
}

export function googleAuthorizeUrl(
  env: Env,
  options: { redirectUri: string; state: string; challenge: string; nonce: string },
): string {
  const url = new URL(GOOGLE_AUTHORIZE_URL);
  url.searchParams.set("client_id", env.GOOGLE_CLIENT_ID ?? "");
  url.searchParams.set("redirect_uri", options.redirectUri);
  url.searchParams.set("response_type", "code");
  url.searchParams.set("scope", "openid email profile");
  url.searchParams.set("state", options.state);
  url.searchParams.set("nonce", options.nonce);
  url.searchParams.set("code_challenge", options.challenge);
  url.searchParams.set("code_challenge_method", "S256");
  const hd = env.GOOGLE_HD?.trim();
  if (hd) url.searchParams.set("hd", hd);
  return url.toString();
}

export interface GoogleTokenResult {
  idToken: string;
  expiresIn: number;
}

/** Exchange an authorization code at Google's token endpoint. */
export async function exchangeGoogleCode(
  env: Env,
  options: { code: string; verifier: string; redirectUri: string },
): Promise<GoogleTokenResult | { error: string }> {
  let response: Response;
  try {
    response = await fetch(GOOGLE_TOKEN_URL, {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        code: options.code,
        redirect_uri: options.redirectUri,
        client_id: env.GOOGLE_CLIENT_ID ?? "",
        client_secret: env.GOOGLE_CLIENT_SECRET ?? "",
        code_verifier: options.verifier,
      }),
    });
  } catch {
    return { error: "Could not reach Google to exchange the code." };
  }

  if (!response.ok) {
    const detail = await response.text().catch(() => "");
    console.error("google token exchange failed", response.status, detail.slice(0, 300));
    return { error: "Google rejected the sign-in code. Start again." };
  }

  const body = (await response.json().catch(() => null)) as
    | { id_token?: string; expires_in?: number }
    | null;
  if (!body?.id_token) return { error: "Google returned no identity token." };

  const expiresIn =
    typeof body.expires_in === "number" && body.expires_in > 0 ? body.expires_in : 3600;
  return { idToken: body.id_token, expiresIn };
}

export function emailVerified(claims: Claims): boolean {
  return claims.email_verified === true || claims.email_verified === "true";
}

/**
 * Turn a verified Google `id_token` into a stache identity, applying the
 * deployment's sign-in policy:
 *
 * - `GOOGLE_HD` restricts sign-in to one Google Workspace domain.
 * - `SIGNIN_EMAILS` (globs, comma-separated) restricts it to listed addresses.
 *
 * Both default to "any verified Google account", which is why a private
 * deployment should normally set one of them.
 */
export function googleIdentity(
  claims: Claims,
  env: Env,
  options: { expectedNonce?: string } = {},
): { identity: Identity } | { error: string } {
  if (!GOOGLE_ISSUERS.has(claims.iss)) return { error: "The identity token has the wrong issuer." };
  if (claims.aud !== env.GOOGLE_CLIENT_ID) return { error: "The identity token has the wrong audience." };
  if (!claims.sub) return { error: "The identity token has no subject." };
  if (typeof claims.email !== "string" || !claims.email.includes("@")) {
    return { error: "Google did not return an email address." };
  }
  if (!emailVerified(claims)) {
    return { error: "That Google address is not verified." };
  }
  if (options.expectedNonce && claims.nonce !== options.expectedNonce) {
    return { error: "The identity token did not match this sign-in attempt." };
  }

  const hd = env.GOOGLE_HD?.trim().toLowerCase();
  if (hd && (claims.hd ?? "").toLowerCase() !== hd) {
    return { error: `Sign-in is limited to @${env.GOOGLE_HD?.trim()}.` };
  }

  const allowed = splitList(env.SIGNIN_EMAILS);
  if (allowed.length > 0 && !allowed.some((pattern) => globMatch(pattern, claims.email))) {
    return { error: `${claims.email} is not allowed to sign in here.` };
  }

  const identity: Identity = {
    sub: claims.sub,
    email: claims.email,
    name: claims.name,
    picture: claims.picture,
    // Google id_tokens carry no app roles. Admin comes from ADMIN_EMAILS;
    // per-stash role rules need the broker mode or an email rule instead.
    roles: {},
  };
  return { identity };
}

/**
 * Verify a Google id_token against Google's published keys. Returns the raw
 * claims; pair this with `googleIdentity` for the deployment's policy.
 */
export async function verifyGoogleIdToken(token: string, env: Env): Promise<Claims | null> {
  if (!env.GOOGLE_CLIENT_ID) return null;
  const claims = await verifyJwtSignature(token, GOOGLE_JWKS_URL, ["RS256"]);
  if (!claims) return null;
  if (!GOOGLE_ISSUERS.has(claims.iss)) return null;
  if (claims.aud !== env.GOOGLE_CLIENT_ID) return null;
  if (claims.exp <= Math.floor(Date.now() / 1000)) return null;
  return claims;
}
