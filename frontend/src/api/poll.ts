import { getAuthState } from "../lib/auth";

/**
 * True while the sign-in prompt is open. Every poll of a protected endpoint
 * would only come back 401 then, so polling pauses. It resumes with the
 * refetch that signing in triggers: that refetch re-evaluates the interval,
 * which no longer pauses.
 */
export function pollingPaused(): boolean {
  return getAuthState().authRequired;
}

/**
 * A `refetchInterval` for a protected endpoint that polls at a fixed rate
 * (or not at all, for false), paused while signed out. For intervals that
 * depend on the query's data, start the callback with `pollingPaused()`.
 *
 * Do not use it for public endpoints (/health, /version): the header status
 * keeps polling behind the prompt.
 */
export function pollInterval(interval: number | false): () => number | false {
  return () => (pollingPaused() ? false : interval);
}
