import { act, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHookWithQuery } from "../../test/utils";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import {
  useScans,
  useScan,
  ACTIVE_SCAN_POLL_MS,
  useRecentScans,
  useRunningScans,
  useCreateScan,
  useStartScan,
  useScanResults,
  useStopScan,
  useDeleteScan,
  useScanActivity,
} from "./use-scans";

vi.mock("../client", () => ({
  api: {
    GET: vi.fn(),
    POST: vi.fn(),
    DELETE: vi.fn(),
  },
}));

import { api } from "../client";
const mockGet = vi.mocked(api.GET);
const mockPost = vi.mocked(api.POST);
const mockDelete = vi.mocked(api.DELETE);

const ok = (data: unknown): Awaited<ReturnType<typeof mockGet>> =>
  ({
    data,
    error: undefined,
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockGet>>;

const fail = (message = "something went wrong"): Awaited<ReturnType<typeof mockGet>> =>
  ({
    data: undefined,
    error: { message },
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockGet>>;

const okDelete = (): Awaited<ReturnType<typeof mockDelete>> =>
  ({
    data: undefined,
    error: undefined,
    response: new Response(),
  }) as Awaited<ReturnType<typeof mockDelete>>;

const mockPagination = {
  page: 1,
  page_size: 20,
  total_items: 2,
  total_pages: 1,
};

const mockScans = [
  {
    id: "scan-1",
    status: "completed",
    targets: ["192.168.1.0/24"],
    hosts_discovered: 10,
    ports_scanned: 100,
    created_at: "2024-06-01T12:00:00Z",
    scan_type: "connect",
  },
  {
    id: "scan-2",
    status: "running",
    targets: ["10.0.0.0/8"],
    hosts_discovered: 2,
    ports_scanned: 20,
    created_at: "2024-06-02T08:00:00Z",
    scan_type: "syn",
  },
];

const mockScanResults = {
  scan_id: "scan-1",
  total_hosts: 2,
  total_ports: 4,
  open_ports: 4,
  closed_ports: 0,
  generated_at: "2024-06-01T12:05:00Z",
  results: [
    {
      id: "r-1",
      host_ip: "192.168.1.1",
      port: 80,
      state: "open",
      service: "http",
    },
  ],
};

// ── useScans ──────────────────────────────────────────────────────────────────

describe("useScans", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useScans());
    expect(result.current.isLoading).toBe(true);
  });

  it("returns scan list and pagination on success", async () => {
    mockGet.mockResolvedValue(
      ok({ data: mockScans, pagination: mockPagination }),
    );

    const { result } = renderHookWithQuery(() => useScans());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.data).toHaveLength(2);
    expect(result.current.data?.data?.[0].id).toBe("scan-1");
    expect(result.current.data?.data?.[1].id).toBe("scan-2");
    expect(result.current.data?.pagination?.total_items).toBe(2);
  });

  it("cancels scheduled active-scan polls when auth becomes required and resumes on sign-in", async () => {
    resetAuthForTests();
    vi.useFakeTimers();
    try {
      mockGet.mockResolvedValue(
        ok({
          data: [{ ...mockScans[0], status: "running" }],
          pagination: mockPagination,
        }),
      );
      renderHookWithQuery(() => useScans());
      await act(async () => {
        await Promise.resolve();
      });
      expect(mockGet).toHaveBeenCalledTimes(1);

      // Auth expires mid-interval after the 3s timer is already scheduled.
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1_500);
        markAuthRequired();
      });

      await act(async () => {
        await vi.advanceTimersByTimeAsync(9_000);
      });
      expect(mockGet).toHaveBeenCalledTimes(1);

      // Signing back in re-arms polling.
      await act(async () => {
        markSignedIn();
        await vi.advanceTimersByTimeAsync(3_000);
      });
      expect(mockGet).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
      resetAuthForTests();
    }
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("unauthorized"));

    const { result } = renderHookWithQuery(() => useScans());
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });

  it("forwards status filter as a query param", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() =>
      useScans({ status: "completed" }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans",
      expect.objectContaining({
        params: { query: { status: "completed" } },
      }),
    );
  });

  it("forwards page and page_size as query params", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() =>
      useScans({ page: 2, page_size: 10 }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans",
      expect.objectContaining({
        params: { query: { page: 2, page_size: 10 } },
      }),
    );
  });

  it("caches the result under the ['scans', 'list', params] query key", async () => {
    const params = { page: 1, page_size: 20 };
    mockGet.mockResolvedValue(
      ok({ data: mockScans, pagination: mockPagination }),
    );

    const { result, queryClient } = renderHookWithQuery(() => useScans(params));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    const cached = queryClient.getQueryData(["scans", "list", params]);
    expect(cached).toBeDefined();
  });
});

