import { QueryClient } from "@tanstack/react-query";
import { ApiError } from "./errors";
import { getAuthState } from "../lib/auth";

const HTTP_UNAUTHORIZED = 401;
const HTTP_FORBIDDEN = 403;
// One retry covers a transient network blip without doubling the load of a
// failing server.
const MAX_RETRIES = 1;

/**
 * Retry policy for queries. A 401 or 403 never succeeds on a second try: the
 * sign-in prompt is what fixes it, and signing in invalidates every query.
 * Some hooks throw the bare response body instead of an ApiError, so an open
 * sign-in prompt also stops retries, whatever the error looks like.
 */
export function shouldRetryQuery(failureCount: number, error: unknown): boolean {
  if (
    error instanceof ApiError &&
    (error.status === HTTP_UNAUTHORIZED || error.status === HTTP_FORBIDDEN)
  ) {
    return false;
  }
  if (getAuthState().authRequired) return false;
  return failureCount < MAX_RETRIES;
}

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: shouldRetryQuery,
        refetchOnWindowFocus: false,
        staleTime: 10_000,
      },
    },
  });
}
