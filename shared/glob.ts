/**
 * A small dependency-free glob matcher for file paths.
 *
 * Supports the syntax coding agents expect from `glob` tools:
 *
 *   `*`       any run of characters within one path segment
 *   `**`      any number of path segments (including none when followed by `/`)
 *   `?`       one character within a segment
 *   `[abc]`   one character from the class; `[!abc]` / `[^abc]` negates it
 *   `{a,b}`   alternation
 *
 * A pattern without `/` matches against the basename, so `*.md` finds
 * markdown files at any depth. Patterns containing `/` match the whole path.
 * Matching is case-sensitive because R2 keys are case-sensitive.
 *
 * Invalid patterns (for example an inverted class range like `[z-a]`) throw a
 * `GlobPatternError`, which callers turn into a `400 bad_request`.
 */

export class GlobPatternError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "GlobPatternError";
  }
}

function escapeRegexChar(ch: string): string {
  return /[.*+?^${}()|[\]\\]/.test(ch) ? `\\${ch}` : ch;
}

interface ParsedPiece {
  source: string;
  index: number;
}

function parseAlternation(pattern: string, start: number): ParsedPiece | null {
  const alternatives: string[] = [];
  let current = "";
  let index = start;
  while (index < pattern.length) {
    const ch = pattern[index]!;
    if (ch === "}") {
      alternatives.push(current);
      return { source: `(?:${alternatives.join("|")})`, index: index + 1 };
    }
    if (ch === ",") {
      alternatives.push(current);
      current = "";
      index += 1;
      continue;
    }
    const parsed = parsePiece(pattern, index);
    current += parsed.source;
    index = parsed.index;
  }
  return null;
}

function parsePiece(pattern: string, index: number): ParsedPiece {
  const ch = pattern[index]!;
  if (ch === "*") {
    if (pattern[index + 1] === "*") {
      let end = index;
      while (pattern[end] === "*") end += 1;
      if (pattern[end] === "/") {
        return { source: "(?:.*/)?", index: end + 1 };
      }
      return { source: ".*", index: end };
    }
    return { source: "[^/]*", index: index + 1 };
  }
  if (ch === "?") {
    return { source: "[^/]", index: index + 1 };
  }
  if (ch === "[") {
    const close = pattern.indexOf("]", index + 1);
    if (close === -1) {
      return { source: "\\[", index: index + 1 };
    }
    let body = pattern.slice(index + 1, close);
    if (body.length === 0) {
      throw new GlobPatternError("Empty character class in glob pattern.");
    }
    const negated = body.startsWith("!") || body.startsWith("^");
    if (negated) body = body.slice(1);
    if (body.length === 0) {
      throw new GlobPatternError("Empty character class in glob pattern.");
    }
    body = body.replace(/\\/g, "\\\\");
    // A negated class must never cross a path separator.
    return { source: negated ? `[^/${body}]` : `[${body}]`, index: close + 1 };
  }
  if (ch === "{") {
    const parsed = parseAlternation(pattern, index + 1);
    if (parsed) return parsed;
    return { source: "\\{", index: index + 1 };
  }
  return { source: escapeRegexChar(ch), index: index + 1 };
}

export function globToRegExp(pattern: string): RegExp {
  let normalized = pattern.trim().replace(/\\/g, "/");
  if (normalized.startsWith("./")) normalized = normalized.slice(2);
  normalized = normalized.replace(/^\/+/, "");
  let source = "";
  let index = 0;
  while (index < normalized.length) {
    const parsed = parsePiece(normalized, index);
    source += parsed.source;
    index = parsed.index;
  }
  try {
    return new RegExp(`^${source}$`);
  } catch (error) {
    throw new GlobPatternError(
      `Invalid glob pattern “${pattern}”: ${error instanceof Error ? error.message : String(error)}`,
    );
  }
}

/**
 * Validate and compile a glob once. The returned matcher can be reused for
 * every candidate path without recompiling the expression.
 */
export function compileGlob(pattern: string): (path: string) => boolean {
  const cleanPattern = pattern.trim().replace(/\\/g, "/");
  if (!cleanPattern) return () => false;
  const regex = globToRegExp(cleanPattern);
  const matchWholePath = cleanPattern.includes("/");
  return (path: string) => {
    const cleanPath = path.replace(/\\/g, "/").replace(/^\/+/, "");
    const target = matchWholePath
      ? cleanPath
      : cleanPath.slice(cleanPath.lastIndexOf("/") + 1);
    return regex.test(target);
  };
}

export function matchGlob(pattern: string, path: string): boolean {
  return compileGlob(pattern)(path);
}
