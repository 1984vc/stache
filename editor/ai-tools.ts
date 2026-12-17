import type { Editor, JSONContent } from "@tiptap/core";
import type { MarkdownManager } from "@tiptap/markdown";

export interface ActiveSelection {
  from: number;
  to: number;
}

export interface EditorToolContext {
  editor: Editor;
  manager: MarkdownManager;
  filePath?: string;
  getActiveSelection: () => ActiveSelection | null;
}

export interface EditorToolResult {
  ok: boolean;
  docChanged: boolean;
  output: unknown;
  /** Replacement range to track after a selection edit, or null to clear. */
  newSelection?: ActiveSelection | null;
}

export interface AIToolCall {
  id: string;
  type: "function";
  function: {
    name: string;
    arguments: string;
  };
}

export interface AIToolDefinition {
  type: "function";
  function: {
    name: string;
    description: string;
    parameters: Record<string, unknown>;
  };
}

export const AI_TOOL_DEFINITIONS: AIToolDefinition[] = [
  {
    type: "function",
    function: {
      name: "read_document",
      description:
        "Read the current markdown document. Returns a paginated slice plus the heading outline. Call this before editing unless you are only rewriting the active selection.",
      parameters: {
        type: "object",
        properties: {
          offset: { type: "integer", description: "Character offset to start reading from (default 0)." },
          limit: { type: "integer", description: "Max characters to return (default 24000, max 32000)." },
        },
      },
    },
  },
  {
    type: "function",
    function: {
      name: "read_selection",
      description:
        "Read the markdown for the user's currently highlighted selection. Use this when the user asks to rewrite, fix, or replace selected text.",
      parameters: { type: "object", properties: {} },
    },
  },
  {
    type: "function",
    function: {
      name: "replace_selection",
      description:
        "Replace the user's highlighted selection with new markdown. Fails if there is no highlighted selection.",
      parameters: {
        type: "object",
        properties: {
          markdown: { type: "string", description: "Replacement markdown content." },
        },
        required: ["markdown"],
      },
    },
  },
  {
    type: "function",
    function: {
      name: "edit_document",
      description:
        "Replace exact existing text in the markdown document with new text. Accepts either a single old_text/new_text or an atomic edits[] array for multi-hunk updates. Retries typographic quote/dash and trailing-whitespace mismatches when unique.",
      parameters: {
        type: "object",
        properties: {
          old_text: { type: "string", description: "Exact existing markdown text to replace." },
          new_text: { type: "string", description: "Replacement markdown text." },
          replace_all: { type: "boolean", description: "Replace every occurrence (default false)." },
          edits: {
            type: "array",
            description: "Atomic list of {old_text, new_text, replace_all?} edits applied in order.",
            items: {
              type: "object",
              properties: {
                old_text: { type: "string" },
                new_text: { type: "string" },
                replace_all: { type: "boolean" },
              },
              required: ["old_text", "new_text"],
            },
          },
        },
      },
    },
  },
  {
    type: "function",
    function: {
      name: "insert_content",
      description:
        "Insert new markdown content into the document at the top, bottom, cursor, or immediately after a named heading.",
      parameters: {
        type: "object",
        properties: {
          position: {
            type: "string",
            enum: ["top", "bottom", "cursor", "after_heading"],
            description: "Where to insert the content.",
          },
          heading: {
            type: "string",
            description: "Heading text to insert after (required when position is after_heading).",
          },
          markdown: { type: "string", description: "Markdown content to insert." },
        },
        required: ["position", "markdown"],
      },
    },
  },
];

function parseArgs(raw: unknown): Record<string, any> {
  if (typeof raw === "string") {
    if (!raw.trim()) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  }
  if (raw && typeof raw === "object") return raw as Record<string, any>;
  return {};
}

function parseMarkdownNodes(manager: MarkdownManager, markdown: string): JSONContent[] {
  const parsed = manager.parse(markdown);
  if (parsed && parsed.type === "doc" && Array.isArray(parsed.content)) {
    return parsed.content;
  }
  return parsed ? [parsed] : [];
}

