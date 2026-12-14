import { describe, expect, it } from "vitest";
import { compileGlob, GlobPatternError, globToRegExp, matchGlob } from "../shared/glob";
import { applyTextEdits, splitTextLines } from "../shared/edit";

describe("glob matching", () => {
  it("matches basenames when the pattern has no slash", () => {
    expect(matchGlob("*.md", "notes/plan.md")).toBe(true);
    expect(matchGlob("*.md", "plan.txt")).toBe(false);
    expect(matchGlob("README.md", "docs/README.md")).toBe(true);
  });

  it("supports ** across path segments", () => {
    expect(matchGlob("**/*.md", "plan.md")).toBe(true);
    expect(matchGlob("**/*.md", "notes/deep/plan.md")).toBe(true);
    expect(matchGlob("notes/**", "notes/a/b.json")).toBe(true);
    expect(matchGlob("notes/**", "other/a.json")).toBe(false);
    expect(matchGlob("notes/*.md", "notes/a.md")).toBe(true);
    expect(matchGlob("notes/*.md", "notes/deep/a.md")).toBe(false);
  });

  it("supports ?, classes and braces", () => {
    expect(matchGlob("data/row-?.csv", "data/row-1.csv")).toBe(true);
    expect(matchGlob("data/row-?.csv", "data/row-10.csv")).toBe(false);
    expect(matchGlob("file-[ab].txt", "file-b.txt")).toBe(true);
    expect(matchGlob("file-[!ab].txt", "file-b.txt")).toBe(false);
    expect(matchGlob("file-[!ab].txt", "file-c.txt")).toBe(true);
    expect(matchGlob("**/*.{md,txt}", "docs/a.txt")).toBe(true);
    expect(matchGlob("**/*.{md,txt}", "docs/a.json")).toBe(false);
  });

  it("normalizes ./ and leading slashes and anchors patterns", () => {
    expect(matchGlob("./notes/*.md", "/notes/a.md")).toBe(true);
    expect(matchGlob("notes/*.md", "notes/a.md.bak")).toBe(false);
    expect(globToRegExp("a.b").test("axb")).toBe(false);
    expect(globToRegExp("a.b").test("a.b")).toBe(true);
    expect(matchGlob("", "a.md")).toBe(false);
  });

  it("rejects invalid character classes and keeps negated classes within a segment", () => {
    expect(() => matchGlob("[z-a]", "a")).toThrow(GlobPatternError);
    expect(() => globToRegExp("file-[z-a].txt")).toThrow(GlobPatternError);
    expect(matchGlob("a/[!b]c", "a//c")).toBe(false);
    expect(matchGlob("a/[!b]c", "a/xc")).toBe(true);
    const matcher = compileGlob("**/*.md");
    expect(matcher("docs/a.md")).toBe(true);
    expect(matcher("docs/a.txt")).toBe(false);
  });
});

describe("applyTextEdits", () => {
  it("replaces a unique oldString and reports the count", () => {
    const result = applyTextEdits("# Notes\n\nold line\n", {
      oldString: "old line",
      newString: "new line",
    });
    expect(result).toEqual({ ok: true, text: "# Notes\n\nnew line\n", replacements: 1 });
  });

  it("supports replaceAll and counts every replacement", () => {
    const result = applyTextEdits("a b a b a", {
      oldString: "a",
      newString: "x",
      replaceAll: true,
    });
    expect(result).toEqual({ ok: true, text: "x b x b x", replacements: 3 });
  });

  it("refuses missing or ambiguous matches", () => {
    const missing = applyTextEdits("hello", { oldString: "nope", newString: "x" });
    expect(missing.ok).toBe(false);
    if (!missing.ok) expect(missing.code).toBe("no_match");

    const ambiguous = applyTextEdits("x x", { oldString: "x", newString: "y" });
    expect(ambiguous.ok).toBe(false);
    if (!ambiguous.ok) {
      expect(ambiguous.code).toBe("ambiguous_match");
      expect(ambiguous.message).toContain("2 times");
    }
  });

  it("applies edits[] sequentially in order", () => {
    const result = applyTextEdits("alpha beta gamma", {
      edits: [
        { oldString: "beta", newString: "BETA" },
        { oldString: "BETA gamma", newString: "delta" },
      ],
    });
    expect(result).toEqual({ ok: true, text: "alpha delta", replacements: 2 });
  });

  it("supports append and prepend together", () => {
    const result = applyTextEdits("middle", { prepend: "start\n", append: "\nend" });
    expect(result).toEqual({ ok: true, text: "start\nmiddle\nend", replacements: 0 });
  });

  it("validates modes and argument types", () => {
    expect(applyTextEdits("x", {}).ok).toBe(false);
    expect(applyTextEdits("x", { oldString: "x", newString: "y", append: "!" }).ok).toBe(false);
    expect(applyTextEdits("x", { oldString: "", newString: "y" }).ok).toBe(false);
    expect(applyTextEdits("x", { oldString: "x", newString: 1 }).ok).toBe(false);
    expect(applyTextEdits("x", { edits: [] }).ok).toBe(false);
    expect(applyTextEdits("x", { edits: [{ oldString: "x" }] }).ok).toBe(false);
    expect(applyTextEdits("x", { append: 1 }).ok).toBe(false);
  });

  it("splits display lines without counting a final newline as a line", () => {
    expect(splitTextLines("")).toEqual([]);
    expect(splitTextLines("a\nb\n")).toEqual(["a", "b"]);
    expect(splitTextLines("a\r\nb")).toEqual(["a", "b"]);
    expect(splitTextLines("a\n\n")).toEqual(["a", ""]);
  });
});
