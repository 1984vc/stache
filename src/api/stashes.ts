import type { Env } from "../env";
import type { MaybeIdentity, StashManifest } from "../../shared/types";
import { accessAllows, describeAccess, writeAllows } from "../../shared/permissions";
import { isAdmin } from "../admin";
import { loadIndex } from "../manifests";
import { json } from "../http";
import { normalizeFolderPath, summarizeFolders } from "../../shared/folders";

/**
 * GET /api/stashes[?folder=path]
 *
 * Returns every stache the caller can see, each with its virtual `folder`
 * (`""` is the root), plus the whole visible folder tree. Agents read this
 * first to decide where a new stache belongs.
 */
export async function handleStashList(
  env: Env,
  identity: MaybeIdentity,
  folderParam: string | null = null,
): Promise<Response> {
  const requested = folderParam === null ? null : normalizeFolderPath(folderParam);
  if (folderParam !== null && requested === null) {
    return json(
      { error: "bad_request", message: "folder must be up to four safe path segments" },
      { status: 400 },
    );
  }

  const index = await loadIndex(env);
  const admin = isAdmin(env, identity);
  const visible = index
    .filter((stash) => accessAllows(stash.access, identity))
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));
  const folders = summarizeFolders(visible);

  const stashes = visible
    .filter((stash) => requested === null || (stash.folder ?? "") === requested)
    .map((stash) => {
      const folder = stash.folder ?? "";
      return {
        name: stash.name,
        title: stash.title,
        description: stash.description,
        kind: stash.kind,
        folder,
        folderUrl: folder ? `/?folder=${encodeURIComponent(folder)}` : "/",
        tags: stash.tags,
        buildId: stash.buildId,
        builtAt: stash.builtAt,
        url: `/s/${stash.name}/`,
        visibility: stash.access.public ? "public" : "private",
      };
    });

  return json({
    stashes,
    folders,
    folder: requested,
    signedIn: Boolean(identity),
    admin,
    viewer: identity ? { email: identity.email, name: identity.name ?? null, admin } : null,
  });
}

export function handleStashMeta(
  manifest: StashManifest,
  identity: MaybeIdentity,
  admin: boolean,
): Response {
  return json({
    name: manifest.name,
    title: manifest.title,
    description: manifest.description,
    kind: manifest.kind,
    folder: manifest.folder ?? "",
    entry: manifest.entry,
    entryMode: manifest.entryMode ?? "auto",
    tags: manifest.tags,
    buildId: manifest.buildId,
    builtAt: manifest.builtAt,
    editable: admin,
    admin,
    files: manifest.files.map((file) => ({
      path: file.path,
      size: file.size,
      contentType: file.contentType,
    })),
    access: {
      visibility: manifest.access.public ? "public" : "private",
      summary: describeAccess(manifest.access),
    },
    state: {
      enabled: manifest.state.enabled,
      maxBytes: manifest.state.maxBytes,
      readable: manifest.state.enabled && accessAllows(manifest.access, identity),
      writable: manifest.state.enabled && writeAllows(manifest.state.write, identity),
    },
    url: `/s/${manifest.name}/`,
  });
}
