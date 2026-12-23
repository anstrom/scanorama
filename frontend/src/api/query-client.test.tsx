import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import {
  createQueryClient,
  queryRetryDelay,
  RATE_LIMIT_RETRY_MS,
  retryRateLimitedOnly,
  shouldRetryQuery,
} from "./query-client";
import { ApiError } from "./errors";
import { markAuthRequired, resetAuthForTests } from "../lib/auth";

describe("shouldRetryQuery", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("retries a server error once", () => {
    const err = new ApiError(500, { message: "boom" });
    expect(shouldRetryQuery(0, err)).toBe(true);
    expect(shouldRetryQuery(1, err)).toBe(false);
  });

  it("retries a network failure once", () => {
    expect(shouldRetryQuery(0, new TypeError("Failed to fetch"))).toBe(true);
    expect(shouldRetryQuery(1, new TypeError("Failed to fetch"))).toBe(false);
  });

  it.each([401, 403])("never retries a %i ApiError", (status) => {
    expect(shouldRetryQuery(0, new ApiError(status, { error: "no" }))).toBe(
      false,
    );
  });

  it.each([401, 403])(
    "never retries a plain Error carrying status %i",
    (status) => {
      // use-dashboard and use-expiring-certs throw these, not ApiErrors.
      const err = Object.assign(new Error("request failed"), { status });
      expect(shouldRetryQuery(0, err)).toBe(false);
    },
  );

  it("still retries a plain Error with a non-auth status once", () => {
    const err = Object.assign(new Error("request failed"), { status: 502 });
    expect(shouldRetryQuery(0, err)).toBe(true);
    expect(shouldRetryQuery(1, err)).toBe(false);
  });

  it("does not retry anything while the sign-in prompt is open", () => {
    markAuthRequired();
    // Some hooks throw the bare response body, which carries no status.
    expect(shouldRetryQuery(0, { error: "unauthorized" })).toBe(false);
    expect(shouldRetryQuery(0, new ApiError(500, null))).toBe(false);
  });
});

// The limiter's response body, as hooks that throw the bare body see it.
const RATE_LIMIT_BODY = {
  error: "Rate limit exceeded",
  message: "Maximum 300 requests per 1m0s",
  retry_after: 60,
};

describe("rate-limited queries", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it.each([
    ["an ApiError", new ApiError(429, RATE_LIMIT_BODY)],
    ["a plain Error with a status", Object.assign(new Error("x"), { status: 429 })],
    ["the bare response body", RATE_LIMIT_BODY],
  ])("keeps retrying %s, at the rate-limit pace", (_name, error) => {
    expect(shouldRetryQuery(50, error)).toBe(true);
    expect(retryRateLimitedOnly(50, error as Error)).toBe(true);
    expect(queryRetryDelay(50, error)).toBe(RATE_LIMIT_RETRY_MS);
  });

  it("stops retrying while the sign-in prompt is open", () => {
    markAuthRequired();
    const error = new ApiError(429, RATE_LIMIT_BODY);
    expect(shouldRetryQuery(0, error)).toBe(false);
    expect(retryRateLimitedOnly(0, error)).toBe(false);
  });

  it("leaves other errors to the usual rules", () => {
    const error = new ApiError(500, { message: "boom" });
    expect(retryRateLimitedOnly(0, error)).toBe(false);
    expect(queryRetryDelay(0, error)).toBe(1_000);
    expect(queryRetryDelay(10, error)).toBe(30_000);
  });
});

describe("createQueryClient", () => {
  beforeEach(() => {
    resetAuthForTests();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("keeps loaded data and shows no error while refetches are rate limited", async () => {
    vi.useFakeTimers();
    const limited = new ApiError(429, RATE_LIMIT_BODY);
    const queryFn = vi
      .fn()
      .mockResolvedValueOnce("old")
      .mockRejectedValueOnce(limited)
      .mockRejectedValueOnce(limited)
      .mockRejectedValueOnce(limited)
      .mockResolvedValue("new");
    const client = createQueryClient();
    const seen: Array<[unknown, boolean]> = [];
    const { result } = renderHook(
      () => {
        const query = useQuery({ queryKey: ["limited"], queryFn });
        seen.push([query.data, query.isError]);
        return query;
      },
      { wrapper: wrapperFor(client) },
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(result.current.data).toBe("old");

    act(() => void client.invalidateQueries({ queryKey: ["limited"] }));
    await act(() => vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS * 2));
    expect(queryFn).toHaveBeenCalledTimes(4);
    expect(result.current.data).toBe("old");

    // One more ms: the query client hands results to components on a 0 ms timer.
    await act(() => vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS + 1));
    expect(result.current.data).toBe("new");
    expect(seen.some(([, isError]) => isError)).toBe(false);
  });

  it("keeps a first load loading while it is rate limited", async () => {
    vi.useFakeTimers();
    const queryFn = vi
      .fn()
      .mockRejectedValueOnce(new ApiError(429, RATE_LIMIT_BODY))
      .mockResolvedValue("data");
    const { result } = renderHook(
      () => useQuery({ queryKey: ["limited-first"], queryFn }),
      { wrapper: wrapperFor(createQueryClient()) },
    );
    await act(() => vi.advanceTimersByTimeAsync(0));
    expect(queryFn).toHaveBeenCalledTimes(1);
    expect(result.current.isLoading).toBe(true);
    expect(result.current.isError).toBe(false);

    // One more ms: the query client hands results to components on a 0 ms timer.
    await act(() => vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS + 1));
    expect(result.current.data).toBe("data");
  });

  function wrapperFor(client: ReturnType<typeof createQueryClient>) {
    return function Wrapper({ children }: { children: ReactNode }) {
      return (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      );
    };
  }

  it("runs a query that fails with 401 exactly once", async () => {
    const queryFn = vi.fn().mockRejectedValue(new ApiError(401, null));
    const { result } = renderHook(
      () => useQuery({ queryKey: ["protected"], queryFn }),
      { wrapper: wrapperFor(createQueryClient()) },
    );
    // The default retry delay is 1s, longer than waitFor's timeout, so a retry
    // would keep the query from ever reaching the error state here.
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(queryFn).toHaveBeenCalledTimes(1);
  });

  it("runs a query that fails with a plain Error status 401 exactly once", async () => {
    const queryFn = vi
      .fn()
      .mockRejectedValue(Object.assign(new Error("unauthorized"), { status: 401 }));
    const { result } = renderHook(
      () => useQuery({ queryKey: ["plain-401"], queryFn }),
      { wrapper: wrapperFor(createQueryClient()) },
    );
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(queryFn).toHaveBeenCalledTimes(1);
  });

  it("runs a query that fails with 403 exactly once", async () => {
    const queryFn = vi.fn().mockRejectedValue(new ApiError(403, null));
    const { result } = renderHook(
      () => useQuery({ queryKey: ["forbidden"], queryFn }),
      { wrapper: wrapperFor(createQueryClient()) },
    );
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(queryFn).toHaveBeenCalledTimes(1);
  });
});
