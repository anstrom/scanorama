import { useState, useEffect, useRef, useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useWs } from "../lib/use-ws";
import type { WsMessage } from "../lib/ws";
import { useRecentActivity } from "../api/hooks/use-activity";

// ── Event model ───────────────────────────────────────────────────────────────

export type ActivityEventKind =
  | "scan_started"
  | "scan_completed"
  | "scan_failed"
  | "discovery_started"
  | "discovery_completed"
  | "discovery_failed"
  | "host_status_change";

export interface ActivityEvent {
  id: string;
  kind: ActivityEventKind;
  title: string;
  detail: string;
  timestamp: string;
  href?: string; // optional navigation target
}

const MAX_EVENTS = 100;
// Scan state changes arriving within this window share one refetch.
export const SCAN_REFRESH_DELAY_MS = 1_000;

// ── Parsers ───────────────────────────────────────────────────────────────────
//
// The keys read here are the backend's ScanUpdateMessage,
// DiscoveryUpdateMessage and HostStatusMessage (internal/api/handlers).
// use-activity-feed.test.ts replays the messages the backend produces, from
// src/test/fixtures/activity-messages.json, so a renamed key fails a test.

type Data = Record<string, unknown>;

function str(v: unknown): string {
  return v == null ? "" : String(v);
}

function num(v: unknown): number {
  return typeof v === "number" ? v : 0;
}

function timestampOf(msg: WsMessage): string {
  return msg.timestamp ?? new Date().toISOString();
}

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

export function parseScanUpdate(msg: WsMessage): ActivityEvent | null {
  const d = (msg.data ?? {}) as Data;
  const scanId = str(d.scan_id);
  const status = str(d.status);
  const target = str(d.target);
  const ts = timestampOf(msg);
  const label = target || (scanId ? `Scan ${scanId.slice(0, 8)}` : "Scan");
  const base = { timestamp: ts, href: "/scans" };

  if (status === "queued") {
    // Accepted, but every worker is busy.
    return {
      ...base,
      id: `scan-${scanId}-queued-${ts}`,
      kind: "scan_started",
      title: "Scan queued",
      detail: `${label} · waiting for a worker`,
    };
  }
  if (status === "running") {
    return {
      ...base,
      id: `scan-${scanId}-started-${ts}`,
      kind: "scan_started",
      title: "Scan started",
      detail: label,
    };
  }
  if (status === "completed") {
    const count = d.results_count;
    return {
      ...base,
      id: `scan-${scanId}-completed-${ts}`,
      kind: "scan_completed",
      title: "Scan completed",
      detail:
        typeof count === "number" && count > 0
          ? `${label} · ${plural(count, "host")}`
          : label,
    };
  }
  if (status === "failed" || status === "error") {
    const errMsg = d.error ? str(d.error) : "Unknown error";
    return {
      ...base,
      id: `scan-${scanId}-failed-${ts}`,
      kind: "scan_failed",
      title: "Scan failed",
      detail: `${target ? `${target}: ` : ""}${errMsg}`.slice(0, 80),
    };
  }
  return null;
}

export function parseDiscoveryUpdate(msg: WsMessage): ActivityEvent | null {
  const d = (msg.data ?? {}) as Data;
  const jobId = str(d.job_id);
  const status = str(d.status);
  const network = str(d.network);
  const ts = timestampOf(msg);
  const label = network || (jobId ? `Job ${jobId.slice(0, 8)}` : "Discovery");
  const base = { timestamp: ts, href: "/discovery" };

  if (status === "running") {
    return {
      ...base,
      id: `disc-${jobId}-started-${ts}`,
      kind: "discovery_started",
      title: "Discovery started",
      detail: label,
    };
  }
  if (status === "completed") {
    const newH = num(d.new_hosts);
    const goneH = num(d.gone_hosts);
    const changedH = num(d.changed_hosts);
    const changes = [
      newH > 0 ? `+${newH} new` : "",
      goneH > 0 ? `-${goneH} gone` : "",
      changedH > 0 ? `${changedH} changed` : "",
    ]
      .filter(Boolean)
      .join(", ");
    return {
      ...base,
      id: `disc-${jobId}-completed-${ts}`,
      kind: "discovery_completed",
      title: "Discovery completed",
      detail: `${network ? `${network} · ` : ""}${changes || "No changes recorded"}`,
    };
  }
  if (status === "failed") {
    const errMsg = d.error ? str(d.error) : "Unknown error";
    return {
      ...base,
      id: `disc-${jobId}-failed-${ts}`,
      kind: "discovery_failed",
      title: "Discovery failed",
      detail: `${network ? `${network}: ` : ""}${errMsg}`.slice(0, 80),
    };
  }
  return null;
}

