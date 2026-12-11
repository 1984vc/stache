import { isDevelopment, type Env } from "../env";
import { redirect, requestOrigin } from "../http";
import { errorPage } from "../pages/error";
import { b64urlDecode, b64urlEncode, sha256Bytes, verifyToken } from "./jwt";
import {
  authMode,
  exchangeGoogleCode,
  googleAuthorizeUrl,
  googleConfigured,
  googleIdentity,
  verifyGoogleIdToken,
} from "./google";
import type { Identity } from "../../shared/types";
import { ensurePersonalSpace } from "../spaces";
import { tokenStub } from "../clients";

const FLOW_MAX_AGE = 600;
/** Browser sign-in lasts a month; the cookie is an opaque server-side session. */
const SESSION_MAX_AGE = 30 * 24 * 60 * 60;
const SESSION_PREFIX = "stache_sess_";

export function sessionCookieName(env: Env): string {
  return isDevelopment(env) ? "stache-session" : "__Host-stache-session";
}

export function flowCookieName(env: Env): string {
  return isDevelopment(env) ? "stache-flow" : "__Host-stache-flow";
}

export function parseCookies(header: string | null): Map<string, string> {
  const cookies = new Map<string, string>();
  if (!header) return cookies;
  for (const part of header.split(";")) {
    const index = part.indexOf("=");
    if (index < 0) continue;
    const name = part.slice(0, index).trim();
    const value = part.slice(index + 1).trim();
    if (name) cookies.set(name, value);
  }
  return cookies;
}

export function serializeCookie(
  env: Env,
  name: string,
  value: string,
  options: { maxAge?: number; httpOnly?: boolean } = {},
): string {
  const secure = !isDevelopment(env);
  const parts = [
    `${name}=${value}`,
    "Path=/",
    `Max-Age=${options.maxAge ?? SESSION_MAX_AGE}`,
    "SameSite=Lax",
  ];
  if (options.httpOnly !== false) parts.push("HttpOnly");
  if (secure) parts.push("Secure");
  return parts.join("; ");
}

export function clearCookie(env: Env, name: string): string {
  return serializeCookie(env, name, "", { maxAge: 0 });
}

interface DevSession {
  kind: "dev";
  exp: number;
  identity: Identity;
}

function readDevSession(token: string): Identity | null {
  try {
    const parsed = JSON.parse(new TextDecoder().decode(b64urlDecode(token))) as DevSession;
    if (parsed.kind !== "dev" || typeof parsed.exp !== "number") return null;
    if (parsed.exp * 1000 <= Date.now()) return null;
    return parsed.identity;
  } catch {
    return null;
  }
}

export async function getSession(request: Request, env: Env): Promise<Identity | null> {
  const token = parseCookies(request.headers.get("cookie")).get(sessionCookieName(env));
  if (!token) return null;

  // New sessions are opaque ids backed by TokenStore; the provider token never
  // reaches the browser. The fallback below keeps pre-upgrade cookies working
  // until they expire.
  if (token.startsWith(SESSION_PREFIX)) {
    const id = token.slice(SESSION_PREFIX.length);
    try {
      return await tokenStub(env).getWebSession(id);
    } catch (error) {
      console.error("session lookup failed", error instanceof Error ? error.message : error);
      return null;
    }
  }

  if (isDevelopment(env) && env.DEV_AUTH === "1") {
    const dev = readDevSession(token);
    if (dev) return dev;
  }

  if (authMode(env) === "google") {
    const claims = await verifyGoogleIdToken(token, env);
    if (!claims) return null;
    const result = googleIdentity(claims, env);
    return "identity" in result ? result.identity : null;
  }

  const claims = await verifyToken(token, env, requestOrigin(request, env));
  if (!claims) return null;
  return {
    sub: claims.sub,
    email: claims.email,
    name: claims.name,
    picture: claims.picture,
    roles: claims.roles ?? {},
  };
}

/** Only ever redirect to a path on this origin. */
export function sanitizeNext(value: string | null | undefined): string | null {
  if (!value) return null;
  if (value.length > 512) return null;
  if (!value.startsWith("/") || value.startsWith("//")) return null;
  if (value.startsWith("/auth/") || value.startsWith("/dev/")) return null;
  if (/[\u0000-\u001f\\]/.test(value)) return null;
  return value;
}

function challengeFor(verifier: string): Promise<string> {
  return sha256Bytes(verifier).then(b64urlEncode);
}

function randomToken(): string {
  return b64urlEncode(crypto.getRandomValues(new Uint8Array(32)));
}

function encodeFlow(flow: Flow): string {
  return b64urlEncode(new TextEncoder().encode(JSON.stringify(flow)));
}

async function issueSession(env: Env, identity: Identity, headers: Headers): Promise<void> {
  const session = await tokenStub(env).createWebSession(identity, SESSION_MAX_AGE);
  headers.append(
    "set-cookie",
    serializeCookie(env, sessionCookieName(env), `${SESSION_PREFIX}${session.id}`, {
      maxAge: SESSION_MAX_AGE,
    }),
  );
}

