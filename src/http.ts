const NO_STORE = "no-store";

export const HTML_SECURITY_HEADERS: Record<string, string> = {
  "x-content-type-options": "nosniff",
  "referrer-policy": "no-referrer",
  "x-frame-options": "DENY",
  "cross-origin-opener-policy": "same-origin",
};

export function json(value: unknown, init: ResponseInit = {}): Response {
  const headers = new Headers(init.headers);
  headers.set("content-type", "application/json; charset=utf-8");
  if (!headers.has("cache-control")) headers.set("cache-control", NO_STORE);
  headers.set("x-content-type-options", "nosniff");
  return new Response(JSON.stringify(value, null, 2) + "\n", { ...init, headers });
}

export function html(body: string, init: ResponseInit = {}, options: { frameable?: boolean } = {}): Response {
  const headers = new Headers(init.headers);
  headers.set("content-type", "text/html; charset=utf-8");
  if (!headers.has("cache-control")) headers.set("cache-control", NO_STORE);
  for (const [key, value] of Object.entries(HTML_SECURITY_HEADERS)) {
    if (options.frameable && key === "x-frame-options") continue;
    headers.set(key, value);
  }
  return new Response(body, { ...init, headers });
}

export function text(body: string, init: ResponseInit = {}): Response {
  const headers = new Headers(init.headers);
  headers.set("content-type", "text/plain; charset=utf-8");
  if (!headers.has("cache-control")) headers.set("cache-control", NO_STORE);
  headers.set("x-content-type-options", "nosniff");
  return new Response(body, { ...init, headers });
}

export function redirect(location: string, init: ResponseInit = {}): Response {
  const headers = new Headers(init.headers);
  headers.set("location", location);
  headers.set("cache-control", NO_STORE);
  return new Response(null, { ...init, status: init.status ?? 302, headers });
}

export function escapeHtml(value: unknown): string {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function requestOrigin(request: Request, env: { PUBLIC_ORIGIN?: string }): string {
  return env.PUBLIC_ORIGIN?.replace(/\/+$/, "") || new URL(request.url).origin;
}

/**
 * Reject a browser form POST from another origin. Non-browser clients omit
 * Origin, and sandboxed contexts (in-app browsers, preview iframes) send
 * `Origin: null`. Both are treated as absent: the session cookie is host-only
 * and `SameSite=Lax`, so a cross-site POST cannot carry it either way.
 */
export function isSameOrigin(request: Request, env: { PUBLIC_ORIGIN?: string }): boolean {
  const origin = request.headers.get("origin");
  if (!origin || origin === "null") return true;
  return origin === requestOrigin(request, env);
}

export function wantsHtml(request: Request): boolean {
  const accept = request.headers.get("accept") || "";
  if (accept.includes("text/html")) return true;
  return request.headers.get("sec-fetch-mode") === "navigate";
}

/**
 * Should `GET /` return the agent guide instead of the human page?
 *
 * Browsers always send `Accept: text/html` (and `Sec-Fetch-Mode: navigate`), so
 * they keep the HTML page. A bare `curl`, `fetch()` or most agent HTTP clients
 * send a wildcard Accept, so fetching the hostname yields the markdown guide.
 * `?format=md` is an escape hatch.
 */
export function wantsMarkdown(request: Request, url: URL): boolean {
  const format = url.searchParams.get("format")?.toLowerCase();
  if (format === "md" || format === "markdown" || format === "text") return true;

  const accept = (request.headers.get("accept") || "").toLowerCase();
  if (accept.includes("text/markdown")) return true;
  if (request.headers.get("sec-fetch-mode") === "navigate") return false;
  if (accept.includes("text/html")) return false;
  return accept === "" || accept === "*/*" || accept.startsWith("text/plain");
}
