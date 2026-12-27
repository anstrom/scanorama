import { renderHook, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { createQueryWrapper, renderHookWithQuery } from "../../test/utils";
import {
  useProfileRecommendations,
  useTriggerSmartScan,
  useSmartScanSuggestions,
  useTriggerSmartScanBatch,
  useTriggerSmartScanFiltered,
} from "./use-smart-scan";

vi.mock("../client", () => ({
  api: { GET: vi.fn(), POST: vi.fn() },
}));

import { api } from "../client";
const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);

const ok = (data: unknown) =>
  Promise.resolve({
    data,
    error: undefined,
    response: new Response(),
  }) as unknown as ReturnType<typeof mockGet>;
const fail = (message = "error") =>
  Promise.resolve({
    data: undefined,
    error: { message },
    response: new Response(null, { status: 500 }),
  }) as unknown as ReturnType<typeof mockGet>;

const summary = {
  no_os_info: { count: 2, action: "os_detection" },
  no_ports: { count: 1, action: "port_expansion" },
  no_services: { count: 0, action: "service_scan" },
  stale: { count: 0, action: "refresh" },
  well_known: { count: 4, action: "skip" },
  total_hosts: 7,
};

beforeEach(() => {
  vi.clearAllMocks();
});

describe("useSmartScanSuggestions", () => {
  it("is loading before the response arrives", () => {
    mockGet.mockReturnValue(new Promise(() => {}) as ReturnType<typeof mockGet>);
    const { result } = renderHookWithQuery(() => useSmartScanSuggestions());
    expect(result.current.isLoading).toBe(true);
  });

  it("fetches fleet-wide counts without a CIDR", async () => {
    mockGet.mockReturnValue(ok(summary));
    const { result } = renderHookWithQuery(() => useSmartScanSuggestions());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data?.total_hosts).toBe(7);
    expect(mockGet).toHaveBeenCalledWith("/smart-scan/suggestions", undefined);
  });

  it("passes network_cidr when given", async () => {
    mockGet.mockReturnValue(ok(summary));
    const { result } = renderHookWithQuery(() =>
      useSmartScanSuggestions(true, "10.0.0.0/24"),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(mockGet).toHaveBeenCalledWith("/smart-scan/suggestions", {
      params: { query: { network_cidr: "10.0.0.0/24" } },
    });
  });

  it("does not fetch when disabled", () => {
    renderHookWithQuery(() => useSmartScanSuggestions(false, "10.0.0.0/24"));
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("surfaces errors", async () => {
    mockGet.mockReturnValue(fail("db down"));
    const { result } = renderHookWithQuery(() => useSmartScanSuggestions());
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

describe("useProfileRecommendations", () => {
  it("surfaces a failed request without retrying", async () => {
    mockGet.mockReturnValue(fail("db down"));
    const { Wrapper, queryClient } = createQueryWrapper();
    queryClient.setDefaultOptions({ queries: { retry: 1, retryDelay: 0 } });
    const { result } = renderHook(() => useProfileRecommendations(), { wrapper: Wrapper });

    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(mockGet).toHaveBeenCalledExactlyOnceWith("/smart-scan/profile-recommendations");
  });
});

describe("useTriggerSmartScan", () => {
  it("refreshes host queries so the host panel shows the queued scan", async () => {
    mockPost.mockReturnValue(
      ok({ queued: true, stage: "ports" }) as unknown as ReturnType<
        typeof mockPost
      >,
    );
    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useTriggerSmartScan(),
    );
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => {
      await result.current.mutateAsync("host-1");
    });
    expect(mockPost).toHaveBeenCalledWith("/smart-scan/hosts/{id}/trigger", {
      params: { path: { id: "host-1" } },
    });
    expect(invalidate).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
    expect(invalidate).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["scans"] }),
    );
  });
});

describe("useTriggerSmartScanBatch", () => {
  it("posts the batch filter and returns the result", async () => {
    mockPost.mockReturnValue(
      ok({ queued: 3, skipped: 1 }) as unknown as ReturnType<typeof mockPost>,
    );
    const { result, actHook } = renderHookWithQuery(() =>
      useTriggerSmartScanBatch(),
    );
    let queued: number | undefined;
    await actHook(async () => {
      const res = await result.current.mutateAsync({
        network_cidr: "10.0.0.0/24",
      });
      queued = res.queued;
    });
    expect(queued).toBe(3);
    expect(mockPost).toHaveBeenCalledWith("/smart-scan/trigger-batch", {
      body: { network_cidr: "10.0.0.0/24" },
    });
  });

  it("throws on an API error", async () => {
    mockPost.mockReturnValue(
      fail("boom") as unknown as ReturnType<typeof mockPost>,
    );
    const { result, actHook } = renderHookWithQuery(() =>
      useTriggerSmartScanBatch(),
    );
    await actHook(async () => {
      await expect(
        result.current.mutateAsync({ network_cidr: "10.0.0.0/24" }),
      ).rejects.toThrow();
    });
  });
});

describe("useTriggerSmartScanFiltered", () => {
  const reply = () => ok({ queued: 1 }) as unknown as ReturnType<typeof mockPost>;

  it("posts the listed hosts without the list filters", async () => {
    mockPost.mockReturnValue(reply());
    const { result, actHook } = renderHookWithQuery(() => useTriggerSmartScanFiltered());
    await actHook(async () => {
      await result.current.mutateAsync({ scope: { hostIds: ["a", "b"] } });
    });
    expect(mockPost).toHaveBeenLastCalledWith("/smart-scan/trigger-filtered", {
      params: { query: {} },
      body: { host_ids: ["a", "b"], stage: undefined },
    });
  });

  it("posts the list filters for every matching host", async () => {
    mockPost.mockReturnValue(reply());
    const { result, actHook } = renderHookWithQuery(() => useTriggerSmartScanFiltered());
    await actHook(async () => {
      await result.current.mutateAsync({ scope: { filters: { status: "up" } }, stage: "refresh" });
    });
    expect(mockPost).toHaveBeenLastCalledWith("/smart-scan/trigger-filtered", {
      params: { query: { status: "up" } },
      body: { all_matching: true, stage: "refresh" },
    });
  });

  it("throws on an API error", async () => {
    mockPost.mockReturnValue(fail("too many hosts") as unknown as ReturnType<typeof mockPost>);
    const { result, actHook } = renderHookWithQuery(() => useTriggerSmartScanFiltered());
    await actHook(async () => {
      await expect(result.current.mutateAsync({ scope: { hostIds: ["a"] } })).rejects.toThrow("too many hosts");
    });
  });
});
