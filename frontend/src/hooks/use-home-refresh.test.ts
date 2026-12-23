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

const INVENTORY = ["networks/address-map", "networks/stats", "hosts/changes", "stats/summary"];
const SCAN_OUTCOMES = ["scans/failed", "scans/activity"];
const DECISIONS = ["certificates/expiring", "smart-scan/profile-recommendations"];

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
  it("refetches the recent scans and that scan when a scan starts", () => {
    const { send, invalidate, flush } = setup();
    send("scan_update", { scan_id: "42", status: "running" });
    expect(invalidate).not.toHaveBeenCalled(); // waits for the delay
    expect(flush()).toEqual(["scans/recent", "scans/detail/42", "scans/results/42"]);
  });

  it("refetches what the results change a little later when a scan completes", () => {
    const { send, flush } = setup();
    send("scan_update", { scan_id: "42", status: "completed" });
    expect(flush()).toEqual(["scans/recent", "scans/detail/42", "scans/results/42"]);
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual([
      ...SCAN_OUTCOMES,
      ...INVENTORY,
      ...DECISIONS,
    ]);
  });

  it("refetches the failures, not the inventory, when a scan fails", () => {
    const { send, flush } = setup();
    send("scan_update", { scan_id: "42", status: "failed" });
    flush();
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual(SCAN_OUTCOMES);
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

  it("refetches the inventory and failed discoveries when a discovery changes state", () => {
    const { send, flush } = setup();
    send("discovery_update", { job_id: "7", status: "running" });
    expect(flush()).toEqual([...INVENTORY, "discovery/failed"]);
    send("discovery_update", { job_id: "7", status: "failed" });
    expect(flush()).toEqual([...INVENTORY, "discovery/failed"]);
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
    // The detail and results of a scan are fetched only while its panel is open.
    const lists = keys.filter((k) => !/^scans\/(detail|results)/.test(k));
    expect(lists.length).toBeGreaterThan(0);
    // "scans/recent" refetches both the recent and the running scans.
    const requests = lists.length + lists.filter((k) => k === "scans/recent").length;
    expect(requests).toBeLessThanOrEqual(90); // the default limit is 300 a minute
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
    expect(flush()).toContain(`scans/detail/${scan.scan_id}`);
  });

  it("stops listening and drops a pending refetch on unmount", () => {
    const { send, off, unmount, flush } = setup();
    send("host_status_change", { host_id: "h" });
    send("discovery_update", { job_id: "7", status: "running" });
    unmount();
    expect(off).toHaveBeenCalledTimes(3);
    expect(flush(HOME_BUSY_REFRESH_DELAY_MS)).toEqual([]);
  });

  it("does nothing without a connection", () => {
    useWs.mockReturnValue({ manager: null });
    expect(() => renderHookWithQuery(() => useHomeRefresh())).not.toThrow();
  });
});
