import type { Env } from "./env";
import { redirect, requestOrigin, wantsHtml } from "./http";
import { cspFor } from "./csp";
import { loadManifest } from "./manifests";
import { loadSpace } from "./spaces";
import { canRead } from "../shared/permissions";
import { isAdmin } from "./admin";
import type { Identity, StashFile, StashManifest } from "../shared/types";
import { manifestBase } from "../shared/manifest";
import { errorPage } from "./pages/error";
import { unauthorizedStashResponse } from "./pages/gate";
import { renderStashListing } from "./pages/listing";
import { signInLabel } from "./site";

/**
 * Turn the URL remainder after `/s/<name>/` into decoded segments. Rejects
 * traversal, encoded separators, null bytes and backslashes. The URL parser
 * already normalises `.`/`..`, but this is the belt-and-braces check.
 */
function parseSegments(raw: string): string[] | null {
  const trimmed = raw.replace(/^\/+/, "");
  if (trimmed === "") return [];
  const segments: string[] = [];
  for (const part of trimmed.split("/")) {
    if (part === "") continue;
    let decoded: string;
    try {
      decoded = decodeURIComponent(part);
    } catch {
      return null;
    }
    if (decoded === "" || decoded === "." || decoded === "..") return null;
    if (/[/\\\u0000]/.test(decoded)) return null;
    segments.push(decoded);
  }
  return segments;
}

function candidatePaths(manifest: StashManifest, segments: string[]): string[] {
  if (segments.length === 0) {
    const candidates: string[] = [];
    if (manifest.entry) candidates.push(manifest.entry);
    // A pinned empty entry means "show the folder view"; do not resurrect
    // index.html behind the admin's back.
    if ((manifest.entryMode ?? "auto") === "auto") candidates.push("index.html");
    return candidates;
  }
  const joined = segments.join("/");
  // `page` and `page.html` are the same document; markdown is published next
  // to its source so `notes/plan` finds `notes/plan.html`.
  return [joined, `${joined}/index.html`, `${joined}.html`];
}

/** Files below a directory, or the whole stache when `dir` is "". */
function directoryFiles(files: StashFile[], dir: string): StashFile[] {
  const prefix = dir ? `${dir}/` : "";
  return files.filter((file) => file.path.startsWith(prefix));
}

function contentTypeFor(file: StashFile): string {
  const type = file.contentType || "application/octet-stream";
  if (
    (type.startsWith("text/") || type === "application/javascript" || type === "application/json") &&
    !type.includes("charset")
  ) {
    return `${type}; charset=utf-8`;
  }
  return type;
}

function isHtmlDocument(contentType: string): boolean {
  return contentType.startsWith("text/html");
}

function isDocument(contentType: string): boolean {
  return (
    contentType.startsWith("text/html") ||
    contentType === "image/svg+xml" ||
    contentType === "application/xhtml+xml"
  );
}

/**
 * Reports the current document path to the shell so the Edit button can act on
 * the file being viewed. Served on both the shell and content origins; the
 * shell validates the path against the stache manifest before using it.
 */
export const LOCATION_JS = `(function () {
  var listing = false;
  try {
    var scripts = document.getElementsByTagName("script");
    for (var i = 0; i < scripts.length; i++) {
      if (/[?&]listing=1(&|$)/.test(scripts[i].src || "")) {
        listing = true;
        break;
      }
    }
  } catch (error) {}
  function send() {
    try {
      parent.postMessage({ type: "stache:location", path: location.pathname, listing: listing }, "*");
    } catch (error) {}
  }
  // The folder view is the only listing document. When it is replaced by a
  // file inside the iframe (a PDF runs no script of its own) tell the shell
  // to bring the document actions back.
  function endListing() {
    if (!listing) return;
    try {
      parent.postMessage({ type: "stache:listing-end" }, "*");
    } catch (error) {}
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", send);
  } else {
    send();
  }
  window.addEventListener("pageshow", send);
  window.addEventListener("pagehide", endListing);
  window.addEventListener("message", function (event) {
    if (event.data && event.data.type === "stache:request-location") send();
  });
})();`;

