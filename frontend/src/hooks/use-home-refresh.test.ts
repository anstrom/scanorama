import { act } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { WsMessage } from "../lib/ws";
import { renderHookWithQuery } from "../test/utils";
import fixture from "../test/fixtures/activity-messages.json";

const { useWs } = vi.hoisted(() => ({ useWs: vi.fn() }));
vi.mock("../lib/use-ws", () => ({ useWs }));

import {
  HOME_BUSY_REFRESH_DELAY_MS,
  HOME_REFRESH_DELAY_MS,
  useHomeRefresh,
} from "./use-home-refresh";

type Handler = (msg: Partial<WsMessage>) => void;

const INVENTORY = ["networks/address-map", "networks/stats", "hosts", "stats/summary"];

function setup() {
  const handlers = new Map<string, Handler>();
  const off = vi.fn();
  useWs.mockReturnValue({
    manager: {
      on: (type: string, handler: Handler) => {
        handlers.set(type, handler);
        return off;
      },
    },
  });
  const { queryClient, unmount } = renderHookWithQuery(() => useHomeRefresh());
  const invalidate = vi.spyOn(queryClient, "invalidateQueries");
  return {
    off,
    unmount,
    invalidate,
    send: (type: string, data: object) => act(() => handlers.get(type)!({ type, data })),
    /** Lets the delay pass and returns what was refetched since the last call. */
    flush: (delay = HOME_REFRESH_DELAY_MS) => {
      act(() => void vi.advanceTimersByTime(delay));
      const keys = invalidate.mock.calls.map((c) => (c[0]?.queryKey ?? []).join("/"));
      invalidate.mockClear();
      return keys;
    },
  };
}

beforeEach(() => {
  vi.useFakeTimers();
  useWs.mockReset();
});
afterEach(() => {
  vi.useRealTimers();
});

describe("useHomeRefresh", () => {
  it("refetches the map's running scans when a scan starts", () => {
    const { send, invalidate, flush } = setup();
    send("scan_update", { scan_id: "42", status: "running" });
    expect(invalidate).not.toHaveBeenCalled(); // waits for the delay
    expect(flush()).toEqual(["scans/running"]);
  });

  it("refetches what the results change a little later when a scan completes", () => {
    const { send, flush } = setup();
    send("scan_update", { scan_id: "42", status: "completed" });
    expect(flush()).toEqual(["scans/running"]);
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual(INVENTORY);
  });

  it("skips the inventory when a scan fails", () => {
    const { send, flush } = setup();
    send("scan_update", { scan_id: "42", status: "failed" });
    flush();
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual([]);
  });

  it("ignores progress, which repeats the status", () => {
    const { send, flush } = setup();
    send("scan_update", { scan_id: "42", status: "running" });
    send("discovery_update", { job_id: "7", status: "running" });
    flush();
    send("scan_update", { scan_id: "42", status: "running", progress: 50 });
    send("discovery_update", { job_id: "7", status: "running", progress: 50 });
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual([]);
  });

  it("refetches the inventory when a discovery changes state", () => {
    const { send, flush } = setup();
    send("discovery_update", { job_id: "7", status: "running" });
    expect(flush()).toEqual(INVENTORY);
    send("discovery_update", { job_id: "7", status: "failed" });
    expect(flush()).toEqual(INVENTORY);
  });

  it("refetches once while host changes trickle in", () => {
    const { send, flush } = setup();
    for (let ms = 1_000; ms < HOME_BUSY_REFRESH_DELAY_MS; ms += 1_000) {
      send("host_status_change", { host_id: `h${ms}`, new_status: "up" });
      expect(flush(1_000), `after ${ms} ms`).toEqual([]);
    }
    expect(flush(1_000)).toEqual(INVENTORY);
  });

  it("stays far below the rate limit during a queue of short scans", () => {
    const { send, flush } = setup();
    const keys: string[] = [];
    for (let second = 0; second < 60; second++) {
      const scan_id = String(Math.floor(second / 2));
      send("scan_update", { scan_id, status: second % 2 ? "completed" : "running" });
      send("host_status_change", { host_id: `h${second}`, new_status: "up" });
      keys.push(...flush(1_000));
    }
    expect(keys.length).toBeGreaterThan(0);
    expect(keys.length).toBeLessThanOrEqual(90); // the default limit is 300 a minute
  });

  it("lets a running request finish when it refetches for host changes", () => {
    const { send, invalidate } = setup();
    send("host_status_change", { host_id: "h" });
    act(() => void vi.advanceTimersByTime(HOME_BUSY_REFRESH_DELAY_MS));
    expect(invalidate).toHaveBeenCalledWith(
      { queryKey: ["networks", "address-map"] },
      { cancelRefetch: false },
    );
  });

  // The fixture holds the messages the backend produces; a Go test keeps it so.
  it("understands every message the backend sends", () => {
    const { send, flush } = setup();
    for (const msg of fixture) {
      send(msg.type, msg.data);
      expect(flush(HOME_BUSY_REFRESH_DELAY_MS), `${msg.type} at ${msg.timestamp}`).not.toEqual([]);
    }
    const scan = fixture.find((m) => m.type === "scan_update")!.data as { scan_id: string };
    send("scan_update", { ...scan, status: "running" });
    expect(flush()).toContain("scans/running");
  });

  it("stops listening and drops a pending refetch on unmount", () => {
    const { send, off, unmount, flush } = setup();
    send("host_status_change", { host_id: "h" });
    send("discovery_update", { job_id: "7", status: "running" });
    unmount();
    expect(off).toHaveBeenCalledTimes(3);
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual([]);
  });

  it("updates the inventory at a modest interval and once more on completion without a socket", () => {
    useWs.mockReturnValue({ manager: null });
    let running = true;
    const { queryClient, rerender } = renderHookWithQuery(() => useHomeRefresh(running));
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    act(() => void vi.advanceTimersByTime(HOME_BUSY_REFRESH_DELAY_MS - 1));
    expect(invalidate).not.toHaveBeenCalled();
    act(() => void vi.advanceTimersByTime(1));
    expect(invalidate.mock.calls.map(([filter]) => filter?.queryKey?.join("/"))).toEqual(INVENTORY);
    invalidate.mockClear();
    running = false;
    rerender();
    expect(invalidate.mock.calls.map(([filter]) => filter?.queryKey?.join("/"))).toEqual(INVENTORY);
    invalidate.mockClear();
    act(() => void vi.advanceTimersByTime(HOME_BUSY_REFRESH_DELAY_MS));
    expect(invalidate).not.toHaveBeenCalled();
  });

  it("updates once for a refresh that finished between status reads", () => {
    useWs.mockReturnValue({ manager: null });
    let finishedAt: string | null = null;
    const { queryClient, rerender } = renderHookWithQuery(() => useHomeRefresh(false, finishedAt));
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    finishedAt = "2026-12-01T10:15:00Z";
    rerender();
    rerender();
    expect(invalidate.mock.calls.map(([filter]) => filter?.queryKey?.join("/"))).toEqual(INVENTORY);
  });

  it("does not reload the inventory for an old result on the first status read", () => {
    useWs.mockReturnValue({ manager: null });
    let finishedAt: string | undefined = undefined;
    const { queryClient, rerender } = renderHookWithQuery(() => useHomeRefresh(false, finishedAt));
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    finishedAt = "2026-12-01T10:15:00Z";
    rerender();
    expect(invalidate).not.toHaveBeenCalled();
  });

  it("does nothing without a connection", () => {
    useWs.mockReturnValue({ manager: null });
    expect(() => renderHookWithQuery(() => useHomeRefresh())).not.toThrow();
  });
});