function serializeSelection(ctx: EditorToolContext, sel: ActiveSelection): string {
  const { editor, manager } = ctx;
  const doc = editor.state.doc;
  const from = Math.max(0, Math.min(sel.from, doc.content.size));
  const to = Math.max(from, Math.min(sel.to, doc.content.size));
  if (to <= from) return "";
  const slice = doc.slice(from, to);
  const nodes: JSONContent[] = [];
  slice.content.forEach((node) => {
    nodes.push(node.toJSON() as JSONContent);
  });
  if (nodes.length === 0) return "";
  try {
    return manager.serialize({ type: "doc", content: nodes } as JSONContent).trim();
  } catch {
    return doc.textBetween(from, to, "\n");
  }
}

function headingOutline(editor: Editor): { level: number; text: string }[] {
  const out: { level: number; text: string }[] = [];
  editor.state.doc.descendants((node) => {
    if (node.type.name === "heading") {
      out.push({ level: Number(node.attrs.level) || 1, text: node.textContent.trim() });
    }
  });
  return out;
}

function currentMarkdown(ctx: EditorToolContext): string {
  return ctx.manager.serialize(ctx.editor.getJSON() as JSONContent);
}

function runReadDocument(ctx: EditorToolContext, args: Record<string, any>): EditorToolResult {
  const markdown = currentMarkdown(ctx);
  const totalChars = markdown.length;
  const offset = Math.max(0, Math.min(Number.isFinite(args.offset) ? Math.floor(args.offset) : 0, totalChars));
  const rawLimit = Number.isFinite(args.limit) ? Math.floor(args.limit) : 24000;
  const limit = Math.max(500, Math.min(rawLimit, 32000));
  const content = markdown.slice(offset, offset + limit);
  const nextOffset = offset + content.length;
  return {
    ok: true,
    docChanged: false,
    output: {
      filePath: ctx.filePath || "",
      totalChars,
      offset,
      content,
      truncated: nextOffset < totalChars,
      nextOffset: nextOffset < totalChars ? nextOffset : null,
      wordCount: markdown.trim() ? markdown.trim().split(/\s+/).length : 0,
      headings: headingOutline(ctx.editor),
    },
  };
}

function runReadSelection(ctx: EditorToolContext): EditorToolResult {
  const sel = ctx.getActiveSelection();
  if (!sel) {
    return {
      ok: true,
      docChanged: false,
      output: { hasSelection: false, markdown: "", wordCount: 0 },
    };
  }
  const markdown = serializeSelection(ctx, sel);
  return {
    ok: true,
    docChanged: false,
    output: {
      hasSelection: markdown.length > 0,
      from: sel.from,
      to: sel.to,
      markdown,
      wordCount: markdown.trim() ? markdown.trim().split(/\s+/).length : 0,
    },
  };
}

function runReplaceSelection(ctx: EditorToolContext, args: Record<string, any>): EditorToolResult {
  const sel = ctx.getActiveSelection();
  if (!sel) {
    return {
      ok: false,
      docChanged: false,
      output: { error: "No active selection. Use edit_document or insert_content instead." },
    };
  }
  const markdown = typeof args.markdown === "string" ? args.markdown : "";
  if (!markdown.trim()) {
    return { ok: false, docChanged: false, output: { error: "markdown must not be empty." } };
  }
  const doc = ctx.editor.state.doc;
  const from = Math.max(0, Math.min(sel.from, doc.content.size));
  const to = Math.max(from, Math.min(sel.to, doc.content.size));
  if (to <= from) {
    return { ok: false, docChanged: false, output: { error: "Selection is empty." } };
  }
  const nodes = parseMarkdownNodes(ctx.manager, markdown);
  const ran = ctx.editor
    .chain()
    .focus()
    .insertContentAt({ from, to }, nodes as any)
    .run();
  const next = ctx.editor.state.selection;
  const newSelection = next && next.to > next.from ? { from: next.from, to: next.to } : null;
  return {
    ok: ran,
    docChanged: ran,
    output: ran ? { ok: true, replacedChars: markdown.length } : { error: "Editor rejected the replacement." },
    newSelection,
  };
}

function foldTypographic(s: string): string {
  return s
    .replace(/[\u2018\u2019\u201A\u201B]/g, "'")
    .replace(/[\u201C\u201D\u201E\u201F]/g, '"')
    .replace(/[\u2010-\u2015\u2212]/g, "-")
    .replace(/[\u00A0\u2002\u2003\u2009\u202F]/g, " ");
}

