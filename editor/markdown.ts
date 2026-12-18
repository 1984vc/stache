import type { AnyExtension, JSONContent } from "@tiptap/core";
import { MarkdownManager } from "@tiptap/markdown";

/**
 * Clean prose text encoding for Markdown serialization.
 *
 * `@tiptap/markdown`'s default `encodeTextForMarkdown` runs `encodeHtmlEntities`
 * and escapes every `[\\`*_[\]~]` character on all non-code text nodes, turning
 * ordinary prose like `Outline & Snippets`, `2026 -> 2027`, and `[Ramy, help here]`
 * into `&amp;`, `-&gt;`, and `\[Ramy, help here\]`.
 *
 * We only escape characters that would genuinely break Markdown parsing:
 *   - `<` when starting an HTML tag/comment (`<div`, `</p`, `<!--`, `<!DOCTYPE`)
 *   - backticks (`` ` ``) so literal backticks do not open an inline code span
 *   - `[` only when followed by `...](` or `...][` link syntax
 */
export function encodeProseForMarkdown(text: string): string {
  return text
    .replace(/<(?=[a-zA-Z/!?])/g, "&lt;")
    .replace(/`/g, "\\`")
    .replace(/\[(?=[^\]]*\]\s*[(\[])/g, "\\[");
}

/**
 * Normalize serialized Markdown so trailing empty paragraphs (`&nbsp;`),
 * trailing hard-break double spaces (`  `), and redundant trailing blank lines
 * do not accumulate at the end of saved files.
 */
export function cleanSerializedMarkdown(raw: string): string {
  if (!raw) return "";
  let out = raw.replace(/\r\n/g, "\n");
  // Drop trailing blank lines, whitespace-only lines, and TipTap empty-paragraph `&nbsp;` markers.
  out = out.replace(/(?:\n(?:[ \t]|&nbsp;|\u00A0)*)+$/, "");
  // Drop trailing double-space hard-break markers left on the final line.
  out = out.replace(/[ \t]+$/, "");
  if (out.replace(/&nbsp;/g, "").replace(/\u00A0/g, "").trim() === "") {
    return "";
  }
  return out + "\n";
}

type InternalMarkdownManager = MarkdownManager & {
  codeTypes?: Set<string>;
  encodeTextForMarkdown?: (text: string, node: JSONContent, parentNode?: JSONContent) => string;
};

/**
 * Build a TipTap MarkdownManager that preserves clean, human-readable Markdown
 * on save instead of HTML-encoding `&`/`>` and backslash-escaping prose.
 */
export function createMarkdownManager(extensions: AnyExtension[]): MarkdownManager {
  const manager = new MarkdownManager({ extensions }) as InternalMarkdownManager;
  const codeTypes: Set<string> = manager.codeTypes ?? new Set(["code", "codeBlock"]);

  manager.encodeTextForMarkdown = (text: string, node: JSONContent, parentNode?: JSONContent): string => {
    const parentIsCode = parentNode?.type != null && codeTypes.has(parentNode.type);
    const hasCodeMark = (node?.marks ?? []).some((m: unknown) => {
      const t = typeof m === "string" ? m : (m as { type?: string })?.type;
      return t != null && codeTypes.has(t);
    });
    if (parentIsCode || hasCodeMark) {
      return text;
    }
    return encodeProseForMarkdown(text);
  };

  const baseSerialize = manager.serialize.bind(manager);
  manager.serialize = (docOrContent: JSONContent): string => {
    return cleanSerializedMarkdown(baseSerialize(docOrContent));
  };

  return manager;
}
