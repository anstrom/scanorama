import { useSyncExternalStore } from "react";

// Web UI sign-in state. Credentials never live in the browser: signing in
// exchanges an API key for an HttpOnly session cookie (POST /auth/session),
// which the browser then sends on every request, WebSockets included.
//
// - authRequired: the server needs a sign-in (a request got 401, or the
//   session check on load found none). Opens the sign-in prompt.
// - signedIn: this browser holds a valid session. Shows "Sign out".
// - user: who is signed in (name and, for OIDC users, role), when known.
// - oidcLabel: set when the server offers OIDC sign-in; completes the
//   "Sign in with ..." button.
// - sessionKnown: the session check on load has answered (or a sign-in
//   happened), so user.role can be trusted. Admin-only pages wait for it.
// - sessionCheckFailed: the session check could not be completed (timeout,
//   network error, server error). Distinct from auth being disabled: nothing
//   is known about the session, so protected requests stay held back and the
//   layout offers a retry.
// - sessionCheckWaiting: the server refused the session check for too many
//   requests, and it is being repeated. Nothing is known yet either.
// With auth disabled on the server, both flags stay false and nothing changes.
// The calls that change this state live in api/session.ts.

export interface SessionUser {
  display_name?: string;
  auth_method?: "api_key" | "oidc";
  role?: "admin" | "operator" | "readonly";
}

export interface AuthState {
  authRequired: boolean;
  signedIn: boolean;
  user?: SessionUser;
  signingOut?: { user?: SessionUser };
  oidcLabel?: string;
  sessionKnown?: boolean;
  sessionCheckFailed?: boolean;
  sessionCheckWaiting?: boolean;
}

const INITIAL: AuthState = { authRequired: false, signedIn: false };

let state: AuthState = INITIAL;
const listeners = new Set<() => void>();
// Bumped whenever this browser is signed in or out. A request records it when
// it starts, so an answer from before the latest change is ignored: a late 401
// (e.g. for a poll in flight while the prompt was open) does not reopen the
// prompt, and a late session check does not undo a sign-out.
let generation = 0;

function setState(next: AuthState): void {
  state = next;
  listeners.forEach((l) => l());
}

/** The current generation, for a request to compare with when it is answered. */
export function authGeneration(): number {
  return generation;
}

/** Security fix: pause session updates during sign-out without discarding drafts. */
export function canApplySession(startedIn: number): boolean {
  return generation === startedIn && !state.signingOut;
}

/**
 * Security fix: hide the name immediately but keep the role and the current
 * generation (including its drafts) until DELETE or a 401 confirms sign-out.
 */
export function beginSignOut(): void {
  setState({ ...state, user: undefined, signingOut: { user: state.user } });
}

export function cancelSignOut(): void {
  if (!state.signingOut) return;
  setState({ ...state, user: state.signingOut.user, signingOut: undefined });
}

/**
 * A request got 401 or the session check found none: open the prompt.
 * Pass the generation the request started in; 401s from before the latest
 * sign-in or sign-out are ignored.
 */
export function markAuthRequired(startedIn?: number): void {
  if (startedIn !== undefined && startedIn !== generation) return;
  if (state.authRequired && !state.signingOut) return;
  generation++;
  setState({
    authRequired: true,
    signedIn: false,
    oidcLabel: state.oidcLabel,
    sessionKnown: true,
  });
}

/** This browser holds a valid session, of user when known. */
export function markSignedIn(user?: SessionUser): void {
  generation++;
  setState({
    authRequired: false,
    signedIn: true,
    user,
    oidcLabel: state.oidcLabel,
    sessionKnown: true,
  });
}

/** The session check answered: who is signed in, if anyone, is known. */
export function markSessionKnown(): void {
  if (state.sessionKnown) return;
  setState({ ...state, sessionKnown: true, sessionCheckFailed: undefined, sessionCheckWaiting: undefined });
}

/** The session check was refused for too many requests and will be repeated. */
export function markSessionCheckWaiting(): void {
  if (state.sessionKnown || state.sessionCheckWaiting) return;
  setState({ ...state, sessionCheckFailed: undefined, sessionCheckWaiting: true });
}

/**
 * The session check could not be completed, so whether auth is on, or who is
 * signed in, is unknown. Keeps the session unknown rather than guessing.
 */
export function markSessionCheckFailed(): void {
  if (state.sessionKnown || state.sessionCheckFailed) return;
  setState({ ...state, sessionCheckFailed: true, sessionCheckWaiting: undefined });
}

/**
 * Security fix: a lookup during sign-out still supplies the current role.
 * Keep the name hidden unless sign-out fails and the session continues.
 */
export function setSessionUser(user: SessionUser | undefined): void {
  if (!state.signedIn) return;
  if (state.signingOut) {
    if (user) setState({ ...state, signingOut: { user } });
    return;
  }
  setState({ ...state, user });
}

/** The server offers OIDC sign-in with this button label (undefined: not). */
export function setOIDCLabel(label: string | undefined): void {
  if (state.oidcLabel === label) return;
  setState({ ...state, oidcLabel: label });
}

export function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function getAuthState(): AuthState {
  return state;
}

export function useAuth(): AuthState {
  return useSyncExternalStore(subscribe, getAuthState);
}

/** Test helper: back to the initial state. */
export function resetAuthForTests(): void {
  generation = 0;
  setState(INITIAL);
}