// ── useScan ───────────────────────────────────────────────────────────────────

describe("useScan", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state when an id is provided", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useScan("scan-1"));
    expect(result.current.isLoading).toBe(true);
  });

  it("returns the scan data on success", async () => {
    mockGet.mockResolvedValue(ok(mockScans[0]));

    const { result } = renderHookWithQuery(() => useScan("scan-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.id).toBe("scan-1");
    expect(result.current.data?.status).toBe("completed");
  });

  it("keeps refetching a running scan and stops once it has finished", async () => {
    vi.useFakeTimers();
    try {
      mockGet
        .mockResolvedValueOnce(ok({ ...mockScans[0], status: "running" }))
        .mockResolvedValue(ok({ ...mockScans[0], status: "completed" }));

      const { result } = renderHookWithQuery(() => useScan("scan-1"));
      await vi.waitFor(() => expect(result.current.data?.status).toBe("running"));

      await vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS);
      await vi.waitFor(() => expect(result.current.data?.status).toBe("completed"));

      const calls = mockGet.mock.calls.length;
      await vi.advanceTimersByTimeAsync(ACTIVE_SCAN_POLL_MS * 2);
      expect(mockGet.mock.calls.length).toBe(calls);
    } finally {
      vi.useRealTimers();
    }
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("not found"));

    const { result } = renderHookWithQuery(() => useScan("scan-unknown"));
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });

  it("is disabled and does not fetch when id is empty string", () => {
    const { result } = renderHookWithQuery(() => useScan(""));
    expect(result.current.isPending).toBe(true);
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("forwards the scan id as a path param", async () => {
    mockGet.mockResolvedValue(ok(mockScans[0]));

    const { result } = renderHookWithQuery(() => useScan("scan-1"));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans/{scanId}",
      expect.objectContaining({ params: { path: { scanId: "scan-1" } } }),
    );
  });

  it("caches the result under the ['scans', 'detail', id] query key", async () => {
    mockGet.mockResolvedValue(ok(mockScans[0]));

    const { result, queryClient } = renderHookWithQuery(() =>
      useScan("scan-1"),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    const cached = queryClient.getQueryData(["scans", "detail", "scan-1"]);
    expect(cached).toBeDefined();
    expect((cached as (typeof mockScans)[0]).id).toBe("scan-1");
  });
});

// ── useRecentScans ────────────────────────────────────────────────────────────

describe("useRecentScans", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useRecentScans());
    expect(result.current.isLoading).toBe(true);
  });

  it("returns scan data on success", async () => {
    mockGet.mockResolvedValue(
      ok({ data: mockScans, pagination: mockPagination }),
    );

    const { result } = renderHookWithQuery(() => useRecentScans());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.data).toHaveLength(2);
    expect(result.current.data?.data?.[0].id).toBe("scan-1");
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("server error"));

    const { result } = renderHookWithQuery(() => useRecentScans());
    await waitFor(() => expect(result.current.isError).toBe(true));
  });

  it("defaults to page_size=5", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() => useRecentScans());
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans",
      expect.objectContaining({
        params: { query: { page: 1, page_size: 5 } },
      }),
    );
  });

  it("forwards a custom limit as page_size", async () => {
    mockGet.mockResolvedValue(ok({ data: [], pagination: mockPagination }));

    const { result } = renderHookWithQuery(() => useRecentScans(3));
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans",
      expect.objectContaining({
        params: { query: { page: 1, page_size: 3 } },
      }),
    );
  });

  it("caches the result under the ['scans', 'recent', limit] query key", async () => {
    mockGet.mockResolvedValue(
      ok({ data: mockScans, pagination: mockPagination }),
    );

    const { result, queryClient } = renderHookWithQuery(() =>
      useRecentScans(5),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    const cached = queryClient.getQueryData(["scans", "recent", 5]);
    expect(cached).toBeDefined();
  });
});