function findOffsets(haystack: string, needle: string): number[] {
  const out: number[] = [];
  if (!needle) return out;
  let pos = 0;
  while (true) {
    const i = haystack.indexOf(needle, pos);
    if (i < 0) break;
    out.push(i);
    pos = i + needle.length;
  }
  return out;
}

function applySingleMarkdownReplace(
  markdown: string,
  oldText: string,
  newText: string,
  replaceAll: boolean,
): { ok: true; next: string; count: number } | { ok: false; error: string } {
  if (!oldText) return { ok: false, error: "old_text must be a non-empty string." };

  const normDoc = markdown.replace(/\r\n/g, "\n");
  const normOld = oldText.replace(/\r\n/g, "\n");
  const normNew = newText.replace(/\r\n/g, "\n");

  const exact = findOffsets(normDoc, normOld);
  if (exact.length > 0) {
    if (exact.length > 1 && !replaceAll) {
      return { ok: false, error: `old_text matched ${exact.length} times. Include more surrounding context or set replace_all: true.` };
    }
    const next = replaceAll ? normDoc.split(normOld).join(normNew) : normDoc.replace(normOld, () => normNew);
    return { ok: true, next, count: replaceAll ? exact.length : 1 };
  }

  // Fallback 1: typographic quotes/dashes/spaces (1:1 UTF-16 code unit mapping).
  const foldedDoc = foldTypographic(normDoc);
  const foldedOld = foldTypographic(normOld);
  const typo = findOffsets(foldedDoc, foldedOld);
  if (typo.length > 0) {
    if (typo.length > 1 && !replaceAll) {
      return { ok: false, error: `old_text matched ${typo.length} times. Include more surrounding context or set replace_all: true.` };
    }
    const spans = replaceAll ? typo : [typo[0]!];
    let out = "";
    let prev = 0;
    for (const start of spans) {
      out += normDoc.slice(prev, start) + normNew;
      prev = start + foldedOld.length;
    }
    out += normDoc.slice(prev);
    return { ok: true, next: out, count: spans.length };
  }

  // Fallback 2: trailing whitespace per line ignored.
  const oldLines = normOld.split("\n").map((l) => l.replace(/[ \t]+$/, ""));
  const docLines = normDoc.split("\n");
  const starts: number[] = [];
  const ends: number[] = [];
  let cursor = 0;
  for (const line of docLines) {
    starts.push(cursor);
    ends.push(cursor + line.length);
    cursor += line.length + 1;
  }
  const lineSpans: [number, number][] = [];
  for (let i = 0; i <= docLines.length - oldLines.length; ) {
    let match = true;
    for (let j = 0; j < oldLines.length; j += 1) {
      if ((docLines[i + j] || "").replace(/[ \t]+$/, "") !== oldLines[j]) {
        match = false;
        break;
      }
    }
    if (match) {
      lineSpans.push([starts[i]!, ends[i + oldLines.length - 1]!]);
      i += oldLines.length;
    } else {
      i += 1;
    }
  }
  if (lineSpans.length > 0) {
    if (lineSpans.length > 1 && !replaceAll) {
      return { ok: false, error: `old_text matched ${lineSpans.length} times. Include more surrounding context or set replace_all: true.` };
    }
    const spans = replaceAll ? lineSpans : [lineSpans[0]!];
    let out = "";
    let prev = 0;
    for (const [s, e] of spans) {
      out += normDoc.slice(prev, s) + normNew;
      prev = e;
    }
    out += normDoc.slice(prev);
    return { ok: true, next: out, count: spans.length };
  }

  return {
    ok: false,
    error: "old_text was not found in the current markdown. Call read_document to inspect the exact text.",
  };
}