/**
 * Whether a stache URL opens the generated folder view rather than a file.
 * Mirrors the landing rules in serveStash. The frame shell renders Edit,
 * History and Files hidden on a first-paint folder view; LOCATION_JS reports
 * later in-iframe navigation.
 */
export function opensFolderView(
  manifest: StashManifest,
  pathname: string,
  search: string,
): boolean {
  if (new URLSearchParams(search).get("view") === "files") return true;
  const base = `/s/${manifest.name}`;
  let raw: string;
  if (pathname === base) raw = "";
  else if (pathname.startsWith(`${base}/`)) raw = pathname.slice(base.length + 1);
  else return false;
  const segments: string[] = [];
  for (const part of raw.split("/")) {
    if (part === "") continue;
    let decoded: string;
    try {
      decoded = decodeURIComponent(part);
    } catch {
      return false;
    }
    if (decoded === "." || decoded === ".." || /[/\\\u0000]/.test(decoded)) return false;
    segments.push(decoded);
  }
  const files = new Set(manifest.files.map((file) => file.path));
  if (segments.length === 0) {
    if (manifest.entry && files.has(manifest.entry)) return false;
    // A pinned empty entry means "show the folder view"; do not resurrect
    // index.html behind the admin's back.
    if ((manifest.entryMode ?? "auto") === "auto" && files.has("index.html")) return false;
    return true;
  }
  const joined = segments.join("/");
  if ([joined, `${joined}/index.html`, `${joined}.html`].some((file) => files.has(file))) {
    return false;
  }
  // Single-page apps route unknown extension-less paths to their entry.
  if (manifest.kind === "app" && !(segments[segments.length - 1] ?? "").includes(".")) return false;
  return manifest.files.some((file) => file.path.startsWith(`${joined}/`));
}

export interface ServeOptions {
  /** Allowed CSP `frame-ancestors` value (defaults to `'none'`). */
  frameAncestor?: string;
  /**
   * When serving on the content origin, unauthenticated HTML navigations to a
   * private stash redirect back to this shell origin so the viewer gets framed.
   */
  shellOrigin?: string;
}

export async function serveStash(
  request: Request,
  env: Env,
  name: string,
  session: Identity | null,
  options: ServeOptions = {},
): Promise<Response> {
  const manifest = await loadManifest(env, name);
  if (!manifest) {
    return errorPage(404, "No such stache", `There is no stache named “${name}”.`, session);
  }
  const space = await loadSpace(env, manifest.space);
  if (!space) {
    return errorPage(404, "No such stache", `There is no stache named “${name}”.`, session);
  }

  if (!canRead(manifest, space, session, isAdmin(env, session))) {
    if (!session) {
      const url = new URL(request.url);
      if (options.shellOrigin && wantsHtml(request)) {
        return redirect(`${options.shellOrigin}${url.pathname}${url.search}`, { status: 302 });
      }
      return unauthorizedStashResponse({
        request,
        manifest,
        origin: options.shellOrigin || requestOrigin(request, env),
        targetPath: url.pathname + url.search,
        loginLabel: signInLabel(env),
      });
    }
    return errorPage(
      403,
      "Not allowed",
      `You are signed in as ${session.email}, but this stache does not grant you access.`,
      session,
    );
  }

  const url = new URL(request.url);
  const raw = url.pathname.startsWith(`/s/${name}`) ? url.pathname.slice(`/s/${name}`.length) : "";
  const segments = parseSegments(raw);
  if (!segments) {
    return errorPage(400, "Bad path", "That path is not valid.", session);
  }

  // `?view=files` always shows the folder view for this directory, even when
  // an entry page exists.
  if (url.searchParams.get("view") === "files") {
    return renderStashListing(manifest, session, options.frameAncestor, segments.join("/"));
  }

  const fileMap = new Map(manifest.files.map((file) => [file.path, file]));
  let file: StashFile | undefined;
  for (const candidate of candidatePaths(manifest, segments)) {
    const found = fileMap.get(candidate);
    if (found) {
      file = found;
      break;
    }
  }

  // Single-page apps: let the client router handle unknown, extension-less paths.
  if (!file && manifest.kind === "app" && wantsHtml(request)) {
    const last = segments.at(-1) ?? "";
    if (!last.includes(".")) file = fileMap.get(manifest.entry);
  }

  if (!file) {
    // The root of a collection (no entry) and any directory with files below
    // it get the folder view instead of a 404.
    const dir = segments.join("/");
    if (segments.length === 0 || directoryFiles(manifest.files, dir).length > 0) {
      return renderStashListing(manifest, session, options.frameAncestor, dir);
    }
    const fallback = fileMap.get("404.html");
    if (fallback) {
      return objectResponse(request, env, manifest, fallback, session, 404, options);
    }
    const label = raw === "/" || raw === "" ? name : `${name}/${segments.join("/")}`;
    return errorPage(404, "Not found", `No file “${label}” in this stache.`, session);
  }

  return objectResponse(request, env, manifest, file, session, 200, options);
}

