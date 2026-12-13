import { useSyncExternalStore } from "react";

// Web UI sign-in state. Credentials never live in the browser: signing in
// exchanges an API key for an HttpOnly session cookie (POST /auth/session),
// which the browser then sends on every request, WebSockets included.
//
// - authRequired: the server needs a sign-in (a request got 401, or the
//   session check on load found none). Opens the sign-in prompt.
// - signedIn: this browser holds a valid session. Shows "Sign out".
// With auth disabled on the server, both stay false and nothing changes.
// The calls that change this state live in api/session.ts.

export interface AuthState {
  authRequired: boolean;
  signedIn: boolean;
}

const INITIAL: AuthState = { authRequired: false, signedIn: false };

let state: AuthState = INITIAL;
const listeners = new Set<() => void>();
// Bumped on every sign-in. A request records it when it starts, so a 401 for
// a request sent before the latest sign-in (e.g. a poll in flight while the
// prompt was open) does not reopen the prompt.
let generation = 0;

function setState(next: AuthState): void {
  state = next;
  listeners.forEach((l) => l());
}

/** The sign-in generation to pass back to markAuthRequired for a request. */
export function authGeneration(): number {
  return generation;
}

/**
 * A request got 401 or the session check found none: open the prompt.
 * Pass the generation the request started in; 401s from before the latest
 * sign-in are ignored.
 */
export function markAuthRequired(startedIn?: number): void {
  if (startedIn !== undefined && startedIn !== generation) return;
  if (state.authRequired) return;
  setState({ authRequired: true, signedIn: false });
}

/** This browser holds a valid session. */
export function markSignedIn(): void {
  generation++;
  setState({ authRequired: false, signedIn: true });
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
