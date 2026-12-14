import { createElement, type ReactNode } from "react";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { useRecentActivity } from "./use-activity";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
  },
}));

import { api } from "../client";
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const mockGet = vi.mocked((api as any).GET);

const ok = (data: unknown) =>
  Promise.resolve({ data, error: undefined, response: new Response() });

const fail = (msg = "error") =>
  Promise.resolve({
    data: undefined,
    error: { message: msg },
    response: new Response(null, { status: 500 }),
  });

const scanEvent = {
  type: "scan_update",
  timestamp: "2026-12-14T12:00:00Z",
  data: { scan_id: "s1", status: "completed", target: "10.0.0.0/24" },
};

describe("useRecentActivity", () => {
  beforeEach(() => {
    mockGet.mockReset();
  });

  it("is loading before the request resolves", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useRecentActivity());
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the events from GET /activity", async () => {
    mockGet.mockReturnValue(ok({ events: [scanEvent] }));
    const { result } = renderHookWithQuery(() => useRecentActivity());

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([scanEvent]);
    expect(mockGet).toHaveBeenCalledWith("/activity", {
      params: { query: { limit: 50 } },
    });
  });

  it("returns an empty list when the body has no events", async () => {
    mockGet.mockReturnValue(ok({}));
    const { result } = renderHookWithQuery(() => useRecentActivity());

    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual([]);
  });

  it("surfaces an error", async () => {
    mockGet.mockReturnValue(fail("boom"));
    const { result } = renderHookWithQuery(() => useRecentActivity());

    await waitFor(() => expect(result.current.isError).toBe(true));
  });

  it("refetches when the panel mounts again, even with the history cached", async () => {
    mockGet.mockReturnValue(ok({ events: [scanEvent] }));
    // A long-lived cache, as in the app: the history must not come from it.
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 5 * 60_000 } },
    });
    const wrapper = ({ children }: { children: ReactNode }) =>
      createElement(QueryClientProvider, { client }, children);

    const first = renderHook(() => useRecentActivity(), { wrapper });
    await waitFor(() => expect(first.result.current.isSuccess).toBe(true));
    first.unmount();

    const second = renderHook(() => useRecentActivity(), { wrapper });
    await waitFor(() => expect(mockGet).toHaveBeenCalledTimes(2));
    second.unmount();
  });
});