async function objectResponse(
  request: Request,
  env: Env,
  manifest: StashManifest,
  file: StashFile,
  session: Identity | null,
  status: number,
  options: ServeOptions = {},
): Promise<Response> {
  const key = `${manifestBase(manifest)}/${file.path}`;
  const contentType = contentTypeFor(file);
  const html = isHtmlDocument(contentType);
  const document = isDocument(contentType);
  const etag = `"${file.sha256.slice(0, 32)}"`;

  const headers = new Headers({
    "content-type": contentType,
    etag,
    "accept-ranges": "bytes",
    "x-content-type-options": "nosniff",
    "referrer-policy": "no-referrer",
    "x-robots-tag": "noindex, nofollow",
    "x-stache-build": manifest.buildId,
    "cache-control": html
      ? manifest.access.public
        ? "public, max-age=60, must-revalidate"
        : "private, max-age=0, must-revalidate"
      : manifest.access.public
        ? "public, max-age=3600"
        : "private, max-age=60",
  });

  if (document) {
    const csp = cspFor(manifest, options.frameAncestor);
    if (csp) headers.set("content-security-policy", csp);
  }

  if (request.headers.get("if-none-match") === etag) {
    return new Response(null, { status: 304, headers });
  }

  if (request.method === "HEAD") {
    const object = await env.STACHE_BUCKET.head(key);
    if (!object) {
      return errorPage(404, "Not found", "This file is missing from the build.", session);
    }
    headers.set("content-length", String(file.size));
    return new Response(null, { status, headers });
  }

  const rangeHeader = request.headers.get("range");
  let object: R2ObjectBody | null;
  try {
    object = await env.STACHE_BUCKET.get(
      key,
      rangeHeader ? { range: request.headers } : undefined,
    );
  } catch {
    return new Response("Range not satisfiable", {
      status: 416,
      headers: { "content-range": `bytes */${file.size}` },
    });
  }

  if (!object) {
    return errorPage(404, "Not found", "This file is missing from the build.", session);
  }

  headers.set("content-length", String(file.size));

  let responseStatus = status;
  if (rangeHeader && object.range) {
    const offset = "offset" in object.range ? object.range.offset : undefined;
    const length = "length" in object.range ? object.range.length : undefined;
    if (typeof offset === "number" && typeof length === "number" && length > 0) {
      responseStatus = 206;
      headers.set("content-length", String(length));
      headers.set("content-range", `bytes ${offset}-${offset + length - 1}/${object.size}`);
    }
  }

  if (html && responseStatus !== 206 && typeof HTMLRewriter !== "undefined") {
    // Rewriting attributes changes byte length; let Workers stream chunked.
    headers.delete("content-length");
    return new HTMLRewriter()
      .on("head", {
        element(el) {
          el.append('<script src="/assets/location.js"></script>', { html: true });
        },
      })
      .on("a[href]", {
        element(el) {
          const href = el.getAttribute("href");
          if (!href || !/^https?:\/\//i.test(href)) return;
          if (!el.getAttribute("target")) el.setAttribute("target", "_blank");
          const rel = el.getAttribute("rel") ?? "";
          const tokens = new Set(rel.split(/\s+/).filter(Boolean));
          tokens.add("noopener");
          tokens.add("noreferrer");
          el.setAttribute("rel", [...tokens].join(" "));
        },
      })
      .transform(new Response(object.body, { status: responseStatus, headers }));
  }
  return new Response(object.body, { status: responseStatus, headers });
}
