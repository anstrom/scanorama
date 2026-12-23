import { useEffect } from "react";
import { useQueryClient } from "@tanstack/react-query";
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

const SCAN_OUTCOMES = [
  ["scans", "failed"],
  ["scans", "activity"],
];
const INVENTORY = [
  ["networks", "address-map"],
  ["networks", "stats"],
  ["hosts", "changes"],
  ["stats", "summary"],
];
const DISCOVERIES = [["discovery", "failed"]];
/** What scan results change besides the inventory. */
const DECISIONS = [
  ["certificates", "expiring"],
  ["smart-scan", "profile-recommendations"],
];

/**
 * Refetches what the home page shows when a scan or discovery changes state
 * or a host's status changes, ahead of the page's regular polling.
 */
export function useHomeRefresh(): void {
  const { manager } = useWs();
  const queryClient = useQueryClient();

  useEffect(() => {
    if (!manager) return;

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
        soon.add(["scans", "recent"]);
        if (id) soon.add(["scans", "detail", id], ["scans", "results", id]);
        if (status === "completed" || status === "failed") later.add(...SCAN_OUTCOMES);
        if (status === "completed") later.add(...INVENTORY, ...DECISIONS);
      }),
      manager.on("discovery_update", (msg) => {
        if (changed(`discovery/${field(msg, "job_id")}`, field(msg, "status"))) {
          soon.add(...INVENTORY, ...DISCOVERIES);
        }
      }),
      manager.on("host_status_change", () => later.add(...INVENTORY)),
    ];

    return () => {
      soon.stop();
      later.stop();
      unsubscribe.forEach((off) => off());
    };
  }, [manager, queryClient]);
}