// ── useRunningScans ───────────────────────────────────────────────────────────

describe("useRunningScans", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("asks for running scans under the recent scans' key", async () => {
    mockGet.mockResolvedValue(ok({ data: mockScans, pagination: mockPagination }));
    const { result, queryClient } = renderHookWithQuery(() => useRunningScans());
    expect(result.current.isLoading).toBe(true);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toEqual(mockScans);
    expect(mockGet).toHaveBeenCalledWith("/scans", {
      params: { query: { status: "running", page: 1, page_size: 100 } },
    });
    expect(queryClient.getQueryData(["scans", "recent", "running"])).toEqual(mockScans);
  });

  it("reports an error", async () => {
    mockGet.mockResolvedValue(fail("down"));
    const { result } = renderHookWithQuery(() => useRunningScans());
    await waitFor(() => expect(result.current.isError).toBe(true));
  });
});

// ── useScanResults ────────────────────────────────────────────────────────────

describe("useScanResults", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in a loading state when a scanId is provided", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() =>
      useScanResults("scan-1", "completed"),
    );
    expect(result.current.isLoading).toBe(true);
  });

  it("returns results data on success", async () => {
    mockGet.mockResolvedValue(ok(mockScanResults));

    const { result } = renderHookWithQuery(() =>
      useScanResults("scan-1", "completed"),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(result.current.data?.scan_id).toBe("scan-1");
    expect(result.current.data?.results).toHaveLength(1);
    expect(result.current.data?.total_hosts).toBe(2);
    expect(result.current.data?.open_ports).toBe(4);
  });

  it("enters error state when api.GET returns an error", async () => {
    mockGet.mockResolvedValue(fail("not found"));

    const { result } = renderHookWithQuery(() =>
      useScanResults("scan-unknown", "completed"),
    );
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(result.current.data).toBeUndefined();
  });

  it("is disabled and does not fetch when scanId is empty string", () => {
    const { result } = renderHookWithQuery(() =>
      useScanResults("", "completed"),
    );
    expect(result.current.isPending).toBe(true);
    expect(result.current.fetchStatus).toBe("idle");
    expect(mockGet).not.toHaveBeenCalled();
  });

  it("forwards the scan id as a path param", async () => {
    mockGet.mockResolvedValue(ok(mockScanResults));

    const { result } = renderHookWithQuery(() =>
      useScanResults("scan-1", "completed"),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans/{scanId}/results",
      expect.objectContaining({
        params: {
          path: { scanId: "scan-1" },
          query: { page: 1, page_size: 100 },
        },
      }),
    );
  });

  it("requests the given page", async () => {
    mockGet.mockResolvedValue(ok(mockScanResults));

    const { result } = renderHookWithQuery(() =>
      useScanResults("scan-1", "completed", 3),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith(
      "/scans/{scanId}/results",
      expect.objectContaining({
        params: {
          path: { scanId: "scan-1" },
          query: { page: 3, page_size: 100 },
        },
      }),
    );
  });

  it("caches open-port pages separately from unfiltered pages", async () => {
    mockGet.mockResolvedValue(ok(mockScanResults));

    const { result, queryClient } = renderHookWithQuery(() =>
      useScanResults("scan-1", "completed", 2, { state: "open" }),
    );
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    expect(mockGet).toHaveBeenCalledWith("/scans/{scanId}/results", {
      params: { path: { scanId: "scan-1" }, query: { page: 2, page_size: 100, state: "open" } },
    });
    const cached = queryClient.getQueryData(["scans", "results", "scan-1", 2, 100, "open", "final"]);
    expect(cached).toBeDefined();
    expect(queryClient.getQueryData(["scans", "results", "scan-1", 2, 100, undefined, "final"])).toBeUndefined();
  });

  describe("when the scan finishes", () => {
    const noPorts = { ...mockScanResults, results: [], open_ports: 0 };

    /** Renders the hook for a scan whose status the test can change. */
    function renderWithStatus(status: string) {
      const scan = { id: "scan-1", status };
      const view = renderHookWithQuery(() =>
        useScanResults(scan.id, scan.status, 1, { state: "open" }),
      );
      const update = (change: Partial<typeof scan>) => {
        Object.assign(scan, change);
        view.rerender();
      };
      return { ...view, update };
    }

    it.each(["completed", "failed"])("fetches the final results once the scan is %s", async (final) => {
      mockGet.mockResolvedValueOnce(ok(noPorts)).mockResolvedValue(ok(mockScanResults));
      const { result, update } = renderWithStatus("running");
      await waitFor(() => expect(result.current.data?.results).toEqual([]));

      update({ status: final });

      // The results read so far stay on screen until the final ones arrive.
      expect(result.current.data?.results).toEqual([]);
      expect(result.current.isLoading).toBe(false);
      await waitFor(() => expect(result.current.data?.results).toHaveLength(1));

      update({});
      expect(mockGet).toHaveBeenCalledTimes(2);
    });

    it("does not fetch again when a pending scan starts running", async () => {
      mockGet.mockResolvedValue(ok(noPorts));
      const { result, update } = renderWithStatus("pending");
      await waitFor(() => expect(result.current.isSuccess).toBe(true));

      update({ status: "running" });

      expect(result.current.fetchStatus).toBe("idle");
      expect(mockGet).toHaveBeenCalledTimes(1);
    });

    it("does not show one scan's results for another", async () => {
      mockGet
        .mockResolvedValueOnce(ok(mockScanResults))
        .mockReturnValue(new Promise(() => {}));
      const { result, update } = renderWithStatus("running");
      await waitFor(() => expect(result.current.isSuccess).toBe(true));

      update({ id: "scan-2", status: "completed" });

      expect(result.current.data).toBeUndefined();
      expect(result.current.isLoading).toBe(true);
    });
  });
});

