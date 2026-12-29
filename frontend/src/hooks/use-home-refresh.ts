import { useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { usePollingPaused } from "../api/poll";
import { useWs } from "../lib/use-ws";
import type { WsMessage } from "../lib/ws";

// The server limits how many requests a client can make a minute. A queue of short
// scans sends events every second for hours, so only the list of scans follows
// it closely; the rest waits longer and shares a refetch.

/** Scans and discoveries that change state within this time share one refetch. */
export const HOME_REFRESH_DELAY_MS = 2_000;
/** The same for hosts and for what a scan changes besides the list of scans. */
export const HOME_BUSY_REFRESH_DELAY_MS = 20_000;

// The keys read here are the backend's ScanUpdateMessage and
// DiscoveryUpdateMessage (internal/api/handlers). use-home-refresh.test.ts
// replays the messages the backend produces, from
// src/test/fixtures/activity-messages.json, so a renamed key fails a test.
function field(msg: WsMessage, key: string): string {
  const value = ((msg.data ?? {}) as Record<string, unknown>)[key];
  return value == null ? "" : String(value);
}

const INVENTORY = [
  ["networks", "address-map"],
  ["networks", "stats"],
  ["hosts"],
  ["stats", "summary"],
];

/**
 * Refetches what the home page shows when a scan or discovery changes state
 * or a host's status changes, ahead of the page's regular polling.
 */
export function useHomeRefresh(running = false, finishedAt?: string | null): void {
  const { manager } = useWs();
  const queryClient = useQueryClient();

  const paused = usePollingPaused();
  const previous = useRef({ running, finishedAt });

  // Refresh also works without a websocket. Keep slow requests alive between
  // ticks, then fetch the final inventory as soon as the server finishes.
  useEffect(() => {
    if (paused) return;
    function update(cancelRefetch: boolean) {
      for (const queryKey of INVENTORY) {
        void queryClient.invalidateQueries({ queryKey }, { cancelRefetch });
      }
    }
    // A short run may start and finish between two status reads.
    const justFinished = finishedAt && previous.current.finishedAt !== undefined &&
      finishedAt !== previous.current.finishedAt;
    if (!running && (previous.current.running || justFinished)) update(true);
    previous.current = { running, finishedAt };
    if (!running) return;
    const timer = setInterval(() => update(false), HOME_BUSY_REFRESH_DELAY_MS);
    return () => clearInterval(timer);
  }, [finishedAt, paused, queryClient, running]);

  useEffect(() => {
    if (!manager || paused) return;

    /** Collects keys and refetches them together, `delay` after the first. */
    function batch(delay: number, cancelRefetch: boolean) {
      const pending = new Map<string, string[]>();
      let timer: ReturnType<typeof setTimeout> | undefined;
      return {
        add(...queryKeys: string[][]) {
          for (const key of queryKeys) pending.set(key.join("/"), key);
          timer ??= setTimeout(() => {
            timer = undefined;
            for (const queryKey of pending.values()) {
              void queryClient.invalidateQueries({ queryKey }, { cancelRefetch });
            }
            pending.clear();
          }, delay);
        },
        stop: () => clearTimeout(timer),
      };
    }
    const soon = batch(HOME_REFRESH_DELAY_MS, true);
    // Lets a request that is still running finish: canceling it on every
    // batch would keep a slow one from ever completing.
    const later = batch(HOME_BUSY_REFRESH_DELAY_MS, false);

    // The last status per scan and discovery, so that a progress tick, which
    // repeats the status, refetches nothing.
    const lastStatus = new Map<string, string>();
    function changed(id: string, status: string) {
      if (lastStatus.get(id) === status) return false;
      lastStatus.set(id, status);
      return true;
    }

    const unsubscribe = [
      manager.on("scan_update", (msg) => {
        const id = field(msg, "scan_id");
        const status = field(msg, "status");
        if (!changed(`scan/${id}`, status)) return;
        soon.add(["scans", "running"]);
        if (!running && status === "completed") later.add(...INVENTORY);
      }),
      manager.on("discovery_update", (msg) => {
        if (!running && changed(`discovery/${field(msg, "job_id")}`, field(msg, "status"))) {
          soon.add(...INVENTORY);
        }
      }),
      manager.on("host_status_change", () => { if (!running) later.add(...INVENTORY); }),
    ];

    return () => {
      soon.stop();
      later.stop();
      unsubscribe.forEach((off) => off());
    };
  }, [manager, paused, queryClient, running]);
}
