import { API_BASE_URL, RATE_LIMIT_MESSAGE } from "./client";
import { createAuthSession, deleteAuthSession, getAuthSession } from "./generated";
import { RATE_LIMIT_RETRY_MS } from "./query-client";
import {
  authGeneration,
  beginSignOut,
  canApplySession,
  cancelSignOut,
  getAuthState,
  markAuthRequired,
  markSessionCheckFailed,
  markSessionCheckWaiting,
  markSessionKnown,
  markSignedIn,
  setOIDCLabel,
  setSessionUser,
} from "../lib/auth";

const HTTP_UNAUTHORIZED = 401;
const HTTP_TOO_MANY_REQUESTS = 429;
const HTTP_UNAVAILABLE = 503;

export type SignInResult = { ok: true } | { ok: false; message: string };

/** How long the session check may take before it counts as failed. */
export const SESSION_CHECK_TIMEOUT_MS = 10_000;

/** How often a failed session check is repeated until it gets an answer. */
export const SESSION_CHECK_RETRY_MS = 5_000;

/** Asks for the session once; rejects on a timeout or network error. */
async function fetchSession(timeoutMs: number) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const { data, response } = await getAuthSession({ signal: controller.signal });
    return { data, status: response.status };
  } finally {
    clearTimeout(timer);
  }
}

/**
 * Asks the server whether auth is on and whether this browser is signed in,
 * so the prompt opens before any data request fails.
 *
 * Auth being off ({ auth_enabled: false }) releases the app at once. A check
 * that cannot be completed (timeout, network error, non-2xx answer) is not
 * the same thing: it records a failed check, which keeps protected queries
 * held back while the layout tries again. The server answers 503 when its
 * database is down and it cannot tell whether the session is valid. A
 * rate-limited check is not a failed one: it records that it is
 * waiting and tries again until it gets through, as queries do.
 *
 * An answer from before a later sign-in or sign-out says nothing about the
 * session any more and does not change it.
 */
export async function checkSession(
  timeoutMs: number = SESSION_CHECK_TIMEOUT_MS,
): Promise<void> {
  const gen = authGeneration();
  if (getAuthState().signingOut) return;
  let session;
  try {
    session = await fetchSession(timeoutMs);
    while (session.status === HTTP_TOO_MANY_REQUESTS) {
      if (canApplySession(gen)) markSessionCheckWaiting();
      await new Promise((resolve) => setTimeout(resolve, RATE_LIMIT_RETRY_MS));
      if (!canApplySession(gen)) return;
      session = await fetchSession(timeoutMs);
    }
  } catch {
    if (canApplySession(gen)) markSessionCheckFailed();
    return;
  }
  if (!canApplySession(gen)) return;
  const { data, status } = session;
  if (status === HTTP_UNAUTHORIZED) {
    markAuthRequired(gen);
    return;
  }
  if (status < 200 || status >= 300 || !data) {
    markSessionCheckFailed();
    return;
  }
  if (!data.auth_enabled) {
    markSessionKnown();
    return;
  }
  setOIDCLabel(
    data.oidc_enabled
      ? (data.oidc_button_label ?? "single sign-on")
      : undefined,
  );
  if (data.authenticated) markSignedIn(data.user);
  else markAuthRequired(gen);
}

/**
 * Fetches who is signed in after an API key sign-in. Best effort: the
 * session works without it; only the name in the top bar is missing.
 */
async function refreshUser(): Promise<void> {
  const gen = authGeneration();
  try {
    const { data } = await getAuthSession();
    // Security fix: a previous session's response must not set or clear this user's name.
    if (authGeneration() !== gen) return;
    if (data?.authenticated) setSessionUser(data.user);
  } catch {
    // Keep the session; the user display stays empty.
  }
}

/**
 * The URL that starts OIDC sign-in: a top-level navigation to the server,
 * which redirects to the provider and back.
 */
export function oidcLoginURL(remember: boolean): string {
  return `${API_BASE_URL}/auth/oidc/login?remember=${remember ? "true" : "false"}`;
}

/**
 * Exchanges an API key for a session cookie. Security fix: return no result
 * for a superseded sign-in so the form skips its error and query updates.
 */
export async function signIn(
  apiKey: string,
  remember: boolean,
): Promise<SignInResult | undefined> {
  const gen = authGeneration();
  if (getAuthState().signingOut) return;
  let status: number;
  try {
    const { response } = await createAuthSession({ api_key: apiKey, remember });
    status = response.status;
  } catch {
    if (!canApplySession(gen)) return;
    return { ok: false, message: "Could not reach the server." };
  }
  if (!canApplySession(gen)) return;
  if (status === HTTP_UNAUTHORIZED) {
    return { ok: false, message: "Invalid API key." };
  }
  if (status === HTTP_UNAVAILABLE) {
    return {
      ok: false,
      message:
        "The server cannot check sign-ins right now because its database is not available. Try again shortly.",
    };
  }
  if (status === HTTP_TOO_MANY_REQUESTS) {
    return { ok: false, message: RATE_LIMIT_MESSAGE };
  }
  if (status < 200 || status >= 300) {
    return { ok: false, message: `Server error (${status}).` };
  }
  markSignedIn();
  void refreshUser();
  return { ok: true };
}

export type SignOutResult =
  { ok: true } | { ok: false; signedOut: boolean; message: string };

/**
 * Ends the server session and reopens the prompt. The server clears the
 * cookie even when it fails to delete the session, so any HTTP answer means
 * this browser is signed out; only an unreachable server leaves it signed in.
 * Security fix: a superseded sign-out cannot restore the previous user or
 * open the prompt in a later session.
 */
export async function signOut(): Promise<SignOutResult | undefined> {
  if (getAuthState().signingOut) return;
  const gen = authGeneration();
  beginSignOut();
  let response: Response;
  try {
    ({ response } = await deleteAuthSession());
  } catch {
    if (authGeneration() !== gen) return;
    cancelSignOut();
    return {
      ok: false,
      signedOut: false,
      message: "Could not reach the server. You are still signed in.",
    };
  }
  if (authGeneration() !== gen) return;
  markAuthRequired(gen);
  if (!response.ok) {
    return {
      ok: false,
      signedOut: true,
      message:
        "Signed out in this browser, but the server could not end the session.",
    };
  }
  return { ok: true };
}
