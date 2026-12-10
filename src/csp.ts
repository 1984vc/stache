import type { StashManifest } from "../shared/types";

/**
 * Content-Security-Policy for stash content.
 *
 * Every stash is authored by a member with repo write access, but built
 * bundles pull third-party code. `connect-src 'self'` (plus an explicit
 * allowlist) means a stash cannot exfiltrate another stash's state to an
 * outside host. Inline scripts are allowed only by hash, computed at build
 * time, so a hand-written artifact still works without `unsafe-inline`.
 */
export function cspFor(manifest: StashManifest, frameAncestor?: string): string | null {
  const { mode, scriptHashes, connect, images } = manifest.csp;
  if (mode === "off") return null;

  const scripts =
    mode === "relaxed"
      ? "'self' 'unsafe-inline' 'unsafe-eval'"
      : ["'self'", ...scriptHashes.map((hash) => `'${hash}'`)].join(" ");

  const connectSrc = ["'self'", ...connect].join(" ");
  const imgSrc = ["'self'", "data:", "blob:", ...(images ?? [])].join(" ");

  return [
    "default-src 'none'",
    `script-src ${scripts}`,
    "style-src 'self' 'unsafe-inline'",
    `img-src ${imgSrc}`,
    "font-src 'self' data:",
    "media-src 'self' blob:",
    `connect-src ${connectSrc}`,
    "worker-src 'self' blob:",
    "frame-src 'self'",
    "manifest-src 'self'",
    "base-uri 'none'",
    "form-action 'self'",
    `frame-ancestors ${frameAncestor || "'none'"}`,
  ].join("; ");
}
