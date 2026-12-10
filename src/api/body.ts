import { StashError } from "../../shared/config";
import { normalizeFolderPath } from "../../shared/folders";

/** JSON request bodies (create, patch, folder moves) are small. */
export const MAX_JSON_BYTES = 64 * 1024;

export async function readJson(request: Request): Promise<Record<string, unknown>> {
  const declared = Number(request.headers.get("content-length") ?? "0");
  if (Number.isFinite(declared) && declared > MAX_JSON_BYTES) {
    throw new StashError("that request body is too large");
  }
  const text = await request.text();
  if (text.trim() === "") return {};
  if (new TextEncoder().encode(text).byteLength > MAX_JSON_BYTES) {
    throw new StashError("that request body is too large");
  }
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new StashError("the body is not valid JSON");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new StashError("the body must be a JSON object");
  }
  return parsed as Record<string, unknown>;
}

export function stringField(value: unknown, field: string, max = 300): string | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string") throw new StashError(`${field} must be a string`);
  const trimmed = value.trim();
  if (trimmed.length > max) throw new StashError(`${field} is longer than ${max} characters`);
  return trimmed;
}

/** Parse a folder field. `undefined` leaves the current folder alone. */
export function folderField(value: unknown): string | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string") throw new StashError("folder must be a string");
  const normalized = normalizeFolderPath(value);
  if (normalized === null) {
    throw new StashError(
      "folder must be at most four segments of letters, digits, dots, dashes or underscores",
    );
  }
  return normalized;
}
