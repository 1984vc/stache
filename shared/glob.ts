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
 */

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
    if (body.startsWith("!") || body.startsWith("^")) {
      body = `^${body.slice(1)}`;
    }
    return { source: `[${body.replace(/\\/g, "\\\\")}]`, index: close + 1 };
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
  return new RegExp(`^${source}$`);
}

export function matchGlob(pattern: string, path: string): boolean {
  const cleanPattern = pattern.trim().replace(/\\/g, "/");
  if (!cleanPattern) return false;
  const cleanPath = path.replace(/\\/g, "/").replace(/^\/+/, "");
  const target = cleanPattern.includes("/")
    ? cleanPath
    : cleanPath.slice(cleanPath.lastIndexOf("/") + 1);
  return globToRegExp(cleanPattern).test(target);
}
