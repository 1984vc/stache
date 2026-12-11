/**
 * Comment validation shared by the Worker and its tests.
 *
 * Comments live in each stache's Durable Object (`StashState`), not in R2:
 * they are discussion, not published content. Keeping the validation here
 * means the API and the CLI cannot drift on what a comment may contain.
 */

export const MAX_COMMENT_BODY = 4000;
export const MAX_COMMENT_ANCHOR = 300;
export const MAX_COMMENTS_PER_STACHE = 500;

export interface CommentDraft {
  body: string;
  /** File the note is about; `""` means the stache as a whole. */
  file: string;
  /** Optional heading/text quote that scopes the note inside the file. */
  anchor: string;
}

export type CommentValidation =
  | { ok: true; value: CommentDraft }
  | { ok: false; message: string };

function cleanLine(value: string): string {
  return value.replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, "").trim();
}

export function normalizeCommentInput(input: unknown): CommentValidation {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    return { ok: false, message: "A JSON object is required." };
  }
  const raw = input as { body?: unknown; file?: unknown; anchor?: unknown };

  if (typeof raw.body !== "string") {
    return { ok: false, message: "A comment needs a body." };
  }
  const body = cleanLine(raw.body.replace(/\r\n/g, "\n"));
  if (!body) return { ok: false, message: "A comment needs a body." };
  if (body.length > MAX_COMMENT_BODY) {
    return { ok: false, message: `Comments must stay under ${MAX_COMMENT_BODY} characters.` };
  }

  if (raw.file !== undefined && typeof raw.file !== "string") {
    return { ok: false, message: "file must be a file path." };
  }
  const file = cleanLine((raw.file as string | undefined) ?? "").replace(/^\/+/, "");
  if (file.length > 512) return { ok: false, message: "That file path is too long." };

  if (raw.anchor !== undefined && typeof raw.anchor !== "string") {
    return { ok: false, message: "anchor must be a string." };
  }
  const anchor = cleanLine((raw.anchor as string | undefined) ?? "").slice(0, MAX_COMMENT_ANCHOR);

  return { ok: true, value: { body, file, anchor } };
}

/** Comments are readable by anyone with read access, but a note must point at a real file. */
export function fileExistsForComment(file: string, paths: string[]): boolean {
  if (!file) return true;
  return paths.includes(file);
}
