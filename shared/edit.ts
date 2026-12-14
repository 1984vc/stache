/**
 * Coding-agent-style exact string edits for text files.
 *
 * The semantics match the familiar `edit` tools: `oldString` must appear
 * exactly once unless `replaceAll: true`; `edits[]` applies a sequence of
 * replacements in order; `append` / `prepend` add text at the edges. Nothing
 * is fuzzy: an edit either matches the file exactly or fails without writing.
 */

export interface TextEdit {
  oldString: string;
  newString: string;
  replaceAll?: boolean;
}

export interface EditRequest {
  oldString?: string;
  newString?: string;
  replaceAll?: boolean;
  edits?: TextEdit[];
  append?: string;
  prepend?: string;
}

export type EditOutcome =
  | { ok: true; text: string; replacements: number }
  | { ok: false; code: string; message: string };

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function normalizeEdit(raw: unknown, index: number): TextEdit | string {
  if (!isRecord(raw)) return `edits[${index}] must be an object with oldString and newString.`;
  const oldString = raw.oldString;
  const newString = raw.newString;
  if (typeof oldString !== "string" || oldString.length === 0) {
    return `edits[${index}].oldString must be a non-empty string.`;
  }
  if (typeof newString !== "string") {
    return `edits[${index}].newString must be a string.`;
  }
  if (raw.replaceAll !== undefined && typeof raw.replaceAll !== "boolean") {
    return `edits[${index}].replaceAll must be true or false.`;
  }
  return {
    oldString,
    newString,
    ...(raw.replaceAll === true ? { replaceAll: true } : {}),
  };
}

function applyOne(text: string, edit: TextEdit): EditOutcome {
  const { oldString, newString, replaceAll } = edit;
  if (oldString.length === 0) {
    return { ok: false, code: "bad_request", message: "oldString must not be empty." };
  }
  const first = text.indexOf(oldString);
  if (first === -1) {
    return {
      ok: false,
      code: "no_match",
      message:
        "oldString was not found in the file. Read the file again and copy the exact text, including whitespace and line endings.",
    };
  }
  if (replaceAll) {
    let output = "";
    let cursor = 0;
    let replacements = 0;
    for (;;) {
      const at = text.indexOf(oldString, cursor);
      if (at === -1) break;
      output += text.slice(cursor, at) + newString;
      cursor = at + oldString.length;
      replacements += 1;
    }
    output += text.slice(cursor);
    return { ok: true, text: output, replacements };
  }
  const second = text.indexOf(oldString, first + oldString.length);
  if (second !== -1) {
    let occurrences = 0;
    let cursor = 0;
    for (;;) {
      const at = text.indexOf(oldString, cursor);
      if (at === -1) break;
      occurrences += 1;
      cursor = at + oldString.length;
    }
    return {
      ok: false,
      code: "ambiguous_match",
      message: `oldString appears ${occurrences} times. Include more surrounding context to make it unique, or set replaceAll: true.`,
    };
  }
  return {
    ok: true,
    text: text.slice(0, first) + newString + text.slice(first + oldString.length),
    replacements: 1,
  };
}

export function applyTextEdits(source: string, request: unknown): EditOutcome {
  if (!isRecord(request)) {
    return { ok: false, code: "bad_request", message: "Edit request must be an object." };
  }
  const hasPair = request.oldString !== undefined || request.newString !== undefined;
  const hasEdits = request.edits !== undefined;
  const hasEdge = request.append !== undefined || request.prepend !== undefined;
  const modes = Number(hasPair) + Number(hasEdits) + Number(hasEdge);
  if (modes === 0) {
    return {
      ok: false,
      code: "bad_request",
      message: "Provide one edit mode: oldString/newString, edits[], or append/prepend.",
    };
  }
  if (modes > 1) {
    return {
      ok: false,
      code: "bad_request",
      message: "Use only one edit mode per call: oldString/newString, edits[], or append/prepend.",
    };
  }

  if (hasPair) {
    if (typeof request.oldString !== "string" || request.oldString.length === 0) {
      return { ok: false, code: "bad_request", message: "oldString must be a non-empty string." };
    }
    if (typeof request.newString !== "string") {
      return { ok: false, code: "bad_request", message: "newString must be a string." };
    }
    if (request.replaceAll !== undefined && typeof request.replaceAll !== "boolean") {
      return { ok: false, code: "bad_request", message: "replaceAll must be true or false." };
    }
    return applyOne(source, {
      oldString: request.oldString,
      newString: request.newString,
      ...(request.replaceAll === true ? { replaceAll: true } : {}),
    });
  }

  if (hasEdits) {
    if (!Array.isArray(request.edits) || request.edits.length === 0) {
      return { ok: false, code: "bad_request", message: "edits must be a non-empty array." };
    }
    const edits: TextEdit[] = [];
    for (let index = 0; index < request.edits.length; index += 1) {
      const normalized = normalizeEdit(request.edits[index], index);
      if (typeof normalized === "string") {
        return { ok: false, code: "bad_request", message: normalized };
      }
      edits.push(normalized);
    }
    let text = source;
    let replacements = 0;
    for (const edit of edits) {
      const outcome = applyOne(text, edit);
      if (!outcome.ok) return outcome;
      text = outcome.text;
      replacements += outcome.replacements;
    }
    return { ok: true, text, replacements };
  }

  if (request.append !== undefined && typeof request.append !== "string") {
    return { ok: false, code: "bad_request", message: "append must be a string." };
  }
  if (request.prepend !== undefined && typeof request.prepend !== "string") {
    return { ok: false, code: "bad_request", message: "prepend must be a string." };
  }
  const prefix = typeof request.prepend === "string" ? request.prepend : "";
  const suffix = typeof request.append === "string" ? request.append : "";
  return { ok: true, text: prefix + source + suffix, replacements: 0 };
}

/** Split text into display lines (1-based offsets in tools), ignoring a final newline. */
export function splitTextLines(text: string): string[] {
  if (text === "") return [];
  const lines = text.split(/\r?\n/);
  if (lines.length > 0 && lines[lines.length - 1] === "" && /\r?\n$/.test(text)) {
    lines.pop();
  }
  return lines;
}
