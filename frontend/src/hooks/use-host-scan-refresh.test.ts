import { act } from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

const mockOn = vi.fn();
const mockUnsubscribe = vi.fn();
let mockManager: { on: typeof mockOn } | null = { on: mockOn };

vi.mock("../lib/use-ws", () => ({
  useWs: vi.fn(() => ({ manager: mockManager })),
}));

import {
  useHostScanRefresh,
  HOST_REFRESH_DELAY_MS,
  LIST_REFRESH_MS,
  PENDING_SCAN_POLL_MS,
} from "./use-host-scan-refresh";
import { renderHookWithQuery } from "../test/utils";

const HOST = "host-1";
const ADDRESSES = ["192.0.2.20", "2001:db8::20"];

function scanHandler(): (msg: object) => void {
  const call = mockOn.mock.calls.find((c) => c[0] === "scan_update");
  if (!call) throw new Error("no scan_update handler registered");
  return call[1] as (msg: object) => void;
}

function setup(hostId = HOST, pending = false) {
  const rendered = renderHookWithQuery(() =>
    useHostScanRefresh(hostId, pending, ADDRESSES),
  );
  const invalidate = vi.spyOn(rendered.queryClient, "invalidateQueries");
  const keys = () => invalidate.mock.calls.map((c) => c[0]?.queryKey);
  return { ...rendered, invalidate, keys };
}

beforeEach(() => {
  vi.clearAllMocks();
  vi.useFakeTimers();
  mockManager = { on: mockOn };
  mockOn.mockReturnValue(mockUnsubscribe);
});

afterEach(() => {
  vi.useRealTimers();
});