// ── useCreateScan ─────────────────────────────────────────────────────────────

describe("useCreateScan", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("creates a scan and returns the new scan object", async () => {
    const newScan = { id: "new-scan-1", status: "pending", name: "Test scan" };
    mockPost.mockResolvedValue(ok(newScan));

    const { result, actHook } = renderHookWithQuery(() => useCreateScan());

    let data: unknown;
    await actHook(async () => {
      data = await result.current.mutateAsync({
        name: "Test scan",
        targets: ["192.168.1.1"],
        scan_type: "connect",
      });
    });

    expect(data).toMatchObject({ id: "new-scan-1", status: "pending" });
  });

  it("sends a profile with only the overrides given", async () => {
    mockPost.mockResolvedValue(ok({ id: "new-scan-p", status: "pending" }));
    const { result, actHook } = renderHookWithQuery(() => useCreateScan());
    const body = {
      name: "Profile scan",
      targets: ["10.0.0.1"],
      profile_id: "linux-server",
      exclude_slow: true,
      ports: "22",
    };
    await actHook(async () => {
      await result.current.mutateAsync(body);
    });
    expect(mockPost).toHaveBeenCalledWith("/scans", { body });
  });

  it("calls api.POST with the /scans path and request body", async () => {
    mockPost.mockResolvedValue(ok({ id: "new-scan-2", status: "pending" }));

    const { result, actHook } = renderHookWithQuery(() => useCreateScan());
    const body = {
      name: "Custom scan",
      targets: ["10.0.0.1", "10.0.0.2"],
      scan_type: "syn" as const,
      ports: "22,80,443",
      os_detection: true,
    };

    await actHook(async () => {
      await result.current.mutateAsync(body);
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/scans",
      expect.objectContaining({ body }),
    );
  });

  it("throws when api.POST returns an error", async () => {
    mockPost.mockResolvedValue(fail("validation failed"));

    const { result, actHook } = renderHookWithQuery(() => useCreateScan());

    await actHook(async () => {
      await expect(
        result.current.mutateAsync({
          name: "Bad scan",
          targets: [],
          scan_type: "connect",
        }),
      ).rejects.toThrow();
    });
  });

  it("invalidates the ['scans'] query key on success", async () => {
    mockPost.mockResolvedValue(ok({ id: "new-scan-3", status: "pending" }));
    // Seed a stale scans entry so we can verify it gets invalidated
    mockGet.mockResolvedValue(
      ok({ data: mockScans, pagination: mockPagination }),
    );

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useCreateScan(),
    );

    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync({
        name: "Invalidating scan",
        targets: ["1.2.3.4"],
        scan_type: "connect",
      });
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["scans"] }),
    );
    // The open host panel's scan history lives under ["hosts", id].
    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
  });
});