interface Flow {
  mode: "google" | "broker" | "dev";
  verifier: string;
  state: string;
  next: string;
  nonce?: string;
}

export function handleLogin(request: Request, env: Env): Response | Promise<Response> {
  const url = new URL(request.url);
  const next = sanitizeNext(url.searchParams.get("next")) ?? "/";

  if (isDevelopment(env)) {
    return redirect(`/dev/login?next=${encodeURIComponent(next)}`);
  }

  if (authMode(env) === "google") {
    if (!googleConfigured(env)) {
      return errorPage(
        500,
        "Google sign-in is not configured",
        "Set GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET on this Worker, or switch AUTH_MODE.",
        null,
      );
    }
    return startGoogleFlow(env, request, next);
  }

  return startBrokerFlow(env, request, next);
}

async function startGoogleFlow(env: Env, request: Request, next: string): Promise<Response> {
  const verifier = randomToken();
  const state = randomToken();
  const nonce = randomToken();
  const challenge = await challengeFor(verifier);
  const redirectUri = `${requestOrigin(request, env)}/auth/callback`;

  const authorize = googleAuthorizeUrl(env, { redirectUri, state, challenge, nonce });
  const flow: Flow = { mode: "google", verifier, state, next, nonce };
  const cookie = serializeCookie(env, flowCookieName(env), encodeFlow(flow), {
    maxAge: FLOW_MAX_AGE,
  });
  return redirect(authorize, { headers: { "set-cookie": cookie } });
}

async function startBrokerFlow(env: Env, request: Request, next: string): Promise<Response> {
  if (!env.AUTH_URL) {
    return errorPage(
      500,
      "Sign-in is not configured",
      "Set AUTH_URL and AUTH_ISSUER for broker mode, or configure Google OAuth.",
      null,
    );
  }

  const verifier = randomToken();
  const state = randomToken();
  const challenge = await challengeFor(verifier);
  const redirectUri = `${requestOrigin(request, env)}/auth/callback`;

  const authorize = new URL("/oauth/authorize", env.AUTH_URL);
  authorize.searchParams.set("redirect_uri", redirectUri);
  authorize.searchParams.set("response_type", "code");
  authorize.searchParams.set("state", state);
  authorize.searchParams.set("code_challenge", challenge);
  authorize.searchParams.set("code_challenge_method", "S256");

  const flow: Flow = { mode: "broker", verifier, state, next };
  const cookie = serializeCookie(env, flowCookieName(env), encodeFlow(flow), {
    maxAge: FLOW_MAX_AGE,
  });
  return redirect(authorize.toString(), { headers: { "set-cookie": cookie } });
}

function readFlow(request: Request, env: Env): { flow: Flow } | { response: Response } {
  const cookie = parseCookies(request.headers.get("cookie")).get(flowCookieName(env));
  if (!cookie) {
    return {
      response: errorPage(
        400,
        "Sign-in expired",
        "The sign-in flow cookie is missing. Start again from the page you wanted.",
        null,
      ),
    };
  }
  try {
    const flow = JSON.parse(new TextDecoder().decode(b64urlDecode(cookie))) as Flow;
    if (!flow.verifier || !flow.state) throw new Error("incomplete flow");
    // A flow started in one auth mode must not be replayed in another.
    if (flow.mode !== authMode(env) && flow.mode !== "dev") throw new Error("wrong mode");
    return { flow };
  } catch {
    return {
      response: errorPage(400, "Sign-in failed", "The sign-in flow cookie is malformed.", null),
    };
  }
}

export async function handleCallback(request: Request, env: Env): Promise<Response> {
  const url = new URL(request.url);
  if (url.searchParams.get("error")) {
    return errorPage(
      401,
      "Sign-in failed",
      url.searchParams.get("error_description") || url.searchParams.get("error") || "The provider returned an error.",
      null,
    );
  }

  const read = readFlow(request, env);
  if ("response" in read) return read.response;
  const { flow } = read;

  const state = url.searchParams.get("state");
  const code = url.searchParams.get("code");
  if (!state || state !== flow.state) {
    return errorPage(400, "Sign-in failed", "The OAuth state did not match.", null);
  }
  if (!code) {
    return errorPage(400, "Sign-in failed", "The provider did not return a code.", null);
  }

  if (flow.mode === "google") return finishGoogleFlow(env, request, code, flow);
  return finishBrokerFlow(env, request, code, flow);
}

