import { describe, expect, it } from "vitest";
import StarterKit from "@tiptap/starter-kit";
import TaskList from "@tiptap/extension-task-list";
import TaskItem from "@tiptap/extension-task-item";
import { TableKit } from "@tiptap/extension-table";
import Image from "@tiptap/extension-image";
import { Markdown } from "@tiptap/markdown";
import { cleanSerializedMarkdown, createMarkdownManager } from "../editor/markdown";

function makeManager() {
  return createMarkdownManager([
    StarterKit.configure({
      link: { openOnClick: false, autolink: true, defaultProtocol: "https" },
      heading: { levels: [1, 2, 3, 4] },
    }),
    TaskList,
    TaskItem.configure({ nested: true }),
    TableKit.configure({ table: { resizable: false } }),
    Image.configure({ inline: false, allowBase64: true }),
    Markdown.configure({ indentation: { style: "space", size: 2 } }),
  ]);
}

describe("editor markdown serializer", () => {
  it("preserves clean prose without HTML entities or needless backslash escapes", () => {
    const manager = makeManager();
    const input = [
      "# 2026 Year-End Firm Statement (Outline & Snippets)",
      "",
      "## 3. 2026 -> 2027: What We're Excited About",
      "",
      "[Ramy, help here] — a > b, a & b, and **Word of caution:** keep it crisp.",
      "",
      "Inline code `a & b -> <tag>` and a [real link](https://example.com).",
      "",
      "```ts",
      "const ok = a < b && c > d;",
      "```",
      "",
    ].join("\n");

    const parsed = manager.parse(input);
    const out = manager.serialize(parsed);

    expect(out).not.toContain("&amp;");
    expect(out).not.toContain("&gt;");
    expect(out).not.toContain("\\[Ramy");
    expect(out).not.toContain("\\**");
    expect(out).toContain("# 2026 Year-End Firm Statement (Outline & Snippets)");
    expect(out).toContain("## 3. 2026 -> 2027: What We're Excited About");
    expect(out).toContain("[Ramy, help here]");
    expect(out).toContain("**Word of caution:**");
    expect(out).toContain("`a & b -> <tag>`");
    expect(out).toContain("[real link](https://example.com)");
    expect(out).toContain("const ok = a < b && c > d;");

    // Round-trip idempotency.
    const second = manager.serialize(manager.parse(out));
    expect(second).toBe(out);
  });

  it("strips trailing empty paragraphs, &nbsp; markers, and double-space lines", () => {
    const manager = makeManager();
    const doc = {
      type: "doc",
      content: [
        { type: "paragraph", content: [{ type: "text", text: "Final paragraph." }] },
        { type: "paragraph", content: [] },
        { type: "paragraph", content: [] },
        { type: "paragraph", content: [{ type: "hardBreak" }, { type: "hardBreak" }] },
      ],
    };

    const out = manager.serialize(doc);
    expect(out).toBe("Final paragraph.\n");
    expect(cleanSerializedMarkdown("hello  \n  \n&nbsp;\n  \n")).toBe("hello\n");
    expect(cleanSerializedMarkdown("")).toBe("");
    expect(cleanSerializedMarkdown("&nbsp;\n  \n")).toBe("");
  });

  it("escapes literal HTML tags in prose while keeping comparisons literal", () => {
    const manager = makeManager();
    const doc = {
      type: "doc",
      content: [
        {
          type: "paragraph",
          content: [{ type: "text", text: "Use <div> carefully when x < 5 and y > 2" }],
        },
      ],
    };
    const out = manager.serialize(doc);
    expect(out).toBe("Use &lt;div> carefully when x < 5 and y > 2\n");
  });
});