// ── useStartScan ──────────────────────────────────────────────────────────────

describe("useStartScan", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts a scan and returns the updated scan object", async () => {
    const started = { id: "scan-1", status: "running" };
    mockPost.mockResolvedValue(ok(started));

    const { result, actHook } = renderHookWithQuery(() => useStartScan());

    let data: unknown;
    await actHook(async () => {
      data = await result.current.mutateAsync("scan-1");
    });

    expect(data).toMatchObject({ id: "scan-1", status: "running" });
  });

  it("calls api.POST with the /scans/{scanId}/start path", async () => {
    mockPost.mockResolvedValue(ok({ id: "scan-1", status: "running" }));

    const { result, actHook } = renderHookWithQuery(() => useStartScan());

    await actHook(async () => {
      await result.current.mutateAsync("scan-1");
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/scans/{scanId}/start",
      expect.objectContaining({ params: { path: { scanId: "scan-1" } } }),
    );
  });

  it("throws when api.POST returns an error", async () => {
    mockPost.mockResolvedValue(fail("not found"));

    const { result, actHook } = renderHookWithQuery(() => useStartScan());

    await actHook(async () => {
      await expect(result.current.mutateAsync("bad-id")).rejects.toThrow();
    });
  });

  it("invalidates the ['scans'] query key on success", async () => {
    mockPost.mockResolvedValue(ok({ id: "scan-1", status: "running" }));

    const { result, actHook, queryClient } = renderHookWithQuery(() =>
      useStartScan(),
    );

    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    await actHook(async () => {
      await result.current.mutateAsync("scan-1");
    });

    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["scans"] }),
    );
    // The open host panel's scan history lives under ["hosts", id].
    expect(invalidateSpy).toHaveBeenCalledWith(
      expect.objectContaining({ queryKey: ["hosts"] }),
    );
  });

  it("forwards the scan id as a path param for different scan ids", async () => {
    mockPost.mockResolvedValue(ok({ id: "scan-2", status: "running" }));

    const { result, actHook } = renderHookWithQuery(() => useStartScan());

    await actHook(async () => {
      await result.current.mutateAsync("scan-2");
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/scans/{scanId}/start",
      expect.objectContaining({ params: { path: { scanId: "scan-2" } } }),
    );
  });
});

// ── useStopScan ────────────────────────────────────────────────────────────────

describe("useStopScan", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useStopScan());
    expect(result.current.isIdle).toBe(true);
  });

  it("calls POST /scans/{scanId}/stop with the correct scanId", async () => {
    mockPost.mockResolvedValue(ok({ id: "scan-123", status: "stopped" }));

    const { result, actHook } = renderHookWithQuery(() => useStopScan());

    await actHook(async () => {
      await result.current.mutateAsync("scan-123");
    });

    expect(mockPost).toHaveBeenCalledWith(
      "/scans/{scanId}/stop",
      expect.objectContaining({ params: { path: { scanId: "scan-123" } } }),
    );
  });
});

