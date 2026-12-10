import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Env } from "../src/env";
import { b64urlEncode, __resetJwtCaches } from "../src/auth/jwt";
import {
  GOOGLE_JWKS_URL,
  authMode,
  googleIdentity,
  verifyGoogleIdToken,
} from "../src/auth/google";
import type { Claims } from "../src/auth/jwt";

const CLIENT_ID = "stache-test.apps.googleusercontent.com";
const KID = "test-key-1";

function env(overrides: Partial<Env> = {}): Env {
  return {
    ENVIRONMENT: "production",
    AUTH_MODE: "google",
    GOOGLE_CLIENT_ID: CLIENT_ID,
    GOOGLE_CLIENT_SECRET: "shhh",
    STACHE_BUCKET_NAME: "stache",
    ...overrides,
  } as unknown as Env;
}

function baseClaims(overrides: Partial<Claims> = {}): Claims {
  const now = Math.floor(Date.now() / 1000);
  return {
    iss: "https://accounts.google.com",
    aud: CLIENT_ID,
    sub: "google-user-1",
    email: "ada@example.com",
    email_verified: true,
    name: "Ada Lovelace",
    picture: "https://example.com/ada.png",
    iat: now,
    exp: now + 3600,
    ...overrides,
  };
}

interface Signer {
  privateKey: CryptoKey;
  jwk: JsonWebKey & { kid: string; alg: string; use: string };
}

async function makeSigner(kid = KID): Promise<Signer> {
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
  return {
    privateKey: pair.privateKey,
    jwk: { ...jwk, kid, alg: "RS256", use: "sig" },
  };
}

async function sign(claims: Claims, signer: Signer, kid = KID): Promise<string> {
  const header = b64urlEncode(
    new TextEncoder().encode(JSON.stringify({ alg: "RS256", kid, typ: "JWT" })),
  );
  const payload = b64urlEncode(new TextEncoder().encode(JSON.stringify(claims)));
  const signed = new TextEncoder().encode(`${header}.${payload}`);
  const signature = await crypto.subtle.sign(
    { name: "RSASSA-PKCS1-v1_5" },
    signer.privateKey,
    signed,
  );
  return `${header}.${payload}.${b64urlEncode(new Uint8Array(signature))}`;
}

function serveJwks(signer: Signer) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    if (String(input) === GOOGLE_JWKS_URL) {
      return new Response(JSON.stringify({ keys: [signer.jwk] }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    }
    throw new Error(`unexpected fetch: ${String(input)}`);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("auth mode", () => {
  it("uses Google when client credentials exist", () => {
    expect(authMode(env())).toBe("google");
  });

  it("keeps broker deployments working without Google credentials", () => {
    expect(
      authMode({ ENVIRONMENT: "production", AUTH_URL: "https://auth.example.com" } as Env),
    ).toBe("broker");
  });

  it("honours an explicit mode over inference", () => {
    expect(authMode(env({ AUTH_MODE: "broker" }))).toBe("broker");
  });
});

describe("Google id_token verification", () => {
  let signer: Signer;

  beforeEach(async () => {
    __resetJwtCaches();
    signer = await makeSigner();
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("accepts a correctly signed token and returns the identity", async () => {
    serveJwks(signer);
    const token = await sign(baseClaims(), signer);

    const claims = await verifyGoogleIdToken(token, env());
    expect(claims?.email).toBe("ada@example.com");

    const result = googleIdentity(claims as Claims, env());
    expect(result).toMatchObject({
      identity: {
        sub: "google-user-1",
        email: "ada@example.com",
        name: "Ada Lovelace",
        roles: {},
      },
    });
  });

  it("rejects a tampered payload without fetching keys twice", async () => {
    const fetchMock = serveJwks(signer);
    const token = await sign(baseClaims(), signer);
    const [header, , signature] = token.split(".") as [string, string, string];
    const tampered = b64urlEncode(
      new TextEncoder().encode(JSON.stringify(baseClaims({ email: "mallory@example.com" }))),
    );

    expect(await verifyGoogleIdToken(`${header}.${tampered}.${signature}`, env())).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("rejects the wrong audience, issuer or expired tokens", async () => {
    serveJwks(signer);
    expect(
      await verifyGoogleIdToken(await sign(baseClaims({ aud: "someone-else" }), signer), env()),
    ).toBeNull();
    expect(
      await verifyGoogleIdToken(
        await sign(baseClaims({ iss: "https://evil.example.com" }), signer),
        env(),
      ),
    ).toBeNull();
    expect(
      await verifyGoogleIdToken(
        await sign(baseClaims({ exp: Math.floor(Date.now() / 1000) - 10 }), signer),
        env(),
      ),
    ).toBeNull();
  });

  it("rejects a token signed by an unknown key", async () => {
    serveJwks(signer);
    const other = await makeSigner("other-key");
    const token = await sign(baseClaims(), other, "other-key");
    expect(await verifyGoogleIdToken(token, env())).toBeNull();
  });
});

describe("Google sign-in policy", () => {
  it("requires a verified email", () => {
    const result = googleIdentity(baseClaims({ email_verified: false }), env());
    expect(result).toEqual({ error: "That Google address is not verified." });
  });

  it("enforces GOOGLE_HD from the hd claim", () => {
    const restricted = env({ GOOGLE_HD: "example.com" });
    expect(googleIdentity(baseClaims({ hd: "example.com" }), restricted)).toHaveProperty("identity");
    expect(googleIdentity(baseClaims({ hd: "other.com" }), restricted)).toHaveProperty("error");
    expect(googleIdentity(baseClaims(), restricted)).toHaveProperty("error");
  });

  it("enforces SIGNIN_EMAILS globs", () => {
    const restricted = env({ SIGNIN_EMAILS: "*@example.com, boss@elsewhere.com" });
    expect(googleIdentity(baseClaims(), restricted)).toHaveProperty("identity");
    expect(
      googleIdentity(baseClaims({ email: "boss@elsewhere.com" }), restricted),
    ).toHaveProperty("identity");
    expect(
      googleIdentity(baseClaims({ email: "someone@gmail.com" }), restricted),
    ).toEqual({ error: "someone@gmail.com is not allowed to sign in here." });
  });

  it("binds the token to the sign-in attempt through nonce", () => {
    expect(
      googleIdentity(baseClaims({ nonce: "abc" }), env(), { expectedNonce: "abc" }),
    ).toHaveProperty("identity");
    expect(
      googleIdentity(baseClaims({ nonce: "abc" }), env(), { expectedNonce: "def" }),
    ).toHaveProperty("error");
  });
});
