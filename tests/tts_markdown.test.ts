import { describe, expect, it } from "vitest";
import { MAX_SEGMENT_CHARS, parseMarkdownForTTS, splitLongText, stripInlineMarkup, toSpokenText } from "../ui/tts-markdown";

describe("markdown TTS parser", () => {
  it("segments headings, paragraphs, lists, quotes and code with section tracking", () => {
    const md = [
      "---",
      "title: Ignored frontmatter",
      "---",
      "",
      "Opening paragraph with **bold**, *italic*, `inline code`, and [a link](https://example.com/path?x=1).",
      "",
      "## Goals & 2026 -> 2027",
      "",
      "- First item with ![logo](logo.png)",
      "- Second item: https://docs.example.com/very/long/path",
      "",
      "> A quoted line",
      "> continues here.",
      "",
      "```ts",
      "const x = a && b;",
      "```",
      "",
      "Closing notes.",
    ].join("\n");

    const segs = parseMarkdownForTTS(md);
    expect(segs.map((s) => s.kind)).toEqual([
      "paragraph",
      "heading",
      "list-item",
      "list-item",
      "blockquote",
      "code",
      "paragraph",
    ]);
    expect(segs[0]!.sectionTitle).toBe("");
    expect(segs[0]!.displayText).toBe("Opening paragraph with bold, italic, inline code, and a link.");
    expect(segs[1]!.level).toBe(2);
    expect(segs[1]!.sectionTitle).toBe("Goals & 2026 -> 2027");
    expect(segs[1]!.spokenText).toBe("Goals and 2026 to 2027");
    expect(segs[2]!.displayText).toBe("First item with logo");
    expect(segs[2]!.sectionTitle).toBe("Goals & 2026 -> 2027");
    expect(segs[3]!.displayText).toBe("Second item: https://docs.example.com/very/long/path");
    expect(segs[3]!.spokenText).toBe("Second item: docs.example.com");
    expect(segs[4]!.displayText).toBe("A quoted line continues here.");
    expect(segs[5]!.kind).toBe("code");
    expect(segs[5]!.displayText).toContain("const x = a && b;");
    expect(segs[5]!.spokenText).toBe("Code block.");
    expect(segs[6]!.sectionTitle).toBe("Goals & 2026 -> 2027");
  });

  it("strips frontmatter, inline HTML, footnotes, and task checkboxes", () => {
    const md = "---\ntitle: Doc\n---\n# Title\n\n- [x] Done <b>now</b> <https://example.com/x> [^1]\n";
    const segs = parseMarkdownForTTS(md);
    expect(segs[0]!.kind).toBe("heading");
    expect(segs[0]!.displayText).toBe("Title");
    expect(segs[1]!.kind).toBe("list-item");
    expect(segs[1]!.displayText).toContain("Done now");
    expect(segs[1]!.displayText).not.toContain("[x]");
    expect(segs[1]!.displayText).not.toContain("<b>");
  });

  it("splits long paragraphs into bounded chunks at sentence boundaries", () => {
    const sentence = "This is a moderately long sentence used to test paragraph splitting behavior.";
    const long = Array.from({ length: 30 }, (_, i) => `Sentence ${i + 1} says ${sentence}`).join(" ");
    expect(long.length).toBeGreaterThan(MAX_SEGMENT_CHARS);
    const chunks = splitLongText(long, MAX_SEGMENT_CHARS);
    expect(chunks.length).toBeGreaterThan(1);
    for (const chunk of chunks) {
      expect(chunk.length).toBeLessThanOrEqual(MAX_SEGMENT_CHARS);
      expect(chunk.trim()).toBe(chunk);
    }
    expect(chunks.join(" ").replace(/\s+/g, " ")).toBe(long.replace(/\s+/g, " "));

    const segs = parseMarkdownForTTS(`# Big\n\n${long}\n`);
    expect(segs.filter((s) => s.kind === "paragraph").length).toBe(chunks.length);
  });

  it("handles empty input and plain helper transforms", () => {
    expect(parseMarkdownForTTS("")).toEqual([]);
    expect(parseMarkdownForTTS("   \n\n---\n")).toEqual([]);
    expect(stripInlineMarkup("**Bold** and _italic_")).toBe("Bold and italic");
    expect(toSpokenText("A & B -> C")).toBe("A and B to C");
  });
});
