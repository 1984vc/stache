import type { Env } from "./env";
import { authMode } from "./auth/google";

/**
 * Copy that depends on how this deployment authenticates. Keep it here so the
 * UI does not claim Google where a private broker is in use, or vice versa.
 */
export function signInLabel(env: Env): string {
  return authMode(env) === "google" ? "Sign in with Google" : "Sign in";
}

export function signInHint(env: Env): string {
  return authMode(env) === "google"
    ? "Anyone with a Google account your sign-in policy allows."
    : "Anyone who can sign in to this server.";
}