// ── useDeleteScan ──────────────────────────────────────────────────────────────

describe("useDeleteScan", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("starts in idle state", () => {
    const { result } = renderHookWithQuery(() => useDeleteScan());
    expect(result.current.isIdle).toBe(true);
  });

  it("refreshes host history, service inventory, and stats after deleting a scan", async () => {
    mockDelete.mockResolvedValue(okDelete());
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDeleteScan());
    const invalidated = vi.spyOn(queryClient, "invalidateQueries");
    await actHook(async () => { await result.current.mutateAsync("scan-1"); });
    for (const key of ["hosts", "services", "stats"]) {
      expect(invalidated).toHaveBeenCalledWith({ queryKey: [key] });
    }
  });

  it("drops the deleted scan's cached details", async () => {
    mockDelete.mockResolvedValue(okDelete());
    const { result, actHook, queryClient } = renderHookWithQuery(() => useDeleteScan());
    queryClient.setQueryDefaults(["scans"], { gcTime: Infinity });
    queryClient.setQueryData(["scans", "detail", "scan-1"], { id: "scan-1" });
    await actHook(async () => { await result.current.mutateAsync("scan-1"); });
    expect(queryClient.getQueryData(["scans", "detail", "scan-1"])).toBeUndefined();
  });

  it("calls DELETE /scans/{scanId} with the correct scanId", async () => {
    mockDelete.mockResolvedValue(okDelete());

    const { result, actHook } = renderHookWithQuery(() => useDeleteScan());

    await actHook(async () => {
      await result.current.mutateAsync("scan-456");
    });

    expect(mockDelete).toHaveBeenCalledWith(
      "/scans/{scanId}",
      expect.objectContaining({ params: { path: { scanId: "scan-456" } } }),
    );
  });
});

describe("useScanActivity", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("is loading before the request resolves", () => {
    mockGet.mockReturnValue(new Promise(() => {}));
    const { result } = renderHookWithQuery(() => useScanActivity());
    expect(result.current.isLoading).toBe(true);
    expect(result.current.data).toEqual([]);
  });

  it("requests a 7-day window and labels the days", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-12-14T12:00:00Z"));
    mockGet.mockResolvedValue(
      ok([
        { date: "2026-12-12", completed: 3, failed: 1, running: 0 },
        { date: "2026-12-13", completed: 0, failed: 0, running: 0 },
        { date: "2026-12-14", completed: 5, failed: 2, running: 1 },
      ]),
    );

    const { result } = renderHookWithQuery(() => useScanActivity());
    await waitFor(() => expect(result.current.isLoading).toBe(false));

    expect(mockGet).toHaveBeenCalledWith("/scans/activity", {
      params: { query: { days: 7 } },
    });
    expect(result.current.data).toEqual([
      { date: "Sat", completed: 3, failed: 1, running: 0 },
      { date: "Sun", completed: 0, failed: 0, running: 0 },
      { date: "Today", completed: 5, failed: 2, running: 1 },
    ]);
    vi.useRealTimers();
  });

  it("returns no days on error", async () => {
    mockGet.mockResolvedValue(fail("boom"));
    const { result } = renderHookWithQuery(() => useScanActivity());
    await waitFor(() => expect(result.current.isLoading).toBe(false));
    expect(result.current.data).toEqual([]);
    expect(result.current.isError).toBe(true);
  });
  it("keeps the days that loaded before when a refetch fails", async () => {
    mockGet.mockResolvedValueOnce(ok([{ date: "2026-12-12", completed: 3 }]));
    const { result } = renderHookWithQuery(() => useScanActivity());
    await waitFor(() => expect(result.current.data).toHaveLength(1));
    mockGet.mockResolvedValue(fail("boom"));
    act(() => result.current.refetch());
    await waitFor(() => expect(mockGet).toHaveBeenCalledTimes(2));
    await act(async () => {}); // lets the failure reach the hook
    expect(result.current.data).toHaveLength(1);
    expect(result.current.isError).toBe(false);
  });
});