function runEditDocument(ctx: EditorToolContext, args: Record<string, any>): EditorToolResult {
  const batch: { old_text: string; new_text: string; replace_all?: boolean }[] =
    Array.isArray(args.edits) && args.edits.length > 0
      ? args.edits
      : [{ old_text: args.old_text, new_text: args.new_text, replace_all: args.replace_all }];

  const original = currentMarkdown(ctx);
  let cur = original;
  let totalReplacements = 0;
  for (let i = 0; i < batch.length; i += 1) {
    const item = batch[i]!;
    const res = applySingleMarkdownReplace(
      cur,
      typeof item.old_text === "string" ? item.old_text : "",
      typeof item.new_text === "string" ? item.new_text : "",
      !!item.replace_all,
    );
    if (!res.ok) {
      return { ok: false, docChanged: false, output: { error: `edit ${i + 1}: ${res.error}` } };
    }
    cur = res.next;
    totalReplacements += res.count;
  }
  if (cur === original) {
    return { ok: true, docChanged: false, output: { ok: true, applied: batch.length, replacements: 0 } };
  }
  const parsed = ctx.manager.parse(cur);
  const ran = ctx.editor.chain().focus().setContent(parsed).run();
  return {
    ok: ran,
    docChanged: ran,
    output: ran
      ? { ok: true, applied: batch.length, replacements: totalReplacements }
      : { error: "Editor rejected the edit." },
    newSelection: null,
  };
}

function findInsertAfterHeading(editor: Editor, heading: string): number | null {
  const target = heading.trim().toLowerCase();
  if (!target) return null;
  const headings: { offset: number; level: number; text: string; end: number }[] = [];
  const doc = editor.state.doc;
  doc.forEach((node, offset) => {
    if (node.type.name === "heading") {
      headings.push({
        offset,
        level: Number(node.attrs.level) || 1,
        text: node.textContent.trim().toLowerCase(),
        end: offset + node.nodeSize,
      });
    }
  });
  const match =
    headings.find((h) => h.text === target) ||
    headings.find((h) => h.text.includes(target) || target.includes(h.text));
  if (!match) return null;
  const next = headings.find((h) => h.offset > match.offset && h.level <= match.level);
  return next ? next.offset : doc.content.size;
}

function runInsertContent(ctx: EditorToolContext, args: Record<string, any>): EditorToolResult {
  const position = String(args.position || "bottom");
  const markdown = typeof args.markdown === "string" ? args.markdown : "";
  if (!markdown.trim()) {
    return { ok: false, docChanged: false, output: { error: "markdown must not be empty." } };
  }
  const nodes = parseMarkdownNodes(ctx.manager, markdown);
  const doc = ctx.editor.state.doc;
  let pos: number;
  if (position === "top") {
    pos = 0;
  } else if (position === "cursor") {
    pos = ctx.editor.state.selection.from;
  } else if (position === "after_heading") {
    const found = findInsertAfterHeading(ctx.editor, typeof args.heading === "string" ? args.heading : "");
    if (found === null) {
      return {
        ok: false,
        docChanged: false,
        output: { error: `Heading ${JSON.stringify(args.heading || "")} was not found.` },
      };
    }
    pos = found;
  } else if (position === "bottom") {
    pos = doc.content.size;
  } else {
    return { ok: false, docChanged: false, output: { error: `Unknown position: ${position}` } };
  }
  const ran = ctx.editor.chain().focus().insertContentAt(pos, nodes as any).run();
  return {
    ok: ran,
    docChanged: ran,
    output: ran ? { ok: true, insertedChars: markdown.length } : { error: "Editor rejected the insertion." },
  };
}

export function executeEditorTool(
  ctx: EditorToolContext,
  name: string,
  rawArgs: unknown,
): EditorToolResult {
  let args: Record<string, any>;
  try {
    args = parseArgs(rawArgs);
  } catch (err: any) {
    return {
      ok: false,
      docChanged: false,
      output: { error: `Invalid tool arguments: ${err?.message || "not valid JSON"}` },
    };
  }
  try {
    switch (name) {
      case "read_document":
        return runReadDocument(ctx, args);
      case "read_selection":
        return runReadSelection(ctx);
      case "replace_selection":
        return runReplaceSelection(ctx, args);
      case "edit_document":
        return runEditDocument(ctx, args);
      case "insert_content":
        return runInsertContent(ctx, args);
      default:
        return { ok: false, docChanged: false, output: { error: `Unknown tool: ${name}` } };
    }
  } catch (err: any) {
    return {
      ok: false,
      docChanged: false,
      output: { error: err?.message || "Tool execution failed." },
    };
  }
}
