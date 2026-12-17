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
        "Replace exact existing text in the markdown document with new text. old_text must match the current markdown exactly. If it occurs more than once, include more surrounding context or set replace_all.",
      parameters: {
        type: "object",
        properties: {
          old_text: { type: "string", description: "Exact existing markdown text to replace." },
          new_text: { type: "string", description: "Replacement markdown text." },
          replace_all: { type: "boolean", description: "Replace every occurrence (default false)." },
        },
        required: ["old_text", "new_text"],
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

function runEditDocument(ctx: EditorToolContext, args: Record<string, any>): EditorToolResult {
  const oldText = typeof args.old_text === "string" ? args.old_text : "";
  const newText = typeof args.new_text === "string" ? args.new_text : "";
  const replaceAll = !!args.replace_all;
  if (!oldText) {
    return { ok: false, docChanged: false, output: { error: "old_text must be a non-empty string." } };
  }
  const markdown = currentMarkdown(ctx);
  let count = 0;
  let idx = markdown.indexOf(oldText);
  while (idx !== -1) {
    count += 1;
    idx = markdown.indexOf(oldText, idx + oldText.length);
  }
  if (count === 0) {
    return {
      ok: false,
      docChanged: false,
      output: {
        error: "old_text was not found in the current markdown. Call read_document to inspect the exact text.",
      },
    };
  }
  if (count > 1 && !replaceAll) {
    return {
      ok: false,
      docChanged: false,
      output: {
        error: `old_text matched ${count} times. Include more surrounding context or set replace_all: true.`,
      },
    };
  }
  const nextMarkdown = replaceAll
    ? markdown.split(oldText).join(newText)
    : markdown.replace(oldText, () => newText);
  if (nextMarkdown === markdown) {
    return { ok: true, docChanged: false, output: { ok: true, replacements: 0 } };
  }
  const parsed = ctx.manager.parse(nextMarkdown);
  const ran = ctx.editor.chain().focus().setContent(parsed).run();
  return {
    ok: ran,
    docChanged: ran,
    output: ran ? { ok: true, replacements: replaceAll ? count : 1 } : { error: "Editor rejected the edit." },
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
