import type { Env } from "../env";
import type { MaybeIdentity, Space, StashManifest } from "../../shared/types";
import { describeAccess, canRead, canSeeSpace, canWrite, canWriteState } from "../../shared/permissions";
import { isAdmin } from "../admin";
import { loadIndex } from "../manifests";
import { resolveSpace, visibleSpaces } from "../spaces";
import { json } from "../http";
import { normalizeFolderPath, summarizeFolders } from "../../shared/folders";

/**
 * GET /api/stashes[?space=<id>&folder=path]
 *
 * Returns every stache the caller can see, each with its space and virtual
 * `folder` (`""` is the root), plus the folder tree. Agents read this first to
 * decide where a new stache belongs.
 *
 * Anonymous callers get `401`: nothing is listed until you sign in.
 */
export async function handleStashList(
  env: Env,
  identity: MaybeIdentity,
  folderParam: string | null = null,
  spaceParam: string | null = null,
): Promise<Response> {
  if (!identity) {
    return json(
      { error: "unauthorized", message: "Sign in to list staches.", login: "/auth/login" },
      { status: 401 },
    );
  }

  const requested = folderParam === null ? null : normalizeFolderPath(folderParam);
  if (folderParam !== null && requested === null) {
    return json(
      { error: "bad_request", message: "folder must be up to four safe path segments" },
      { status: 400 },
    );
  }

  const admin = isAdmin(env, identity);
  const scoped = spaceParam !== null && spaceParam.trim() !== "";

  let current: Space | null = null;
  if (scoped) {
    current = await resolveSpace(env, identity, spaceParam);
    if (!current || !canSeeSpace(current, identity, admin)) {
      return json({ error: "not_found", message: "No such space." }, { status: 404 });
    }
  }

  const spaces = await visibleSpaces(env, identity, admin);
  const spaceById = new Map(spaces.map((space) => [space.id, space]));

  const index = await loadIndex(env);
  const visible = index
    .filter((stash) => {
      if (current && stash.space !== current.id) return false;
      const space = spaceById.get(stash.space);
      return Boolean(space) && canRead(stash, space as Space, identity, admin);
    })
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt));

  const folders = summarizeFolders(visible);
  const query = (spaceId: string, folder: string | null): string => {
    const params = new URLSearchParams();
    if (spaceId) params.set("space", spaceId);
    if (folder) params.set("folder", folder);
    const value = params.toString();
    return value ? `/?${value}` : "/";
  };

  const counts = new Map<string, number>();
  for (const stash of visible) {
    counts.set(stash.space, (counts.get(stash.space) ?? 0) + 1);
  }

  const listing = visible
    .filter((stash) => requested === null || (stash.folder ?? "") === requested)
    .map((stash) => {
      const folder = stash.folder ?? "";
      const space = spaceById.get(stash.space);
      return {
        name: stash.name,
        space: stash.space,
        spaceName: space?.name ?? stash.space,
        spaceUrl: `/?space=${encodeURIComponent(stash.space)}`,
        title: stash.title,
        description: stash.description,
        kind: stash.kind,
        folder,
        folderUrl: query(stash.space, folder),
        tags: stash.tags,
        buildId: stash.buildId,
        builtAt: stash.builtAt,
        url: `/s/${stash.name}/`,
        visibility: stash.access.public ? "public" : "private",
      };
    });

  return json({
    stashes: listing,
    spaces: spaces.map((space) => ({
      id: space.id,
      name: space.name,
      kind: space.kind,
      allowPublic: space.allowPublic,
      search: space.search,
      count: counts.get(space.id) ?? 0,
      url: `/?space=${encodeURIComponent(space.id)}`,
    })),
    space: current ? current.id : null,
    folders,
    folder: requested,
    signedIn: true,
    admin,
    viewer: { email: identity.email, name: identity.name ?? null, admin },
  });
}

export function handleStashMeta(
  manifest: StashManifest,
  space: Space,
  identity: MaybeIdentity,
  admin: boolean,
): Response {
  return json({
    name: manifest.name,
    space: manifest.space,
    spaceName: space.name,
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
      readable: canRead(manifest, space, identity, admin),
      writable: canWriteState(manifest.state, space, identity),
    },
    canWrite: canWrite(space, identity, admin),
    ...(manifest.provenance ? { provenance: manifest.provenance } : {}),
    url: `/s/${manifest.name}/`,
  });
}
