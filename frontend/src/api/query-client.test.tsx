import { describe, it, expect, beforeEach, vi } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { createQueryClient, shouldRetryQuery } from "./query-client";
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

describe("createQueryClient", () => {
  beforeEach(() => {
    resetAuthForTests();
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
