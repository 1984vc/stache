/**
 * Inline `<script>` bodies (without a `src` attribute) in an HTML document.
 * The publisher and the upload endpoint hash these into the CSP so a
 * single-file artifact can ship inline scripts without `unsafe-inline`.
 */
export function inlineScriptBodies(html: string): string[] {
  const bodies: string[] = [];
  const pattern = /<script\b([^>]*)>([\s\S]*?)<\/script>/gi;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(html))) {
    const attributes = match[1] ?? "";
    const body = match[2] ?? "";
    if (/\bsrc\s*=/i.test(attributes) || body.trim() === "") continue;
    bodies.push(body);
  }
  return bodies;
}
