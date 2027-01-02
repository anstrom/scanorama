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
