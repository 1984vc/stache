import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Env } from "../src/env";
import { b64urlEncode, __resetJwtCaches } from "../src/auth/jwt";
import { GOOGLE_JWKS_URL, GOOGLE_TOKEN_URL } from "../src/auth/google";
import { getSession, handleCallback, handleLogin } from "../src/auth/session";
import type { Identity } from "../shared/types";

const ORIGIN = "https://stache.example.com";
const CLIENT_ID = "stache-test.apps.googleusercontent.com";
const sessions = new Map<string, Identity>();

function env(overrides: Partial<Env> = {}): Env {
  return {
    ENVIRONMENT: "production",
    AUTH_MODE: "google",
    GOOGLE_CLIENT_ID: CLIENT_ID,
    GOOGLE_CLIENT_SECRET: "shhh",
    PUBLIC_ORIGIN: ORIGIN,
    STACHE_BUCKET_NAME: "stache",
    TOKENS: {
      idFromName: () => "tokens",
      get: () => ({
        createWebSession: async (identity: Identity) => {
          const id = `session-${sessions.size + 1}`;
          sessions.set(id, identity);
          return { id, expiresAt: new Date(Date.now() + 86_400_000).toISOString() };
        },
        getWebSession: async (id: string) => sessions.get(id) ?? null,
      }),
    },
    ...overrides,
  } as unknown as Env;
}

interface Signer {
  privateKey: CryptoKey;
  jwk: JsonWebKey & { kid: string; alg: string; use: string };
}

async function makeSigner(): Promise<Signer> {
  const pair = (await crypto.subtle.generateKey(
    {
      name: "RSASSA-PKCS1-v1_5",
      modulusLength: 2048,
      publicExponent: new Uint8Array([1, 0, 1]),
      hash: "SHA-256",
    },
    true,
    ["sign", "verify"],
  )) as CryptoKeyPair;
  const jwk = (await crypto.subtle.exportKey("jwk", pair.publicKey)) as JsonWebKey;
  return { privateKey: pair.privateKey, jwk: { ...jwk, kid: "flow-key", alg: "RS256", use: "sig" } };
}

async function idToken(
  signer: Signer,
  overrides: Record<string, unknown> = {},
): Promise<string> {
  const now = Math.floor(Date.now() / 1000);
  const header = b64urlEncode(
    new TextEncoder().encode(JSON.stringify({ alg: "RS256", kid: "flow-key", typ: "JWT" })),
  );
  const payload = b64urlEncode(
    new TextEncoder().encode(
      JSON.stringify({
        iss: "https://accounts.google.com",
        aud: CLIENT_ID,
        sub: "google-user-1",
        email: "ada@example.com",
        email_verified: true,
        name: "Ada Lovelace",
        iat: now,
        exp: now + 3600,
        ...overrides,
      }),
    ),
  );
  const signature = await crypto.subtle.sign(
    { name: "RSASSA-PKCS1-v1_5" },
    signer.privateKey,
    new TextEncoder().encode(`${header}.${payload}`),
  );
  return `${header}.${payload}.${b64urlEncode(new Uint8Array(signature))}`;
}

function cookies(response: Response): string {
  return response.headers
    .getSetCookie()
    .map((cookie) => cookie.split(";")[0])
    .join("; ");
}

