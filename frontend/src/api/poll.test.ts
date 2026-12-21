import { act } from "@testing-library/react";
import { useQuery } from "@tanstack/react-query";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { usePollInterval } from "./poll";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../lib/auth";
import { renderHookWithQuery } from "../test/utils";

describe("usePollInterval", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  afterEach(() => {
    vi.useRealTimers();
    resetAuthForTests();
  });

  it("cancels an already-scheduled poll timer when auth becomes required and resumes on sign-in", async () => {
    vi.useFakeTimers();
    const queryFn = vi.fn().mockResolvedValue({ ok: true });

    renderHookWithQuery(() =>
      useQuery({
        queryKey: ["protected-poll"],
        queryFn,
        refetchInterval: usePollInterval(1_000),
      }),
    );

    // Flush initial fetch so TanStack Query schedules the 1s refetch timer.
    await act(async () => {
      await Promise.resolve();
    });
    expect(queryFn).toHaveBeenCalledTimes(1);

    // Halfway through the interval, the session expires.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(500);
      markAuthRequired();
    });

    // Advancing past several intervals must not fire the cancelled timer.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000);
    });
    expect(queryFn).toHaveBeenCalledTimes(1);

    // Signing back in restores polling.
    await act(async () => {
      markSignedIn();
      await vi.advanceTimersByTimeAsync(1_000);
    });
    expect(queryFn).toHaveBeenCalledTimes(2);
  });

  it("returns false when the requested interval is false even while signed in", () => {
    const { result } = renderHookWithQuery(() => usePollInterval(false));
    expect(result.current).toBe(false);
  });
});
