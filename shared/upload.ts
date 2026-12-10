/**
 * Pure helpers for the upload API, kept free of runtime dependencies so the
 * Worker, the CLI and unit tests can all use them.
 */
import { STASH_NAME_RE, type StashFile, type StashKind } from "./types";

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

/**
 * Which file a bare `/s/<name>/` serves. Keeps the current entry while it
 * exists, otherwise prefers `index.html`, otherwise the first file.
 */
export function deriveEntry(files: StashFile[], current: string | null): string {
  const paths = new Set(files.map((file) => file.path));
  if (current && paths.has(current)) return current;
  if (paths.has("index.html")) return "index.html";
  return files[0]?.path ?? "";
}

/**
 * The manifest kind follows the stash's primary content. A stash that started
 * as markdown keeps the doc template even when images or PDFs are added.
 */
export function deriveKind(uploadPath: string, current: StashKind): StashKind {
  if (isMarkdownPath(uploadPath)) return "markdown";
  if (/\.x?html?$/i.test(uploadPath)) return current === "markdown" && uploadPath !== "index.html" ? "markdown" : "static";
  if (current === "markdown" || current === "static" || current === "app") return current;
  return "file";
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