describe("useHostScanRefresh", () => {
  it("refetches the host and the hosts list when a scan finishes", () => {
    const { keys } = setup();

    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed" } }));
    expect(keys()).toEqual([]);
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    expect(keys()).toEqual([["hosts", HOST], ["hosts"]]);
  });

  it("refreshes after a failed scan too", () => {
    const { keys } = setup();

    act(() => scanHandler()({ data: { scan_id: "s1", status: "failed" } }));
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    expect(keys()).toContainEqual(["hosts", HOST]);
  });

  it("ignores scans that are still queued or running", () => {
    const { keys } = setup();

    act(() => {
      scanHandler()({ data: { scan_id: "s1", status: "queued" } });
      scanHandler()({ data: { scan_id: "s1", status: "running" } });
      scanHandler()({ data: {} });
    });
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    expect(keys()).toEqual([]);
  });

  it("batches a burst of finished scans into one refresh", () => {
    const { keys } = setup();

    act(() => {
      scanHandler()({ data: { scan_id: "s1", status: "completed" } });
      scanHandler()({ data: { scan_id: "s2", status: "completed" } });
      scanHandler()({ data: { scan_id: "s3", status: "failed" } });
    });
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    expect(keys()).toEqual([["hosts", HOST], ["hosts"]]);
  });

  function finish(target: string | undefined, status = "completed") {
    act(() => scanHandler()({ data: { scan_id: "s1", status, target } }));
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));
  }

  it.each([
    "192.0.2.20", "2001:db8::20", "192.0.2.9, 192.0.2.20",
    "2001:0DB8:0:0:0:0:0:20", "2001:db8:0::0020",
    // A network, range or name may include the host, and so may no target.
    "192.0.2.0/24", "192.0.2.1-50", "media.example", "", undefined,
  ])("refreshes the host after a scan of %s", (target) => {
    const { keys } = setup();
    finish(target);
    expect(keys()).toEqual([["hosts", HOST], ["hosts"]]);
  });

  it.each(["192.0.2.2", "192.0.2.200", "2001:db8::2", "192.0.2.30, 192.0.2.31"])(
    "refreshes only the list after a scan of %s", (target) => {
      const { keys } = setup();
      finish(target);
      expect(keys()).toEqual([["hosts"]]);
    },
  );

  it("refreshes a host whose address is not known yet", () => {
    const rendered = renderHookWithQuery(() => useHostScanRefresh(HOST, false, []));
    const invalidate = vi.spyOn(rendered.queryClient, "invalidateQueries");
    finish("192.0.2.30");
    expect(invalidate.mock.calls.map((c) => c[0]?.queryKey)).toEqual([["hosts", HOST], ["hosts"]]);
  });

  it("refreshes the list at most once in a while, and the last scan still counts", () => {
    const { keys } = setup();
    for (let i = 0; i < 5; i++) finish("192.0.2.30");
    expect(keys()).toEqual([["hosts"]]);
    act(() => vi.advanceTimersByTime(LIST_REFRESH_MS));
    expect(keys()).toEqual([["hosts"], ["hosts"]]);
    act(() => vi.advanceTimersByTime(LIST_REFRESH_MS * 3));
    expect(keys()).toHaveLength(2);
  });

  /** The test client otherwise drops unused queries at once. */
  function setupWithCache() {
    const rendered = setup();
    rendered.queryClient.setDefaultOptions({ queries: { gcTime: Infinity } });
    return rendered;
  }

  /** Everything on the page is active, which is all but another host. */
  function showQueries(queryClient: QueryClient) {
    for (const query of queryClient.getQueryCache().findAll({ predicate: (q) => q.queryKey[1] !== "other" })) {
      vi.spyOn(query, "isActive").mockReturnValue(true);
    }
  }

  it("refetches only what a scan can change", () => {
    const { queryClient } = setupWithCache();
    const all = [
      ["hosts", HOST], ["hosts", HOST, "scans", {}], ["hosts", HOST, "duplicates"],
      ["hosts", { page: 1 }], ["hosts", "coverage", {}], ["hosts", "other"],
      ["hosts", HOST, "networks"], ["hosts", HOST, "mac-conflicts"],
      ["hosts", HOST, "ip-history"], ["hosts", HOST, "decisions", 1],
    ];
    all.forEach((key) => queryClient.setQueryData(key, {}));
    showQueries(queryClient);
    const stale = () => all.filter((key) => queryClient.getQueryState(key)?.isInvalidated);

    finish("192.0.2.20");
    expect(stale()).toEqual(all.slice(0, 6));
  });

  it("leaves the open host alone when the list is refreshed", () => {
    const { queryClient } = setupWithCache();
    queryClient.setQueryData(["hosts", HOST], {});
    showQueries(queryClient);
    finish("192.0.2.30");
    expect(queryClient.getQueryState(["hosts", HOST])?.isInvalidated).toBe(false);
  });

  it("polls only the scan history while a scan is pending", () => {
    const { keys } = setup(HOST, true);

    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS * 2));

    expect(keys()).toEqual([
      ["hosts", HOST, "scans"],
      ["hosts", HOST, "scans"],
    ]);
  });

  it("does not poll without a pending scan", () => {
    const { keys } = setup(HOST, false);

    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS * 3));

    expect(keys()).toEqual([]);
  });

  it("still refreshes the list when the panel closes right after a scan", () => {
    const { queryClient, unmount } = setupWithCache();
    queryClient.setQueryData(["hosts", { page: 1 }], {});
    queryClient.setQueryData(["hosts", HOST], {});
    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed", target: "192.0.2.20" } }));
    unmount();
    expect(queryClient.getQueryState(["hosts", { page: 1 }])?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(["hosts", HOST])?.isInvalidated).toBe(true);
  });

  it("marks a closed host stale at once, even if the list has to wait", () => {
    const { queryClient, unmount } = setupWithCache();
    finish("192.0.2.30");
    queryClient.setQueryData(["hosts", { page: 1 }], {});
    queryClient.setQueryData(["hosts", HOST], {});
    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed", target: "192.0.2.20" } }));
    unmount();
    expect(queryClient.getQueryState(["hosts", HOST])?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(["hosts", { page: 1 }])?.isInvalidated).toBe(false);
    vi.advanceTimersByTime(LIST_REFRESH_MS);
    expect(queryClient.getQueryState(["hosts", { page: 1 }])?.isInvalidated).toBe(true);
  });

  it("refreshes nothing when the panel closes without a finished scan", () => {
    const { keys, unmount } = setup();
    unmount();
    expect(keys()).toEqual([]);
  });

  it("stops polling and unsubscribes on unmount", () => {
    const { keys, unmount } = setup(HOST, true);

    unmount();
    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS * 3));

    expect(mockUnsubscribe).toHaveBeenCalled();
    expect(keys()).toEqual([]);
  });

  it("still polls when the WebSocket is unavailable", () => {
    mockManager = null;
    const { keys } = setup(HOST, true);

    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS));

    expect(mockOn).not.toHaveBeenCalled();
    expect(keys()).toEqual([["hosts", HOST, "scans"]]);
  });

  it("refetches the host and the list once when polling sees the scan finish", () => {
    mockManager = null;
    let pending = true;
    const { rerender, queryClient } = renderHookWithQuery(() =>
      useHostScanRefresh(HOST, pending, ADDRESSES),
    );
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    pending = false;
    rerender();
    rerender();
    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS * 2));

    const keys = invalidate.mock.calls.map((c) => c[0]?.queryKey);
    expect(keys).toEqual([["hosts", HOST], ["hosts"]]);
  });

  it("does not refresh again when a WebSocket refresh shows the scan finished", () => {
    let pending = true;
    const { rerender, queryClient } = renderHookWithQuery(() =>
      useHostScanRefresh(HOST, pending, ADDRESSES),
    );
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    const keys = () => invalidate.mock.calls.map((c) => c[0]?.queryKey);

    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed" } }));
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));
    pending = false;
    rerender();
    expect(keys()).toEqual([["hosts", HOST], ["hosts"]]);

    // A later scan whose event is missed is still picked up by polling.
    pending = true;
    rerender();
    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS));
    pending = false;
    rerender();
    expect(keys().slice(2)).toEqual([["hosts", HOST, "scans"], ["hosts", HOST]]);
  });

  it("does not take another host's scan for this one finishing", () => {
    let host = HOST;
    let pending = true;
    const { rerender, queryClient } = renderHookWithQuery(() =>
      useHostScanRefresh(host, pending, ADDRESSES),
    );
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    host = "host-2";
    pending = false;
    rerender();

    expect(invalidate).not.toHaveBeenCalled();
  });

  it("does nothing without a host id", () => {
    const { keys } = setup("", true);

    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS));

    expect(mockOn).not.toHaveBeenCalled();
    expect(keys()).toEqual([]);
  });

  it("keeps a scheduled refresh when the pending flag changes meanwhile", () => {
    let pending = true;
    const rendered = renderHookWithQuery(() =>
      useHostScanRefresh(HOST, pending, ADDRESSES),
    );
    const invalidate = vi.spyOn(rendered.queryClient, "invalidateQueries");

    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed" } }));
    pending = false;
    rendered.rerender();
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    const keys = invalidate.mock.calls.map((c) => c[0]?.queryKey);
    expect(keys).toEqual([["hosts", HOST], ["hosts"]]);
  });
});
