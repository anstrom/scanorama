import { API_BASE_URL, api } from "./client";
import {
  authGeneration,
  markAuthRequired,
  markSessionKnown,
  markSignedIn,
  setOIDCLabel,
  setSessionUser,
} from "../lib/auth";

const HTTP_UNAUTHORIZED = 401;
const HTTP_UNAVAILABLE = 503;

export type SignInResult = { ok: true } | { ok: false; message: string };

/**
 * Asks the server whether auth is on and whether this browser is signed in,
 * so the prompt opens before any data request fails. No-op when auth is off.
 */
export async function checkSession(): Promise<void> {
  const gen = authGeneration();
  let data;
  try {
    ({ data } = await api.GET("/auth/session"));
  } catch {
    // Server unreachable: data requests will fail visibly on their own, and
    // a later 401 still opens the prompt.
    markSessionKnown();
    return;
  }
  if (!data?.auth_enabled) {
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
  try {
    const { data } = await api.GET("/auth/session");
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

/** Exchanges an API key for a session cookie. */
export async function signIn(
  apiKey: string,
  remember: boolean,
): Promise<SignInResult> {
  let status: number;
  try {
    const { response } = await api.POST("/auth/session", {
      body: { api_key: apiKey, remember },
    });
    status = response.status;
  } catch {
    return { ok: false, message: "Could not reach the server." };
  }
  if (status === HTTP_UNAUTHORIZED) {
    return { ok: false, message: "Invalid API key." };
  }
  if (status === HTTP_UNAVAILABLE) {
    return { ok: false, message: "Sign-in needs the server's database." };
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
 */
export async function signOut(): Promise<SignOutResult> {
  let response: Response;
  try {
    ({ response } = await api.DELETE("/auth/session"));
  } catch {
    return {
      ok: false,
      signedOut: false,
      message: "Could not reach the server. You are still signed in.",
    };
  }
  markAuthRequired();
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
