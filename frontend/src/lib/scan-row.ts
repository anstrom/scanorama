import type { HandlersScanResponse } from "../api/generated";
import { jobStatus } from "./job-status";
import { formatTargets } from "./utils";

type Scan = HandlersScanResponse;

const STEP_LABELS: Record<string, string> = {
  port_expansion: "open ports",
  service_scan: "services",
  identity_enrichment: "name",
  device_identification: "device type",
  os_detection: "operating system",
  full_tcp: "all TCP ports",
  timing_sample: "timing",
  refresh: "refresh",
};

/** All steps of one Smart Scan; its id is not a scan's. */
export function isCombined(scan: Scan): boolean {
  return scan.smart_scan?.combined ?? false;
}

/** What a scan looked at: a device, a network, or what it was called. */
export function scanSubject(scan: Scan): { name: string; detail?: string } {
  const targets = formatTargets(scan.targets);
  const isIP = scan.host?.display_name_source === "ip";
  const name = (isIP ? undefined : scan.host?.display_name) || (scan.host ? undefined : scan.network_name);
  if (name) return { name, detail: targets };
  // An address without a device's name is a name of its own.
  const own = scan.smart_scan || scan.targets?.length === 1 ? undefined : scan.name;
  return own ? { name: own, detail: targets } : { name: targets };
}

/** What kind of scan it was, in plain words. */
export function scanKind(scan: Scan): string {
  if (scan.smart_scan) {
    const step = STEP_LABELS[scan.smart_scan.stage ?? ""];
    return step ? `Smart Scan, ${step}` : "Smart Scan";
  }
  if (scan.profile_name) return scan.profile_name;
  const ports = scan.ports ?? "";
  const udp = scan.scan_type === "udp";
  if (ports === "") return udp ? "Common UDP ports" : "Common ports";
  if (ports === "1-65535" || ports === "-") return udp ? "All UDP ports" : "All TCP ports";
  return `${/^\d+$/.test(ports) ? "Port" : "Ports"} ${ports.replaceAll(",", ", ")}`;
}

/** Who or what started a scan; empty when nothing is known. */
export function scanStarter(scan: Scan): string {
  const by = scan.started_by;
  switch (by?.kind) {
    case "user":
      return by.you ? "You" : (by.name ?? "");
    case "api_key":
      return by.name ? `API key ${by.name}` : "API key";
    case "schedule":
      return by.name || "Schedule";
    case "follow_up":
      return "Automatic follow-up";
    case "remote":
      return "Another scanner";
    default:
      return "";
  }
}

type Tone = "success" | "info" | "danger" | "muted";

/** A scan's status and, after it, what it found or how far it is. */
export function scanResult(scan: Scan): { status: string; tone: Tone; detail?: string } {
  switch (jobStatus(scan)) {
    case "completed":
      return { status: "Done", tone: "success", detail: found(scan) };
    case "running": {
      const { step, steps } = scan.smart_scan ?? {};
      return { status: "Running", tone: "info", detail: step && steps ? `step ${step} of ${steps}` : undefined };
    }
    case "pending":
      return { status: "Waiting", tone: "muted" };
    case "stopped":
      return { status: "Stopped", tone: "muted" };
    default:
      return { status: "Failed", tone: "danger", detail: scan.error_message };
  }
}

function plural(count: number, noun: string) {
  return `${count} ${noun}${count === 1 ? "" : "s"}`;
}

function found({ host, smart_scan: smart, hosts_up: up, open_ports: open }: Scan): string | undefined {
  if (!host && !smart && up != null) return plural(up, "host");
  if (up === 0) return "no answer";
  if (open) return plural(open, "open port");
  // A single step may not have asked for ports at all.
  return open === 0 && !smart?.stage ? "no open ports" : undefined;
}
