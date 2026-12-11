import type { Env } from "../env";
import type { AuthContext } from "../auth/identity";
import { isSameOrigin, json } from "../http";
import { isAdmin } from "../admin";
import { loadManifest } from "../manifests";
import { resolveSpace } from "../spaces";
import { registryStub } from "../clients";
import { writeStashManifest } from "../markdown-publish";
import { canWrite } from "../../shared/permissions";
import { StashError } from "../../shared/config";
import {
  MAX_FOLDER_DEPTH,
  folderDepth,
  folderIsWithin,
  moveFolderPath,
  normalizeFolderPath,
  summarizeFolders,
} from "../../shared/folders";
import { readJson } from "./body";

/**
 * POST /api/folders/move — rename or move a whole folder of staches.
 *
 * Folders are metadata only, so this rewrites `folder` on each manifest in the
 * subtree: no R2 objects are copied, no Durable Object moves, and every
 * `/s/<slug>/` URL keeps working. Depth is validated for every stache before
 * the first write, so a rename can never leave the tree half-moved.
 */
export async function handleMoveFolder(
  request: Request,
  env: Env,
  auth: AuthContext,
): Promise<Response> {
  if (!auth.identity) {
    return json({ error: "unauthorized", message: "Sign in to move folders." }, { status: 401 });
  }
  if (!isAdmin(env, auth.identity)) {
    return json({ error: "forbidden", message: "Only stache admins can move folders." }, { status: 403 });
  }
  if (auth.via === "cookie" || auth.via === "dev") {
    if (!isSameOrigin(request, env) || request.headers.get("x-stache-csrf") !== "1") {
      return json(
        { error: "forbidden", message: "Cross-origin or missing CSRF header on folder move." },
        { status: 403 },
      );
    }
  }

  let body: Record<string, unknown>;
  try {
    body = await readJson(request);
  } catch (error) {
    if (error instanceof StashError) {
      return json({ error: "bad_request", message: error.message }, { status: 400 });
    }
    throw error;
  }

  const requestedSpace = typeof body.space === "string" ? body.space.trim() : "";
  if (!requestedSpace) {
    return json(
      { error: "bad_request", message: "space is required; folders never cross spaces" },
      { status: 400 },
    );
  }
  const space = await resolveSpace(env, auth.identity, requestedSpace);
  if (!space) return json({ error: "not_found", message: "No such space." }, { status: 404 });
  if (!canWrite(space, auth.identity, true)) {
    return json({ error: "forbidden", message: "You cannot move folders in this space." }, { status: 403 });
  }

  const from = typeof body.from === "string" ? normalizeFolderPath(body.from) : null;
  const to = body.to === undefined ? null : normalizeFolderPath(body.to);
  if (!from) {
    return json(
      { error: "bad_request", message: "from must be an existing folder, e.g. robots/vla" },
      { status: 400 },
    );
  }
  if (to === null) {
    return json(
      { error: "bad_request", message: "to must be a folder path; use \"\" (or \"/\") for the root" },
      { status: 400 },
    );
  }
  if (to === from) {
    return json({ from, to, moved: 0, stashes: [], folders: [] });
  }
  if (to && folderIsWithin(to, from)) {
    return json(
      { error: "bad_request", message: "a folder cannot be moved inside itself" },
      { status: 400 },
    );
  }

  // Force a scan: the folder is a projection of the manifests in R2, and a
  // stale registry row would silently skip a stache.
  const entries = (await registryStub(env).list(true)).filter((entry) => entry.space === space.id);
  const affected = entries.filter((entry) => folderIsWithin(entry.folder ?? "", from));
  if (affected.length === 0) {
    return json(
      { error: "not_found", message: `No staches are in “${from}”.` },
      { status: 404 },
    );
  }

  const moves = affected.map((entry) => {
    const next = moveFolderPath(entry.folder ?? "", from, to);
    return { name: entry.name, next };
  });
  const tooDeep = moves.find(
    (move) => move.next === null || (move.next !== null && folderDepth(move.next) > MAX_FOLDER_DEPTH),
  );
  if (tooDeep) {
    return json(
      {
        error: "bad_request",
        message: `moving “${from}” to “${to || "/"}” would nest deeper than ${MAX_FOLDER_DEPTH} levels`,
        stache: tooDeep.name,
      },
      { status: 400 },
    );
  }

  const updated: { name: string; folder: string }[] = [];
  for (const move of moves) {
    const manifest = await loadManifest(env, move.name);
    if (!manifest) continue;
    manifest.folder = move.next as string;
    await writeStashManifest(env, manifest);
    updated.push({ name: manifest.name, folder: manifest.folder });
  }

  // The listing reflects the new tree without waiting for the next scan.
  const folders = summarizeFolders(
    entries.map((entry) => {
      const moved = moveFolderPath(entry.folder ?? "", from, to);
      return { folder: moved ?? entry.folder ?? "" };
    }),
  );

  return json({ space: space.id, from, to, moved: updated.length, stashes: updated, folders });
}
