import { act } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";

// Mock use-ws before importing the hook under test.
const mockOn = vi.fn();
const mockManager = { on: mockOn };

vi.mock("../lib/use-ws", () => ({
  useWs: vi.fn(() => ({ manager: mockManager })),
}));

vi.mock("../api/hooks/use-activity", () => ({
  useRecentActivity: vi.fn(() => ({ data: undefined })),
}));

import {
  useActivityFeed,
  parseActivityMessage,
  SCAN_REFRESH_DELAY_MS,
} from "./use-activity-feed";
import { renderHookWithQuery } from "../test/utils";
import type { WsMessage } from "../lib/ws";
import { useRecentActivity } from "../api/hooks/use-activity";
import fixture from "../test/fixtures/activity-messages.json";

const mockUseRecentActivity = vi.mocked(useRecentActivity);

// ── Helpers ───────────────────────────────────────────────────────────────────

type EventCallback = (msg: object) => void;

/**
 * Returns the registered handler for a given WS event type, or throws if none.
 * Relies on mockOn having been called as: manager.on("event_type", handler).
 */
function getHandler(eventType: string): EventCallback {
  const call = mockOn.mock.calls.find((c) => c[0] === eventType);
  if (!call) throw new Error(`No handler registered for "${eventType}"`);
  return call[1] as EventCallback;
}

function ts() {
  return new Date().toISOString();
}

// ── Tests ─────────────────────────────────────────────────────────────────────

beforeEach(() => {
  vi.clearAllMocks();
  // Reset so each test has a fresh subscription list.
  mockOn.mockReturnValue(() => {}); // returns an unsubscribe fn
  mockUseRecentActivity.mockReturnValue({ data: undefined } as ReturnType<
    typeof useRecentActivity
  >);
});

