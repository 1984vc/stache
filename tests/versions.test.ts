import { describe, expect, it } from "vitest";
import {
  MAX_STASH_VERSIONS,
  cleanVersionLabel,
  isVersionId,
  newVersionId,
  parseIfMatch,
  sortVersions,
  versionsToPrune,
} from "../shared/versions";

describe("version ids", () => {
  it("are sortable, URL-safe and recognised", () => {
    const first = newVersionId(new Date("2026-12-11T22:15:00.123Z"), () => 0);
    expect(first).toBe("20261211T221500123Z-000000");
    expect(isVersionId(first)).toBe(true);
    expect(isVersionId("../etc/passwd")).toBe(false);
    expect(isVersionId("20261211T221500123Z")).toBe(false);
  });

  it("sorts newest first by id", () => {
    const older = newVersionId(new Date("2026-01-01T00:00:00.000Z"), () => 0);
    const newer = newVersionId(new Date("2026-02-01T00:00:00.000Z"), () => 0);
    expect(sortVersions([{ id: older }, { id: newer }]).map((v) => v.id)).toEqual([newer, older]);
  });
});

describe("version retention", () => {
  it("prunes everything beyond the cap, oldest first", () => {
    const ids = Array.from({ length: 13 }, (_, index) =>
      newVersionId(new Date(Date.UTC(2026, 0, index + 1)), () => 0),
    );
    const pruned = versionsToPrune(ids);
    expect(pruned).toHaveLength(3);
    expect(pruned).toEqual([ids[2], ids[1], ids[0]]);
    expect(new Set(pruned).size).toBe(3);
  });

  it("keeps a custom cap and tolerates fewer snapshots than the cap", () => {
    expect(MAX_STASH_VERSIONS).toBe(10);
    expect(versionsToPrune(["b", "a", "c"], 2)).toEqual(["a"]);
    expect(versionsToPrune(["a"], 10)).toEqual([]);
  });

  it("cleans labels", () => {
    expect(cleanVersionLabel("  before   the   rewrite ")).toBe("before the rewrite");
    expect(cleanVersionLabel("\u0000\u0001")).toBeUndefined();
    expect(cleanVersionLabel(42)).toBeUndefined();
    expect(cleanVersionLabel("x".repeat(200))?.length).toBe(80);
  });
});

describe("If-Match parsing", () => {
  it("accepts quoted, weak and bare build ids", () => {
    expect(parseIfMatch('"abc123"')).toBe("abc123");
    expect(parseIfMatch('W/"abc123"')).toBe("abc123");
    expect(parseIfMatch("abc123")).toBe("abc123");
  });

  it("treats a missing or wildcard header as no precondition", () => {
    expect(parseIfMatch(null)).toBeNull();
    expect(parseIfMatch("")).toBeNull();
    expect(parseIfMatch("*")).toBeNull();
  });
});