export function parseHostStatusChange(msg: WsMessage): ActivityEvent | null {
  const d = (msg.data ?? {}) as Data;
  const ip = str(d.ip_address);
  const newStatus = str(d.new_status ?? d.status);
  // changed_at is the database time of the transition, the same in history
  // and live messages, so the two dedupe against each other.
  const ts = str(d.changed_at) || timestampOf(msg);

  if (!ip || !newStatus) return null;

  const title =
    newStatus === "up"
      ? "Host online"
      : newStatus === "down"
        ? "Host offline"
        : newStatus === "gone"
          ? "Host gone"
          : "Host status changed";

  return {
    id: `host-${ip}-${newStatus}-${ts}`,
    kind: "host_status_change",
    title,
    detail: ip,
    timestamp: ts,
    href: "/hosts",
  };
}

/** Converts any activity message (live or from GET /activity) to a feed event. */
export function parseActivityMessage(msg: WsMessage): ActivityEvent | null {
  switch (msg.type) {
    case "scan_update":
      return parseScanUpdate(msg);
    case "discovery_update":
      return parseDiscoveryUpdate(msg);
    case "host_status_change":
      return parseHostStatusChange(msg);
    default:
      return null;
  }
}

// ── Hook ──────────────────────────────────────────────────────────────────────

/**
 * Activity feed events, newest first: the recent history from GET /activity
 * followed by live WebSocket events as they arrive.
 */
export function useActivityFeed(): ActivityEvent[] {
  const [live, setLive] = useState<ActivityEvent[]>([]);
  const { manager } = useWs();
  const { data: history } = useRecentActivity();
  const queryClient = useQueryClient();
  // Track last-seen scan/discovery state to suppress duplicate progress ticks
  const lastScanStatus = useRef<Record<string, string>>({});
  const lastDiscStatus = useRef<Record<string, string>>({});

  useEffect(() => {
    if (!manager) return;

    // Scans whose state changed since the last refresh. Flushed once per
    // SCAN_REFRESH_DELAY_MS so a burst of transitions costs one refetch.
    const changedScans = new Set<string>();
    let refreshTimer: ReturnType<typeof setTimeout> | undefined;

    function refreshScans() {
      refreshTimer = undefined;
      // Recent Scans polls only every 30 s; refresh it, the scan list and
      // the activity chart, plus the detail and results of changed scans.
      for (const queryKey of [
        ["scans", "recent"],
        ["scans", "list"],
        ["scans", "activity"],
      ]) {
        void queryClient.invalidateQueries({ queryKey });
      }
      for (const scanId of changedScans) {
        void queryClient.invalidateQueries({
          queryKey: ["scans", "detail", scanId],
        });
        void queryClient.invalidateQueries({
          queryKey: ["scans", "results", scanId],
        });
      }
      changedScans.clear();
    }

    function scheduleScanRefresh(scanId: string) {
      if (scanId) changedScans.add(scanId);
      refreshTimer ??= setTimeout(refreshScans, SCAN_REFRESH_DELAY_MS);
    }

    function addEvent(ev: ActivityEvent | null) {
      if (!ev) return;
      setLive((prev) => {
        // Deduplicate by id
        if (prev.some((e) => e.id === ev.id)) return prev;
        return [ev, ...prev].slice(0, MAX_EVENTS);
      });
    }

    const unsubScan = manager.on("scan_update", (msg: WsMessage) => {
      const d = (msg.data ?? {}) as Data;
      const scanId = str(d.scan_id);
      const status = str(d.status);
      // Only fire on state transitions, not repeated progress ticks
      if (lastScanStatus.current[scanId] === status) return;
      lastScanStatus.current[scanId] = status;
      addEvent(parseScanUpdate(msg));
      scheduleScanRefresh(scanId);
    });

    const unsubDisc = manager.on("discovery_update", (msg: WsMessage) => {
      const d = (msg.data ?? {}) as Data;
      const jobId = str(d.job_id);
      const status = str(d.status);
      if (lastDiscStatus.current[jobId] === status) return;
      lastDiscStatus.current[jobId] = status;
      addEvent(parseDiscoveryUpdate(msg));
    });

    const unsubHost = manager.on("host_status_change", (msg: WsMessage) => {
      addEvent(parseHostStatusChange(msg));
    });

    return () => {
      if (refreshTimer !== undefined) clearTimeout(refreshTimer);
      unsubScan();
      unsubDisc();
      unsubHost();
    };
  }, [manager, queryClient]);

  return useMemo(() => {
    const past = (history ?? [])
      .map((m) => parseActivityMessage(m as WsMessage))
      .filter((e): e is ActivityEvent => e !== null);
    const seen = new Set(live.map((e) => e.id));
    const merged = [...live, ...past.filter((e) => !seen.has(e.id))];
    merged.sort((a, b) => Date.parse(b.timestamp) - Date.parse(a.timestamp));
    return merged.slice(0, MAX_EVENTS);
  }, [live, history]);
}
