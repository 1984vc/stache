/**
 * Pure helpers for the upload API, kept free of runtime dependencies so the
 * Worker, the CLI and unit tests can all use them.
 */
import {
  STASH_NAME_RE,
  type EntryMode,
  type StashFile,
  type StashKind,
} from "./types";

/** A single upload request may not exceed this. */
export const MAX_UPLOAD_BYTES = 50 * 1024 * 1024;
export const MAX_UPLOAD_SEGMENTS = 8;
export const MAX_SEGMENT_LENGTH = 128;
export const MAX_PATH_LENGTH = 512;

/**
 * Turn a human name into a URL-safe stem. "LP docs (Sept)" -> "lp-docs-sept".
 * Accents are stripped rather than transliterated; anything else is a dash.
 */
export function slugifyName(value: string): string {
  const stem = value
    .normalize("NFKD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/['’`]/g, "")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 48)
    .replace(/-+$/g, "");
  return stem || "stash";
}

const ALPHABET = "0123456789abcdefghijklmnopqrstuvwxyz";

function defaultRandom(): number {
  const buffer = new Uint32Array(1);
  crypto.getRandomValues(buffer);
  return (buffer[0] ?? 0) / 2 ** 32;
}

/** Four lowercase base-36 characters. */
export function randomSuffix(random: () => number = defaultRandom): string {
  let value = Math.floor(random() * 36 ** 4) % 36 ** 4;
  let suffix = "";
  for (let index = 0; index < 4; index += 1) {
    suffix = ALPHABET[value % 36] + suffix;
    value = Math.floor(value / 36);
  }
  return suffix;
}

/** "LP docs" -> "lp-docs-a3f9". */
export function suffixedName(stem: string, suffix: string): string {
  const base = stem.slice(0, 64 - suffix.length - 1);
  return `${base}-${suffix}`;
}

export function isMarkdownPath(path: string): boolean {
  return /\.(md|markdown)$/i.test(path);
}

/**
 * Validate a slash-separated relative path from an upload URL. Segments have
 * already been percent-decoded by the caller. Returns null when the path is
 * unsafe; a hidden segment (`.foo`) is refused so uploads cannot clobber
 * build metadata.
 */
export function sanitizeUploadPath(raw: string): string | null {
  if (!raw || raw.length > MAX_PATH_LENGTH) return null;
  if (raw.startsWith("/") || raw.endsWith("/")) return null;
  const segments = raw.split("/");
  if (segments.length === 0 || segments.length > MAX_UPLOAD_SEGMENTS) return null;
  for (const segment of segments) {
    if (!segment || segment.length > MAX_SEGMENT_LENGTH) return null;
    if (segment === "." || segment === "..") return null;
    if (segment.startsWith(".")) return null;
    if (/[/\\\u0000-\u001f\u007f]/.test(segment)) return null;
    if (segment.trim() !== segment) return null;
  }
  return segments.join("/");
}

/** Decode each URL segment, rejecting encoded separators and bad escapes. */
export function decodeUploadPath(rawPathname: string): string | null {
  const parts = rawPathname.split("/").filter((part) => part !== "");
  if (parts.length === 0) return null;
  const decoded: string[] = [];
  for (const part of parts) {
    let value: string;
    try {
      value = decodeURIComponent(part);
    } catch {
      return null;
    }
    if (value.includes("/") || value.includes("\\")) return null;
    decoded.push(value);
  }
  return sanitizeUploadPath(decoded.join("/"));
}

/** Where a `.md` source is published: next to the source, with `.html`. */
export function htmlPathForMarkdown(path: string): string {
  return path.replace(/\.(md|markdown)$/i, ".html");
}

function isHtmlPath(path: string): boolean {
  return /\.x?html?$/i.test(path);
}

/**
 * Paths a rendered markdown page occupies. A `.html` file claimed by a
 * `.md` source is its generated output, not a second document.
 */
export function markdownOutputPaths(files: { path: string }[]): Set<string> {
  return new Set(files.filter((file) => isMarkdownPath(file.path)).map((file) => htmlPathForMarkdown(file.path)));
}

export function isGeneratedMarkdownPath(files: { path: string }[], path: string): boolean {
  return isHtmlPath(path) && markdownOutputPaths(files).has(path);
}

/** The `.md` source that generates `path`, when `path` is a rendered mirror. */
export function markdownSourceFor(files: { path: string }[], path: string): string | null {
  if (!isHtmlPath(path)) return null;
  return (
    files.find((file) => isMarkdownPath(file.path) && htmlPathForMarkdown(file.path) === path)?.path ??
    null
  );
}

/**
 * What counts as a document for the landing-page rule. Assets never do: a
 * packet with a PDF and a logo still lands on the PDF.
 */
export function isDocumentPath(path: string): boolean {
  return isMarkdownPath(path) || isHtmlPath(path) || /\.pdf$/i.test(path);
}

/**
 * Which page a bare `/s/<name>/` serves. This is a function of the file *set*,
 * not upload order:
 *
 *   pinned entry -> that path (an empty pin means the folder view)
 *   index.html   -> index.html
 *   one file     -> that file
 *   one document -> that document
 *   otherwise    -> "" (the folder view)
 *
 * A markdown document lands on its rendered `.html`, not the raw `.md`.
 */
export function deriveEntry(
  files: StashFile[],
  current: string | null,
  entryMode: EntryMode = "auto",
): string {
  const paths = new Set(files.map((file) => file.path));
  if (entryMode === "pinned") {
    if (current === "") return "";
    if (current && paths.has(current)) return current;
    // A pinned file was deleted. Fall back to deriving a sane landing rather
    // than serving a 404 at the root.
  }

  if (paths.has("index.html")) return "index.html";
  if (files.length === 1) return htmlPathForMarkdown(files[0]?.path ?? "");
  const documents = files.filter(
    (file) => isDocumentPath(file.path) && !isGeneratedMarkdownPath(files, file.path),
  );
  if (documents.length === 1) {
    const document = documents[0] as StashFile;
    return isMarkdownPath(document.path) ? htmlPathForMarkdown(document.path) : document.path;
  }
  return "";
}

/**
 * The manifest kind follows the landing page. A collection has no landing
 * page: it is a folder of files with a generated index.
 *
 * A `.html` entry that a `.md` source produces is a rendered doc, not a static
 * page users uploaded. Preserving `app` keeps an SPA's client routing on.
 */
export function deriveKind(
  files: StashFile[],
  entry: string,
  current: StashKind = "file",
): StashKind {
  if (!entry) return files.length === 0 ? "file" : "collection";
  if (current === "app") return "app";
  if (isHtmlPath(entry)) {
    return markdownOutputPaths(files).has(entry) ? "markdown" : "static";
  }
  return "file";
}

/**
 * A page generated by the markdown doc template. Used once, to clean up the
 * old `doc.md -> index.html` layout after the renderer starts writing
 * `doc.html` next to the source. The markers are the template's own.
 */
export function looksLikeGeneratedDoc(source: string): boolean {
  return (
    source.includes('<meta name="robots" content="noindex,nofollow">') &&
    source.includes('<div class="shell') &&
    source.includes('<article class="prose">') &&
    source.includes('<footer class="doc-foot">')
  );
}

/**
 * File stems that say nothing about the content. A stache made from
 * `index.html` should be named after its document, not after the file, so
 * these never become a title.
 */
const GENERIC_TITLE_STEMS = new Set([
  "index",
  "main",
  "app",
  "home",
  "default",
  "page",
  "untitled",
  "stache",
  "stash",
  "readme",
  "doc",
  "docs",
]);

/**
 * A short, readable title from a filename: "q3-notes.md" -> "Q3 notes".
 * Returns "" for generic names such as `index.html`; callers fall back to an
 * HTML `<title>`, the stache slug, or a title supplied by the caller.
 */
export function titleFromFilename(path: string): string {
  const stem = (path.split("/").pop() ?? path).replace(/\.[^.]+$/, "");
  if (!stem) return "";
  const words = stem.replace(/[-_]+/g, " ").trim();
  if (!words || GENERIC_TITLE_STEMS.has(words.toLowerCase())) return "";
  return words.charAt(0).toUpperCase() + words.slice(1);
}

/**
 * The `<title>` of an HTML document, cleaned up. Single-file reports usually
 * carry a real title here even when the file itself is `index.html`.
 */
export function titleFromHtml(source: string): string {
  const match = /<title\b[^>]*>([\s\S]*?)<\/title>/i.exec(source);
  if (!match) return "";
  const text = (match[1] ?? "")
    .replace(/<[^>]*>/g, " ")
    .replace(/&amp;/gi, "&")
    .replace(/&lt;/gi, "<")
    .replace(/&gt;/gi, ">")
    .replace(/&quot;/gi, '"')
    .replace(/&#39;|&apos;/gi, "'")
    .replace(/\s+/g, " ")
    .trim();
  return text.slice(0, 120);
}

export function pathIsStashName(name: string): boolean {
  return STASH_NAME_RE.test(name);
}