describe("Google OAuth flow", () => {
  let signer: Signer;

  beforeEach(async () => {
    __resetJwtCaches();
    sessions.clear();
    signer = await makeSigner();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  async function start(): Promise<{ login: Response; authorize: URL; flowCookie: string }> {
    const login = await handleLogin(
      new Request(`${ORIGIN}/auth/login?next=%2Fs%2Fq4-deck%2F`),
      env(),
    );
    if (!(login instanceof Response)) throw new Error("expected a response");
    const authorize = new URL(login.headers.get("location") ?? "");
    const flowCookie = cookies(login);
    expect(flowCookie).toContain("__Host-stache-flow=");
    return { login, authorize, flowCookie };
  }

  it("sends the browser to Google with PKCE, state and nonce", async () => {
    const { login, authorize } = await start();
    expect(login.status).toBe(302);
    expect(authorize.origin + authorize.pathname).toBe("https://accounts.google.com/o/oauth2/v2/auth");
    expect(authorize.searchParams.get("client_id")).toBe(CLIENT_ID);
    expect(authorize.searchParams.get("redirect_uri")).toBe(`${ORIGIN}/auth/callback`);
    expect(authorize.searchParams.get("code_challenge_method")).toBe("S256");
    expect(authorize.searchParams.get("scope")).toBe("openid email profile");
    expect(authorize.searchParams.get("state")).toBeTruthy();
    expect(authorize.searchParams.get("nonce")).toBeTruthy();
  });

  it("exchanges the code, verifies the id_token and sets a session", async () => {
    const { authorize, flowCookie } = await start();
    const nonce = authorize.searchParams.get("nonce") ?? "";
    const state = authorize.searchParams.get("state") ?? "";
    const token = await idToken(signer, { nonce });

    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === GOOGLE_TOKEN_URL) {
        const body = String(init?.body ?? "");
        expect(body).toContain("grant_type=authorization_code");
        expect(body).toContain("code_verifier=");
        return new Response(JSON.stringify({ id_token: token, expires_in: 3600 }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      if (String(input) === GOOGLE_JWKS_URL) {
        return new Response(JSON.stringify({ keys: [signer.jwk] }), {
          status: 200,
          headers: { "content-type": "application/json" },
        });
      }
      throw new Error(`unexpected fetch ${String(input)}`);
    });
    vi.stubGlobal("fetch", fetchMock);

    const callback = await handleCallback(
      new Request(`${ORIGIN}/auth/callback?code=abc&state=${encodeURIComponent(state)}`, {
        headers: { cookie: flowCookie },
      }),
      env(),
    );

    expect(callback.status).toBe(302);
    expect(callback.headers.get("location")).toBe("/s/q4-deck/");

    const sessionCookie = cookies(callback);
    expect(sessionCookie).toContain("__Host-stache-session=");
    expect(sessionCookie).toContain("__Host-stache-flow=");

    const session = await getSession(
      new Request(`${ORIGIN}/`, { headers: { cookie: sessionCookie } }),
      env(),
    );
    expect(session).toMatchObject({
      sub: "google-user-1",
      email: "ada@example.com",
      name: "Ada Lovelace",
    });
  });

  it("refuses an account outside SIGNIN_EMAILS", async () => {
    const { authorize, flowCookie } = await start();
    const nonce = authorize.searchParams.get("nonce") ?? "";
    const state = authorize.searchParams.get("state") ?? "";
    const token = await idToken(signer, { nonce, email: "someone@gmail.com" });

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === GOOGLE_TOKEN_URL) {
          return new Response(JSON.stringify({ id_token: token, expires_in: 3600 }), {
            status: 200,
          });
        }
        if (String(input) === GOOGLE_JWKS_URL) {
          return new Response(JSON.stringify({ keys: [signer.jwk] }), { status: 200 });
        }
        throw new Error(`unexpected fetch ${String(input)}`);
      }),
    );

    const callback = await handleCallback(
      new Request(`${ORIGIN}/auth/callback?code=abc&state=${encodeURIComponent(state)}`, {
        headers: { cookie: flowCookie },
      }),
      env({ SIGNIN_EMAILS: "*@example.com" }),
    );

    expect(callback.status).toBe(403);
    const body = await callback.text();
    expect(body).toContain("someone@gmail.com is not allowed to sign in here.");
    expect(cookies(callback)).not.toContain("__Host-stache-session=");
  });

  it("rejects a mismatched nonce", async () => {
    const { authorize, flowCookie } = await start();
    const state = authorize.searchParams.get("state") ?? "";
    const token = await idToken(signer, { nonce: "not-the-one" });

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === GOOGLE_TOKEN_URL) {
          return new Response(JSON.stringify({ id_token: token, expires_in: 3600 }), {
            status: 200,
          });
        }
        if (String(input) === GOOGLE_JWKS_URL) {
          return new Response(JSON.stringify({ keys: [signer.jwk] }), { status: 200 });
        }
        throw new Error(`unexpected fetch ${String(input)}`);
      }),
    );

    const callback = await handleCallback(
      new Request(`${ORIGIN}/auth/callback?code=abc&state=${encodeURIComponent(state)}`, {
        headers: { cookie: flowCookie },
      }),
      env(),
    );
    expect(callback.status).toBe(403);
    expect(await callback.text()).toContain("did not match this sign-in attempt");
  });
});
