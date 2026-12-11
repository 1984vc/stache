import { describe, expect, it } from "vitest";
import type { Env } from "../src/env";
import { getSession, serializeCookie } from "../src/auth/session";
import type { Identity } from "../shared/types";

const IDENTITY: Identity = {
  sub: "u1",
  email: "mdp@example.com",
  name: "Mark",
  roles: { isAdmin: true },
};

function envWithSession(session: Identity | null): Env {
  return {
    ENVIRONMENT: "production",
    AUTH_MODE: "broker",
    ADMIN_EMAILS: "*@example.com",
    TOKENS: {
      idFromName: () => "tokens",
      get: () => ({
        getWebSession: async (id: string) => (id === "abc" ? session : null),
      }),
    },
  } as unknown as Env;
}

describe("web sessions", () => {
  it("reads an opaque server-side session from the cookie", async () => {
    const request = new Request("https://stache.example.com/", {
      headers: { cookie: "__Host-stache-session=stache_sess_abc" },
    });
    expect(await getSession(request, envWithSession(IDENTITY))).toEqual(IDENTITY);
  });

  it("rejects an unknown or expired session", async () => {
    const request = new Request("https://stache.example.com/", {
      headers: { cookie: "__Host-stache-session=stache_sess_gone" },
    });
    expect(await getSession(request, envWithSession(null))).toBeNull();
  });

  it("sets a month-long cookie by default", () => {
    const cookie = serializeCookie(envWithSession(IDENTITY), "__Host-stache-session", "stache_sess_abc");
    expect(cookie).toContain("Max-Age=2592000");
    expect(cookie).toContain("HttpOnly");
    expect(cookie).toContain("Secure");
  });
});
