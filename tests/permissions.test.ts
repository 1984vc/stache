import { describe, expect, it } from "vitest";
import { accessAllows, adminAllows, globMatch, splitList, writeAllows } from "../shared/permissions";
import type { CompiledAccess, Identity } from "../shared/types";

const member: Identity = {
  sub: "u1",
  email: "MDP@1984.vc",
  roles: { isFounder: true, isLp: false },
};

const anyone: CompiledAccess = { public: false, members: true, emails: [], roles: [] };
const wildcard: CompiledAccess = { public: false, members: false, emails: ["*@1984.vc"], roles: [] };
const subdomain: CompiledAccess = { public: false, members: false, emails: ["*@*.1984.vc"], roles: [] };
const roleOnly: CompiledAccess = { public: false, members: false, emails: [], roles: ["isFounder"] };
const nobody: CompiledAccess = { public: false, members: false, emails: [], roles: [] };
const isPublic: CompiledAccess = { public: true, members: false, emails: [], roles: [] };

describe("globMatch", () => {
  it("matches an entire domain", () => {
    expect(globMatch("*@1984.vc", "mdp@1984.vc")).toBe(true);
    expect(globMatch("*@1984.vc", "someone@eng.1984.vc")).toBe(false);
    expect(globMatch("*@1984.vc", "mdp@1984.vc.evil.com")).toBe(false);
  });

  it("matches subdomains and is case-insensitive", () => {
    expect(globMatch("*@*.1984.vc", "a@eng.1984.vc")).toBe(true);
    expect(globMatch("*@*.1984.vc", "a@b.c.1984.vc")).toBe(true);
    expect(globMatch("*@*.1984.vc", "a@1984.vc")).toBe(false);
    expect(globMatch("MDP@1984.vc", "mdp@1984.vc")).toBe(true);
  });

  it("supports a bare star and literal addresses", () => {
    expect(globMatch("*", "anyone@example.com")).toBe(true);
    expect(globMatch("mdp@1984.vc", "mdp@1984.vc")).toBe(true);
    expect(globMatch("mdp@1984.vc", "other@1984.vc")).toBe(false);
  });
});

describe("accessAllows", () => {
  it("lets anyone see a public stash, signed in or not", () => {
    expect(accessAllows(isPublic, null)).toBe(true);
    expect(accessAllows(isPublic, member)).toBe(true);
  });

  it("requires an identity for members-only", () => {
    expect(accessAllows(anyone, null)).toBe(false);
    expect(accessAllows(anyone, member)).toBe(true);
  });

  it("matches email globs and roles", () => {
    expect(accessAllows(wildcard, member)).toBe(true);
    expect(accessAllows(wildcard, null)).toBe(false);
    expect(accessAllows(subdomain, { sub: "x", email: "x@eng.1984.vc", roles: {} })).toBe(true);
    expect(accessAllows(roleOnly, member)).toBe(true);
    expect(accessAllows(roleOnly, { sub: "x", email: "x@1984.vc", roles: { isFounder: false } })).toBe(false);
  });

  it("can mean nobody", () => {
    expect(accessAllows(nobody, member)).toBe(false);
  });
});

describe("writeAllows", () => {
  it("never lets anonymous write, even with a public rule", () => {
    expect(writeAllows({ public: true, members: true, emails: [], roles: [] }, null)).toBe(false);
  });

  it("returns false when there is no grant", () => {
    expect(writeAllows(null, member)).toBe(false);
    expect(writeAllows(nobody, member)).toBe(false);
  });

  it("honours members, emails and roles", () => {
    expect(writeAllows(anyone, member)).toBe(true);
    expect(writeAllows(wildcard, member)).toBe(true);
    expect(writeAllows(wildcard, { sub: "x", email: "x@example.com", roles: {} })).toBe(false);
    expect(writeAllows(roleOnly, member)).toBe(true);
  });
});

describe("adminAllows", () => {
  it("splits comma-separated configuration", () => {
    expect(splitList(" *@1984.vc, mdp@1984.vc ,, ")).toEqual(["*@1984.vc", "mdp@1984.vc"]);
    expect(splitList(undefined)).toEqual([]);
  });

  it("admits by email glob or role", () => {
    expect(adminAllows(member, { emails: ["*@1984.vc"], roles: [] })).toBe(true);
    expect(adminAllows(member, { emails: [], roles: ["isFounder"] })).toBe(true);
    expect(adminAllows(member, { emails: ["someone@1984.vc"], roles: [] })).toBe(false);
    expect(adminAllows({ sub: "x", email: "x@example.com", roles: {} }, { emails: ["*@1984.vc"], roles: [] })).toBe(false);
  });

  it("fails closed for anonymous callers and empty rules", () => {
    expect(adminAllows(null, { emails: ["*"], roles: [] })).toBe(false);
    expect(adminAllows(member, { emails: [], roles: [] })).toBe(false);
  });
});
