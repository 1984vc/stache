import { describe, expect, it } from "vitest";
import {
  MAX_COMMENT_ANCHOR,
  MAX_COMMENT_BODY,
  fileExistsForComment,
  normalizeCommentInput,
} from "../shared/comments";

describe("comment validation", () => {
  it("keeps a normal note and trims it", () => {
    const result = normalizeCommentInput({ body: "  Please check the ARR chart.\r\n", file: "/index.md" });
    expect(result).toEqual({
      ok: true,
      value: { body: "Please check the ARR chart.", file: "index.md", anchor: "" },
    });
  });

  it("requires a non-empty body", () => {
    expect(normalizeCommentInput({}).ok).toBe(false);
    expect(normalizeCommentInput({ body: "   " }).ok).toBe(false);
    expect(normalizeCommentInput({ body: 12 }).ok).toBe(false);
    expect(normalizeCommentInput(null).ok).toBe(false);
  });

  it("bounds the body and the anchor", () => {
    expect(normalizeCommentInput({ body: "x".repeat(MAX_COMMENT_BODY + 1) }).ok).toBe(false);
    const long = normalizeCommentInput({ body: "ok", anchor: "y".repeat(MAX_COMMENT_ANCHOR + 50) });
    expect(long.ok).toBe(true);
    if (long.ok) expect(long.value.anchor.length).toBe(MAX_COMMENT_ANCHOR);
  });

  it("strips control characters that would break rendering", () => {
    const result = normalizeCommentInput({ body: "a\u0000b\u0007c" });
    expect(result.ok).toBe(true);
    if (result.ok) expect(result.value.body).toBe("abc");
  });

  it("only accepts notes that point at a real file", () => {
    const paths = ["index.md", "notes/index.html"];
    expect(fileExistsForComment("", paths)).toBe(true);
    expect(fileExistsForComment("index.md", paths)).toBe(true);
    expect(fileExistsForComment("missing.md", paths)).toBe(false);
  });
});
