import { useAuth } from "../lib/auth";

/**
 * Reactively reports whether protected polling is paused because the sign-in
 * prompt is open. Subscribing via `useAuth()` causes hooks to re-render with
 * `refetchInterval: false` as soon as `authRequired` becomes true, clearing
 * any already-scheduled TanStack Query timer instead of letting it fire behind
 * the prompt.
 */
export function usePollingPaused(): boolean {
  return useAuth().authRequired;
}

/**
 * Reactively gates a fixed `refetchInterval` on the sign-in state.
 * For data-driven intervals, read `const paused = usePollingPaused()` and pass
 * `refetchInterval: paused ? false : (query) => ...`.
 *
 * Do not use for public endpoints (/health, /version): the header status
 * keeps polling behind the prompt.
 */
export function usePollInterval(interval: number | false): number | false {
  return usePollingPaused() ? false : interval;
}
