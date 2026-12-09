import { describe, expect, it } from "vitest";
import { compileState, compileViewAccess, parseStashYaml } from "../build/config";

describe("compileState", () => {
  it("defaults to enabled with no writers", () => {
    const state = compileState(undefined);
    expect(state.enabled).toBe(true);
    expect(state.write).toBeNull();
    expect(state.maxBytes).toBe(256 * 1024);
  });

  it("turns write: true into members", () => {
    expect(compileState({ write: true }).write).toEqual({
      public: false,
      members: true,
      emails: [],
      roles: [],
    });
  });

  it("drops anonymous writes from a public rule", () => {
    const state = compileState({ write: { public: true } });
    expect(state.write).toEqual({ public: false, members: true, emails: [], roles: [] });
  });

  it("clamps maxBytes", () => {
    expect(compileState({ maxBytes: 10_000_000 }).maxBytes).toBe(4 * 1024 * 1024);
    expect(() => compileState({ maxBytes: 12 })).toThrow(/maxBytes/);
  });

  it("removes write access when disabled", () => {
    expect(compileState({ enabled: false, write: true }).write).toBeNull();
  });
});

describe("parseStashYaml", () => {
  it("rejects an unknown kind", () => {
    expect(() => parseStashYaml("kind: slides", "x")).toThrow(/kind/);
  });

  it("rejects a bad access pattern", () => {
    expect(() =>
      compileViewAccess(parseStashYaml("access:\n  emails: [not-an-email]\n", "x")),
    ).toThrow(/emails/);
  });
});
