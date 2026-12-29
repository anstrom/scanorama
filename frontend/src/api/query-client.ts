import { useLayoutEffect } from "react";
import { QueryClient, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "./errors";
import { authGeneration, getAuthState, subscribe } from "../lib/auth";

const HTTP_UNAUTHORIZED = 401;
const HTTP_FORBIDDEN = 403;
const HTTP_TOO_MANY_REQUESTS = 429;
// One retry covers a transient network blip without doubling the load of a
// failing server.
const MAX_RETRIES = 1;
const RETRY_BASE_MS = 1_000;
const RETRY_MAX_MS = 30_000;

/** How often a rate-limited query tries again. The server doesn't count
 * rejected requests, so trying again does not prolong the limit. */
export const RATE_LIMIT_RETRY_MS = 5_000;

/**
 * The HTTP status carried by a query error, if any. Not every hook throws an
 * ApiError: some throw a plain Error with a numeric `status` property.
 */
function getErrorStatus(error: unknown): number | undefined {
  if (error instanceof ApiError) return error.status;
  const status = (error as { status?: unknown } | null | undefined)?.status;
  return typeof status === "number" ? status : undefined;
}

/**
 * Whether the server's rate limit rejected the request. For hooks that throw
 * the bare response body, `retry_after` marks it: only the limiter sends that.
 */
function isRateLimited(error: unknown): boolean {
  if (getErrorStatus(error) === HTTP_TOO_MANY_REQUESTS) return true;
  const body = error as { retry_after?: unknown } | null | undefined;
  return typeof body?.retry_after === "number";
}

/**
 * Retry policy for queries that opt out of retries. A rate-limited query still
 * tries again until it gets through: it never reaches its error state, so the
 * page keeps what it shows.
 */
export function retryRateLimitedOnly(_failureCount: number, error: Error): boolean {
  return isRateLimited(error) && !getAuthState().authRequired;
}

/** Delay before a query's next try: fixed when rate limited, else doubling. */
export function queryRetryDelay(failureCount: number, error: unknown): number {
  if (isRateLimited(error)) return RATE_LIMIT_RETRY_MS;
  return Math.min(RETRY_BASE_MS * 2 ** failureCount, RETRY_MAX_MS);
}

/**
 * Retry policy for queries. Rate-limited queries retry until they get through.
 * A 401 or 403 never succeeds on a second try: the sign-in prompt is what fixes
 * it, and signing in invalidates every query.
 * Some hooks throw the bare response body instead of an ApiError, so an open
 * sign-in prompt also stops retries, whatever the error looks like.
 */
export function shouldRetryQuery(failureCount: number, error: unknown): boolean {
  const status = getErrorStatus(error);
  if (status === HTTP_UNAUTHORIZED || status === HTTP_FORBIDDEN) return false;
  if (getAuthState().authRequired) return false;
  if (isRateLimited(error)) return true;
  return failureCount < MAX_RETRIES;
}

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: shouldRetryQuery,
        retryDelay: queryRetryDelay,
        refetchOnWindowFocus: false,
        staleTime: 10_000,
      },
    },
  });
}

/** Clear synchronously on session expiry, completed sign-out or a change of user.
 * A failed sign-out keeps the same generation and its cached data. */
export function useSessionCache() {
  const client = useQueryClient();
  useLayoutEffect(() => {
    let generation = authGeneration();
    let signedIn = getAuthState().signedIn;
    return subscribe(() => {
      if (generation === authGeneration()) return;
      generation = authGeneration();
      const next = getAuthState();
      if (next.authRequired || signedIn) client.clear();
      signedIn = next.signedIn;
    });
  }, [client]);
}
