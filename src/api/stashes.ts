import type { Env } from "../env";
import type { MaybeIdentity, StashManifest } from "../../shared/types";
import { accessAllows, describeAccess, writeAllows } from "../../shared/permissions";
import { isAdmin } from "../admin";
import { loadIndex } from "../manifests";
import { json } from "../http";

export async function handleStashList(env: Env, identity: MaybeIdentity): Promise<Response> {
  const index = await loadIndex(env);
  const admin = isAdmin(env, identity);
  const stashes = index
    .filter((stash) => accessAllows(stash.access, identity))
    .sort((a, b) => Date.parse(b.builtAt) - Date.parse(a.builtAt))
    .map((stash) => ({
      name: stash.name,
      title: stash.title,
      description: stash.description,
      kind: stash.kind,
      tags: stash.tags,
      source: stash.source,
      buildId: stash.buildId,
      builtAt: stash.builtAt,
      url: `/s/${stash.name}/`,
      visibility: stash.access.public ? "public" : "private",
    }));

  return json({
    stashes,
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
    tags: manifest.tags,
    source: manifest.source ?? "git",
    buildId: manifest.buildId,
    builtAt: manifest.builtAt,
    editable: admin && manifest.source === "upload",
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
