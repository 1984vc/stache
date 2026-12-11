import type { StashManifest } from "../shared/types";

/**
 * Curated static CDNs allowed in `artifact` CSP mode so interactive HTML/JS
 * staches (React/Preact, Tailwind, Chart.js, D3, Mermaid, Google Fonts) work
 * out of the box without bundling, while still blocking arbitrary external
 * scripts and arbitrary `connect-src` exfiltration.
 */
export const ARTIFACT_SCRIPT_CDNS = [
  "https://esm.sh",
  "https://cdn.jsdelivr.net",
  "https://unpkg.com",
  "https://cdnjs.cloudflare.com",
  "https://cdn.tailwindcss.com",
] as const;

export const ARTIFACT_STYLE_CDNS = [
  "https://cdn.jsdelivr.net",
  "https://unpkg.com",
  "https://cdnjs.cloudflare.com",
  "https://fonts.googleapis.com",
] as const;

export const ARTIFACT_FONT_CDNS = [
  "https://fonts.gstatic.com",
  "https://cdn.jsdelivr.net",
  "https://unpkg.com",
  "https://cdnjs.cloudflare.com",
] as const;

export const ARTIFACT_CONNECT_CDNS = [
  "https://esm.sh",
  "https://cdn.jsdelivr.net",
  "https://unpkg.com",
  "https://cdnjs.cloudflare.com",
] as const;

/**
 * Content-Security-Policy for stash content.
 *
 * `strict`: inline scripts only by hash, `'self'` only for scripts/connect.
 * `artifact`: interactive HTML/JS artifacts with curated JS/CSS/font CDNs,
 *   inline scripts/eval, remote https images, and `'self'` + CDN `connect-src`.
 * `relaxed`: `'self' 'unsafe-inline' 'unsafe-eval'` without external CDNs.
 * `off`: no CSP header.
 */
export function cspFor(manifest: StashManifest, frameAncestor?: string): string | null {
  const { mode, scriptHashes, connect, images } = manifest.csp;
  if (mode === "off") return null;

  const isArtifact = mode === "artifact";

  const scripts = isArtifact
    ? ["'self'", "'unsafe-inline'", "'unsafe-eval'", "blob:", ...ARTIFACT_SCRIPT_CDNS].join(" ")
    : mode === "relaxed"
      ? "'self' 'unsafe-inline' 'unsafe-eval'"
      : ["'self'", ...scriptHashes.map((hash) => `'${hash}'`)].join(" ");

  const styles = isArtifact
    ? ["'self'", "'unsafe-inline'", ...ARTIFACT_STYLE_CDNS].join(" ")
    : "'self' 'unsafe-inline'";

  const fonts = isArtifact
    ? ["'self'", "data:", ...ARTIFACT_FONT_CDNS].join(" ")
    : "'self' data:";

  const connectSrc = isArtifact
    ? ["'self'", ...ARTIFACT_CONNECT_CDNS, ...connect].join(" ")
    : ["'self'", ...connect].join(" ");

  const imgSrc = isArtifact
    ? ["'self'", "data:", "blob:", "https:", ...(images ?? [])].join(" ")
    : ["'self'", "data:", "blob:", ...(images ?? [])].join(" ");

  return [
    "default-src 'none'",
    `script-src ${scripts}`,
    `style-src ${styles}`,
    `img-src ${imgSrc}`,
    `font-src ${fonts}`,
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