async function finishGoogleFlow(
  env: Env,
  request: Request,
  code: string,
  flow: Flow,
): Promise<Response> {
  const redirectUri = `${requestOrigin(request, env)}/auth/callback`;
  const exchanged = await exchangeGoogleCode(env, {
    code,
    verifier: flow.verifier,
    redirectUri,
  });
  if ("error" in exchanged) return errorPage(401, "Sign-in failed", exchanged.error, null);

  const claims = await verifyGoogleIdToken(exchanged.idToken, env);
  if (!claims) {
    return errorPage(401, "Sign-in failed", "Google's identity token did not verify.", null);
  }

  const result = googleIdentity(claims, env, { expectedNonce: flow.nonce });
  if ("error" in result) {
    return errorPage(403, "Sign-in refused", result.error, null);
  }

  // Provision the admin's personal space on first login. Idempotent; a failure
  // to write it must not block signing in.
  try {
    await ensurePersonalSpace(env, result.identity);
  } catch (error) {
    console.error("personal space provisioning failed", error instanceof Error ? error.message : error);
  }
  const next = sanitizeNext(flow.next) ?? "/";
  const headers = new Headers({ location: next, "cache-control": "no-store" });
  await issueSession(env, result.identity, headers);
  headers.append("set-cookie", clearCookie(env, flowCookieName(env)));
  return new Response(null, { status: 302, headers });
}

async function finishBrokerFlow(
  env: Env,
  request: Request,
  code: string,
  flow: Flow,
): Promise<Response> {
  if (!env.AUTH_URL) {
    return errorPage(500, "Sign-in failed", "The auth broker is not configured.", null);
  }

  const redirectUri = `${requestOrigin(request, env)}/auth/callback`;
  let tokenResponse: Response;
  try {
    tokenResponse = await fetch(new URL("/oauth/token", env.AUTH_URL), {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        code,
        redirect_uri: redirectUri,
        code_verifier: flow.verifier,
      }),
    });
  } catch {
    return errorPage(502, "Sign-in failed", "Could not reach the auth broker.", null);
  }
  if (!tokenResponse.ok) {
    return errorPage(401, "Sign-in failed", "The broker rejected the code exchange.", null);
  }

  const body = (await tokenResponse.json()) as { access_token?: string; expires_in?: number };
  if (!body.access_token) {
    return errorPage(401, "Sign-in failed", "The broker returned no access token.", null);
  }

  const claims = await verifyToken(body.access_token, env, requestOrigin(request, env));
  if (!claims) {
    return errorPage(401, "Sign-in failed", "The token from the broker did not verify.", null);
  }

  const identity: Identity = {
    sub: claims.sub,
    email: claims.email,
    name: claims.name,
    picture: claims.picture,
    roles: claims.roles ?? {},
  };
  try {
    await ensurePersonalSpace(env, identity);
  } catch (error) {
    console.error("personal space provisioning failed", error instanceof Error ? error.message : error);
  }
  const next = sanitizeNext(flow.next) ?? "/";
  const headers = new Headers({ location: next, "cache-control": "no-store" });
  await issueSession(env, identity, headers);
  headers.append("set-cookie", clearCookie(env, flowCookieName(env)));
  return new Response(null, { status: 302, headers });
}

export async function handleLogout(request: Request, env: Env): Promise<Response> {
  const token = parseCookies(request.headers.get("cookie")).get(sessionCookieName(env));
  if (token?.startsWith(SESSION_PREFIX)) {
    try {
      await tokenStub(env).revokeWebSession(token.slice(SESSION_PREFIX.length));
    } catch (error) {
      console.error("session revoke failed", error instanceof Error ? error.message : error);
    }
  }
  const next = sanitizeNext(new URL(request.url).searchParams.get("next")) ?? "/";
  const headers = new Headers({ location: next, "cache-control": "no-store" });
  headers.append("set-cookie", clearCookie(env, sessionCookieName(env)));
  return new Response(null, { status: 302, headers });
}

/**
 * Development-only sign-in. Requires ENVIRONMENT=development *and* DEV_AUTH=1,
 * so a production deploy cannot be talked into minting a session from a query
 * string even if it is misconfigured.
 */
export async function handleDevLogin(request: Request, env: Env): Promise<Response> {
  if (!isDevelopment(env) || env.DEV_AUTH !== "1") {
    return errorPage(404, "Not found", "Development sign-in is not enabled.", null);
  }
  const url = new URL(request.url);
  const email = (url.searchParams.get("email") || "dev@example.com").trim().toLowerCase();
  const next = sanitizeNext(url.searchParams.get("next")) ?? "/";
  const identity: Identity = {
    sub: `dev:${email}`,
    email,
    name: "Dev User",
    roles: { isAdmin: true, isFounder: true, isLp: false, hasDataroomAccess: true },
  };
  try {
    await ensurePersonalSpace(env, identity);
  } catch (error) {
    console.error("personal space provisioning failed", error instanceof Error ? error.message : error);
  }
  const headers = new Headers({ location: next, "cache-control": "no-store" });
  await issueSession(env, identity, headers);
  return new Response(null, { status: 302, headers });
}
