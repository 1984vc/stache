import type { Env } from "../env";
import { json, isSameOrigin, redirect, requestOrigin } from "../http";
import { getSession } from "../auth/session";
import { tokenStub } from "../clients";
import { renderActivateDone, renderActivateForm } from "../pages/activate";

const DEFAULT_TTL_SECONDS = 30 * 24 * 60 * 60;
const MIN_TTL_SECONDS = 60 * 60;
const MAX_TTL_SECONDS = 90 * 24 * 60 * 60;
const MAX_NAME = 80;

function clampTtl(value: unknown): number {
  const seconds = typeof value === "number" ? value : Number(value);
  if (!Number.isFinite(seconds) || seconds <= 0) return DEFAULT_TTL_SECONDS;
  return Math.min(Math.max(Math.floor(seconds), MIN_TTL_SECONDS), MAX_TTL_SECONDS);
}

async function readBody(request: Request): Promise<Record<string, unknown>> {
  const text = await request.text();
  if (text.trim() === "") return {};
  try {
    const parsed = JSON.parse(text) as unknown;
    return parsed && typeof parsed === "object" && !Array.isArray(parsed)
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {};
  }
}

/**
 * POST /api/auth/device — begin a device-authorization flow.
 *
 * This is how a terminal or an agent mints a token: it gets a short code,
 * the human approves it at /activate while signed in with Google, and the
 * terminal polls until a token appears. The token's lifetime is the caller's
 * choice (an hour to 90 days); the default is a week.
 */
export async function handleDeviceStart(request: Request, env: Env): Promise<Response> {
  const body = await readBody(request);
  const rawName = typeof body.name === "string" ? body.name.trim() : "";
  const name = (rawName || "cli").slice(0, MAX_NAME);
  const ttlSeconds = clampTtl(body.ttl_seconds);

  const started = await tokenStub(env).startDevice({ name, ttlSeconds });
  const origin = requestOrigin(request, env);
  const activate = `${origin}/activate`;
  return json(
    {
      device_code: started.deviceCode,
      user_code: started.userCode,
      verification_uri: activate,
      verification_uri_complete: `${activate}?code=${encodeURIComponent(started.userCode)}`,
      expires_in: started.expiresIn,
      interval: 2,
    },
    { status: 201 },
  );
}

/** POST /api/auth/device/token — poll for the token. */
export async function handleDevicePoll(request: Request, env: Env): Promise<Response> {
  const body = await readBody(request);
  const deviceCode = typeof body.device_code === "string" ? body.device_code.trim() : "";
  if (!deviceCode) {
    return json({ error: "invalid_request", message: "device_code is required." }, { status: 400 });
  }

  const result = await tokenStub(env).pollDevice(deviceCode);
  if (result.status === "pending") {
    return json({ status: "pending", interval: 2 }, { status: 202 });
  }
  if (result.status === "expired") {
    return json(
      { error: "expired_token", message: "That code expired or was already used. Start again." },
      { status: 400 },
    );
  }

  return json({
    access_token: result.token,
    token_type: "Bearer",
    name: result.name,
    expires_at: result.expiresAt,
    expires_in: Math.max(0, Math.round((Date.parse(result.expiresAt) - Date.now()) / 1000)),
  });
}

/**
 * GET/POST /activate — the human side of the device flow. Requires a signed-in
 * session (Google or magic link); the CLI never sees that cookie.
 */
export async function handleActivate(request: Request, env: Env, method: string): Promise<Response> {
  const url = new URL(request.url);
  const session = await getSession(request, env);

  if (!session) {
    const next = url.pathname + url.search;
    return redirect(`/auth/login?next=${encodeURIComponent(next)}`);
  }

  if (method === "POST") {
    if (!isSameOrigin(request, env)) {
      const seen = request.headers.get("origin") ?? "none";
      return renderActivateForm(
        session,
        "",
        `That approval did not come from this site (origin ${seen}, expected ${requestOrigin(request, env)}).`,
        403,
      );
    }

    let form: FormData;
    try {
      form = await request.formData();
    } catch {
      return renderActivateForm(session, "", "Could not read the form.", 400);
    }

    const userCode = String(form.get("code") ?? "").trim();
    if (!userCode) {
      return renderActivateForm(session, "", "Enter the code shown in your terminal.", 400);
    }

    const approval = await tokenStub(env).approveDevice({
      userCode,
      email: session.email,
      sub: session.sub,
      roles: session.roles ?? {},
    });

    if (!approval.ok) {
      const message =
        approval.reason === "unknown"
          ? "That code is not valid. Check the terminal and try again."
          : approval.reason === "expired"
            ? "That code has expired. Run the command again for a fresh one."
            : "That code was already approved. Run the command again for a fresh one.";
      return renderActivateForm(session, userCode, message, 400);
    }

    return renderActivateDone(
      session,
      {
        token: approval.token,
        name: approval.name,
        expiresAt: approval.expiresAt,
      },
      requestOrigin(request, env),
    );
  }

  const code = url.searchParams.get("code") ?? "";
  if (!code.trim()) return renderActivateForm(session, "", null, 200);

  const device = await tokenStub(env).deviceFor(code);
  if (!device) {
    return renderActivateForm(session, "", "That code is not valid. Check the terminal and try again.", 404);
  }
  if (device.approved) {
    return renderActivateForm(
      session,
      code,
      "That code was already approved. Run the command again for a fresh one.",
      409,
    );
  }
  if (Date.parse(device.expiresAt) <= Date.now()) {
    return renderActivateForm(session, "", "That code has expired. Run the command again for a fresh one.", 410);
  }
  return renderActivateForm(session, code, null, 200, device);
}