describe("useActivityFeed", () => {
  it("returns empty array initially", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    expect(result.current).toEqual([]);
  });

  it("subscribes to scan_update, discovery_update, host_status_change", () => {
    renderHookWithQuery(() => useActivityFeed());
    const eventTypes = mockOn.mock.calls.map((c) => c[0]);
    expect(eventTypes).toContain("scan_update");
    expect(eventTypes).toContain("discovery_update");
    expect(eventTypes).toContain("host_status_change");
  });

  // ── scan_update ────────────────────────────────────────────────────────────

  describe("scan query refresh", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    function setup() {
      const { queryClient } = renderHookWithQuery(() => useActivityFeed());
      const invalidate = vi.spyOn(queryClient, "invalidateQueries");
      const handler = getHandler("scan_update");
      const send = (data: object) =>
        act(() => {
          handler({ data, timestamp: ts() });
        });
      const flush = () =>
        act(() => {
          vi.advanceTimersByTime(SCAN_REFRESH_DELAY_MS);
        });
      const keys = () => invalidate.mock.calls.map((c) => c[0]?.queryKey);
      return { invalidate, send, flush, keys };
    }

    it("refreshes the scan lists and that scan after a state change", () => {
      const { send, flush, keys } = setup();

      send({ scan_id: "42", status: "completed" });
      expect(keys()).toEqual([]); // coalesced until the delay passes
      flush();

      expect(keys()).toEqual([
        ["scans", "recent"],
        ["scans", "list"],
        ["scans", "activity"],
        ["scans", "detail", "42"],
        ["scans", "results", "42"],
      ]);
    });

    it("does not refresh on a repeated status (progress tick)", () => {
      const { invalidate, send, flush } = setup();

      send({ scan_id: "42", status: "running" });
      flush();
      invalidate.mockClear();

      send({ scan_id: "42", status: "running", progress: 50 });
      flush();
      expect(invalidate).not.toHaveBeenCalled();
    });

    it("coalesces a burst of transitions into one refresh", () => {
      const { send, flush, keys } = setup();

      send({ scan_id: "1", status: "running" });
      send({ scan_id: "2", status: "running" });
      send({ scan_id: "1", status: "completed" });
      flush();

      const k = keys();
      expect(k.filter((q) => q?.[1] === "recent")).toHaveLength(1);
      expect(k).toContainEqual(["scans", "detail", "1"]);
      expect(k).toContainEqual(["scans", "detail", "2"]);
      expect(k).toHaveLength(7);
    });
  });

  it("adds scan_started event on running status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({ data: { scan_id: "42", status: "running" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(1);
    expect(result.current[0].kind).toBe("scan_started");
    expect(result.current[0].title).toBe("Scan started");
    expect(result.current[0].detail).toBe("Scan 42");
  });

  it("adds scan_started event on queued status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({ data: { scan_id: "7", status: "queued" }, timestamp: ts() });
    });

    expect(result.current[0].kind).toBe("scan_started");
    expect(result.current[0].title).toBe("Scan queued");
    expect(result.current[0].detail).toBe("Scan 7 · waiting for a worker");
  });

  it("adds scan_completed event with results count", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({
        data: { scan_id: "1", status: "completed", results_count: 5 },
        timestamp: ts(),
      });
    });

    expect(result.current[0].kind).toBe("scan_completed");
    expect(result.current[0].title).toBe("Scan completed");
    expect(result.current[0].detail).toContain("5 hosts");
  });

  it("adds scan_failed event with error message", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({
        data: { scan_id: "2", status: "failed", error: "nmap not found" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].kind).toBe("scan_failed");
    expect(result.current[0].detail).toContain("nmap not found");
  });

  it("adds scan_failed event on error status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({ data: { scan_id: "3", status: "error" }, timestamp: ts() });
    });

    expect(result.current[0].kind).toBe("scan_failed");
  });

  it("suppresses duplicate scan status ticks", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");
    const now = ts();

    act(() => {
      handler({ data: { scan_id: "5", status: "running" }, timestamp: now });
      handler({ data: { scan_id: "5", status: "running" }, timestamp: now });
      handler({ data: { scan_id: "5", status: "running" }, timestamp: now });
    });

    // Only the first transition fires.
    expect(result.current).toHaveLength(1);
  });

  it("fires again when scan transitions to a new status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({ data: { scan_id: "6", status: "running" }, timestamp: ts() });
      handler({ data: { scan_id: "6", status: "completed" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(2);
    expect(result.current[0].kind).toBe("scan_completed"); // newest first
    expect(result.current[1].kind).toBe("scan_started");
  });

  it("ignores scan_update with unknown status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("scan_update");

    act(() => {
      handler({ data: { scan_id: "9", status: "pending" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(0);
  });

  // ── discovery_update ───────────────────────────────────────────────────────

  it("adds discovery_started event on running status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("discovery_update");

    act(() => {
      handler({
        data: { job_id: "abc123def", status: "running" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].kind).toBe("discovery_started");
    expect(result.current[0].detail).toContain("abc123de");
  });

  it("adds discovery_completed event with new/gone counts", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("discovery_update");

    act(() => {
      handler({
        data: {
          job_id: "xyz",
          status: "completed",
          new_hosts: 3,
          gone_hosts: 1,
        },
        timestamp: ts(),
      });
    });

    expect(result.current[0].kind).toBe("discovery_completed");
    expect(result.current[0].detail).toContain("+3 new");
    expect(result.current[0].detail).toContain("-1 gone");
  });

  it("shows a status change alone in discovery history and live updates", () => {
    const data = { job_id: "past", status: "completed", changed_hosts: 1 };
    mockUseRecentActivity.mockReturnValue({
      data: [{ type: "discovery_update", data, timestamp: "2025-01-01T00:00:00Z" }],
    } as unknown as ReturnType<typeof useRecentActivity>);
    const { result } = renderHookWithQuery(() => useActivityFeed());
    expect(result.current[0].detail).toBe("1 changed");
    act(() => {
      getHandler("discovery_update")({
        data: { ...data, job_id: "live", changed_hosts: 2 },
        timestamp: ts(),
      });
    });
    expect(result.current.map((e) => e.detail)).toEqual(["2 changed", "1 changed"]);
  });

  it("adds discovery_completed with 'No changes recorded' when counts are zero", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("discovery_update");

    act(() => {
      handler({
        data: { job_id: "no-change", status: "completed" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].detail).toBe("No changes recorded");
  });

  it("suppresses duplicate discovery status ticks", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("discovery_update");

    act(() => {
      handler({ data: { job_id: "j1", status: "running" }, timestamp: ts() });
      handler({ data: { job_id: "j1", status: "running" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(1);
  });

  it("ignores discovery_update with unknown status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("discovery_update");

    act(() => {
      handler({ data: { job_id: "j2", status: "queued" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(0);
  });

  // ── host_status_change ─────────────────────────────────────────────────────

  it("adds host_status_change event for host going up", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({
        data: { ip_address: "192.168.1.1", new_status: "up" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].kind).toBe("host_status_change");
    expect(result.current[0].title).toBe("Host online");
    expect(result.current[0].detail).toBe("192.168.1.1");
  });

  it("adds host_status_change event for host going down", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({
        data: { ip_address: "10.0.0.5", new_status: "down" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].title).toBe("Host offline");
  });

  it("adds host_status_change event for host gone", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({
        data: { ip_address: "10.0.0.9", new_status: "gone" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].title).toBe("Host gone");
  });

  it("uses generic title for unknown host status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({
        data: { ip_address: "10.0.0.8", new_status: "unknown" },
        timestamp: ts(),
      });
    });

    expect(result.current[0].title).toBe("Host status changed");
  });

  it("ignores host_status_change with no ip_address", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({ data: { new_status: "up" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(0);
  });

  it("ignores host_status_change with no status", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({ data: { ip_address: "10.0.0.1" }, timestamp: ts() });
    });

    expect(result.current).toHaveLength(0);
  });

  // ── General ───────────────────────────────────────────────────────────────

  it("deduplicates events by id", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");
    const fixedTs = "2025-01-01T00:00:00.000Z";

    act(() => {
      // Same ip + status + timestamp → same id → should only appear once
      handler({ data: { ip_address: "10.0.0.1", new_status: "up" }, timestamp: fixedTs });
      handler({ data: { ip_address: "10.0.0.1", new_status: "up" }, timestamp: fixedTs });
    });

    expect(result.current).toHaveLength(1);
  });

  it("prepends new events (newest first)", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    const handler = getHandler("host_status_change");

    act(() => {
      handler({ data: { ip_address: "10.0.0.1", new_status: "up" }, timestamp: ts() });
      handler({ data: { ip_address: "10.0.0.2", new_status: "down" }, timestamp: ts() });
    });

    expect(result.current[0].detail).toBe("10.0.0.2"); // newest first
    expect(result.current[1].detail).toBe("10.0.0.1");
  });

  it("unsubscribes all handlers on unmount", () => {
    const unsub1 = vi.fn();
    const unsub2 = vi.fn();
    const unsub3 = vi.fn();
    mockOn
      .mockReturnValueOnce(unsub1)
      .mockReturnValueOnce(unsub2)
      .mockReturnValueOnce(unsub3);

    const { unmount } = renderHookWithQuery(() => useActivityFeed());
    unmount();

    expect(unsub1).toHaveBeenCalled();
    expect(unsub2).toHaveBeenCalled();
    expect(unsub3).toHaveBeenCalled();
  });

  it("does nothing when manager is null", async () => {
    const { useWs } = await import("../lib/use-ws");
    vi.mocked(useWs).mockReturnValueOnce({ manager: null, status: "disconnected" });

    const { result } = renderHookWithQuery(() => useActivityFeed());
    expect(result.current).toEqual([]);
    // No subscriptions should have been attempted
    expect(mockOn).not.toHaveBeenCalled();
  });

  // ── backend contract ───────────────────────────────────────────────────────
  //
  // activity-messages.json is written by the Go test
  // TestActivityMessages_FrontendFixture from the messages the backend
  // actually sends (live over /ws and from GET /activity).

  it("renders every backend activity message from the fixture", () => {
    const expected = [
      ["scan_started", "Scan queued", "10.0.0.0/24 · waiting for a worker"],
      ["scan_started", "Scan started", "10.0.0.0/24"],
      ["scan_completed", "Scan completed", "10.0.0.0/24 · 3 hosts"],
      ["scan_failed", "Scan failed", "10.0.0.0/24: nmap exited with status 1"],
      ["discovery_started", "Discovery started", "192.168.1.0/24"],
      ["discovery_completed", "Discovery completed", "192.168.1.0/24 · +2 new, -1 gone"],
      ["discovery_failed", "Discovery failed", "192.168.1.0/24: context canceled"],
      ["host_status_change", "Host offline", "192.168.1.9"],
      ["scan_completed", "Scan completed", "10.0.1.0/24"],
      ["scan_started", "Scan queued", "10.0.3.0/24 · waiting for a worker"],
      ["discovery_completed", "Discovery completed", "10.0.2.0/24 · No changes recorded"],
      ["host_status_change", "Host online", "10.0.2.7"],
    ];
    expect(fixture).toHaveLength(expected.length);

    fixture.forEach((msg, i) => {
      const ev = parseActivityMessage(msg as WsMessage);
      expect(ev, `fixture[${i}] (${msg.type})`).not.toBeNull();
      expect([ev!.kind, ev!.title, ev!.detail]).toEqual(expected[i]);
    });
  });

  it("shows live backend messages delivered over the WebSocket", () => {
    const { result } = renderHookWithQuery(() => useActivityFeed());
    act(() => {
      for (const msg of fixture) getHandler(msg.type)(msg);
    });
    // Two scans and two discoveries share an id, but each status is new.
    expect(result.current).toHaveLength(fixture.length);
    expect(result.current.map((e) => e.kind)).toContain("discovery_failed");
  });

  // ── history ────────────────────────────────────────────────────────────────

  it("shows GET /activity history on load, newest first", () => {
    mockUseRecentActivity.mockReturnValue({
      data: [...fixture].reverse(),
    } as unknown as ReturnType<typeof useRecentActivity>);

    const { result } = renderHookWithQuery(() => useActivityFeed());

    expect(result.current).toHaveLength(fixture.length);
    expect(result.current[0].detail).toBe("10.0.2.7"); // latest history entry
    const times = result.current.map((e) => Date.parse(e.timestamp));
    expect(times).toEqual([...times].sort((a, b) => b - a));
  });

  it("merges live events above history and drops duplicates", () => {
    const hostChange = fixture.find((m) => m.type === "host_status_change")!;
    mockUseRecentActivity.mockReturnValue({
      data: [hostChange],
    } as unknown as ReturnType<typeof useRecentActivity>);

    const { result } = renderHookWithQuery(() => useActivityFeed());
    expect(result.current).toHaveLength(1);

    act(() => {
      // The same transition arriving live: same changed_at, same event.
      getHandler("host_status_change")({ ...hostChange, timestamp: ts() });
      getHandler("scan_update")({
        type: "scan_update",
        timestamp: "2027-01-01T00:00:00Z",
        data: { scan_id: "new", status: "running", target: "10.9.9.9" },
      });
    });

    expect(result.current).toHaveLength(2);
    expect(result.current[0].detail).toBe("10.9.9.9");
    expect(result.current[1].title).toBe("Host offline");
  });
});

