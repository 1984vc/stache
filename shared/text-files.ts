/**
 * Shared limits and content-type checks for text file reads, edits and greps.
 * Kept dependency-free so the Worker, MCP tools and tests can all import it.
 */

/** Largest file `read_file` returns in full. */
export const MAX_READ_TEXT_BYTES = 256 * 1024;
/** Largest source file that can be line-sliced by `read_file` with offset/limit. */
export const MAX_SLICE_SOURCE_BYTES = 10 * 1024 * 1024;
/** Largest slice returned from `read_file`. */
export const MAX_READ_SLICE_BYTES = 512 * 1024;
/** Largest text file `edit_file` will read, modify and write back. */
export const MAX_EDIT_FILE_BYTES = 5 * 1024 * 1024;
/** Largest CSV file `query_csv` / `edit_csv` will read into memory. */
export const MAX_CSV_BYTES = 10 * 1024 * 1024;
/** Largest file `grep_files` scans. */
export const MAX_GREP_FILE_BYTES = 1024 * 1024;
/** Most candidate files a single unfiltered `grep_files` call scans. */
export const MAX_GREP_FILES = 400;
/** Longest line returned in a grep match. */
export const MAX_GREP_LINE_CHARS = 500;

export function isTextContentType(contentType: string, path: string): boolean {
  const lower = contentType.toLowerCase();
  if (lower.startsWith("text/")) return true;
  if (
    lower.includes("application/json") ||
    lower.includes("application/javascript") ||
    lower.includes("application/xml") ||
    lower.includes("image/svg+xml") ||
    lower.includes("application/x-yaml") ||
    lower.includes("application/yaml")
  ) {
    return true;
  }
  return /\.(md|markdown|txt|html?|css|js|mjs|cjs|ts|tsx|jsx|json|svg|xml|csv|tsv|ya?ml|toml|sql|sh|py|rb|go|rs)$/i.test(
    path,
  );
}
