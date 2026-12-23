import { act } from "@testing-library/react";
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
  PENDING_SCAN_POLL_MS,
} from "./use-host-scan-refresh";
import { renderHookWithQuery } from "../test/utils";

const HOST = "host-1";

function scanHandler(): (msg: object) => void {
  const call = mockOn.mock.calls.find((c) => c[0] === "scan_update");
  if (!call) throw new Error("no scan_update handler registered");
  return call[1] as (msg: object) => void;
}

function setup(hostId = HOST, pending = false) {
  const rendered = renderHookWithQuery(() =>
    useHostScanRefresh(hostId, pending),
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

  it("keeps the host's own queries out of the list refresh", () => {
    const { invalidate } = setup();

    act(() => scanHandler()({ data: { scan_id: "s1", status: "completed" } }));
    act(() => vi.advanceTimersByTime(HOST_REFRESH_DELAY_MS));

    const listCall = invalidate.mock.calls.find(
      (c) => c[0]?.queryKey?.length === 1,
    );
    const predicate = listCall?.[0]?.predicate as unknown as (q: {
      queryKey: unknown[];
    }) => boolean;
    expect(predicate({ queryKey: ["hosts", { page: 1 }] })).toBe(true);
    expect(predicate({ queryKey: ["hosts", HOST, "scans", {}] })).toBe(false);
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

  it("refetches the host once when polling sees the scan finish", () => {
    mockManager = null;
    let pending = true;
    const { rerender, queryClient } = renderHookWithQuery(() =>
      useHostScanRefresh(HOST, pending),
    );
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");

    pending = false;
    rerender();
    rerender();
    act(() => vi.advanceTimersByTime(PENDING_SCAN_POLL_MS * 2));

    const keys = invalidate.mock.calls.map((c) => c[0]?.queryKey);
    expect(keys).toEqual([["hosts", HOST]]);
  });

  it("does not refresh again when a WebSocket refresh shows the scan finished", () => {
    let pending = true;
    const { rerender, queryClient } = renderHookWithQuery(() =>
      useHostScanRefresh(HOST, pending),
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
      useHostScanRefresh(host, pending),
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
      useHostScanRefresh(HOST, pending),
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
