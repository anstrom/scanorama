import type { HandlersScanResponse } from "../api/generated";

type Scan = HandlersScanResponse;

export type ScanOrigin = "manual" | "scheduled" | "smart" | "network" | "remote";

export const SCAN_ORIGIN_LABELS: Record<ScanOrigin, string> = {
  manual: "Manual",
  scheduled: "Scheduled",
  smart: "Smart scan",
  network: "Network",
  remote: "Remote",
};

/**
 * What started a scan. The API's `source` says api, auto (smart scan),
 * scheduled or remote (another machine ran it and sent its report); an api
 * scan linked to a network was started from that network. Scans from before
 * `source` was recorded count as manual.
 */
export function scanOrigin(scan: Pick<Scan, "source" | "network_id">): ScanOrigin {
  if (scan.source === "auto") return "smart";
  if (scan.source === "scheduled") return "scheduled";
  if (scan.source === "remote") return "remote";
  return scan.network_id ? "network" : "manual";
}

/** The result of a scan in a few words, or null when it has none yet. */
export function scanResultSummary(
  scan: Pick<Scan, "status" | "stopped" | "hosts_up" | "open_ports" | "error_message">,
): { text: string; tone: "default" | "danger" } | null {
  if (scan.stopped) {
    return { text: scan.error_message || "Stopped", tone: "default" };
  }
  if (scan.status === "failed") {
    return { text: scan.error_message || "Failed", tone: "danger" };
  }
  if (scan.status !== "completed") return null;
  const parts: string[] = [];
  if (scan.hosts_up != null) {
    parts.push(`${scan.hosts_up} ${scan.hosts_up === 1 ? "host" : "hosts"} up`);
  }
  if (scan.open_ports != null) {
    parts.push(`${scan.open_ports} open`);
  }
  return parts.length > 0 ? { text: parts.join(" · "), tone: "default" } : null;
}
