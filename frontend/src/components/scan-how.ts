// Shared state and helpers for choosing *how* a scan runs: Smart, a profile
// with optional overrides, or custom settings. Used by RunScanModal and
// ScanNetworkModal; the matching fields live in scan-how-fields.tsx.
import { useState } from "react";
import { useProfiles } from "../api/hooks/use-profiles";
import { validatePortSpec } from "../lib/utils";
import type { components } from "../api/types";
import type {
  BatchResult,
  SuggestionSummary,
} from "../api/hooks/use-smart-scan";

export type Profile = components["schemas"]["handlers.ProfileResponse"];

export type ScanHow = "smart" | "profile" | "custom";

export type ScanType =
  | "connect"
  | "syn"
  | "ack"
  | "udp"
  | "aggressive"
  | "comprehensive";

export const SCAN_TYPES: { value: ScanType; label: string; short: string }[] = [
  { value: "connect", label: "Connect (-sT)", short: "TCP connect" },
  { value: "syn", label: "SYN stealth (-sS)", short: "SYN stealth" },
  { value: "ack", label: "ACK (-sA)", short: "ACK" },
  { value: "udp", label: "UDP (-sU)", short: "UDP" },
  { value: "aggressive", label: "Aggressive (-sS -sV -A)", short: "Aggressive" },
  {
    value: "comprehensive",
    label: "Comprehensive (-sS -sV --script=default)",
    short: "Comprehensive",
  },
];

const TIMING_LEVELS: Record<string, string> = {
  paranoid: "T0",
  sneaky: "T1",
  polite: "T2",
  normal: "T3",
  aggressive: "T4",
  insane: "T5",
};

const MAX_SUMMARY_PORTS_LENGTH = 40;
export const LARGE_SCAN_PORTS = 1000;

/** The scan settings sent to POST /scans or POST /networks/{id}/scan. */
export interface ScanSettings {
  profile_id?: string;
  scan_type?: ScanType;
  ports?: string;
  os_detection?: boolean;
}

export function scanTypeShortLabel(type: string | undefined): string {
  return SCAN_TYPES.find((t) => t.value === type)?.short ?? type ?? "TCP connect";
}

function abbreviatePorts(ports: string): string {
  return ports.length > MAX_SUMMARY_PORTS_LENGTH
    ? ports.slice(0, MAX_SUMMARY_PORTS_LENGTH) + "…"
    : ports;
}

/** The OS detection a profile applies when the request doesn't set it. */
export function profileOSDetection(profile: Profile | null): boolean {
  return profile?.os_detection ?? false;
}

export interface ProfileChoice {
  profile: Profile | null;
  /** "" keeps the profile's scan type. */
  scanMode: ScanType | "";
  /** "" keeps the profile's ports. */
  portsOverride: string;
  /** null keeps the profile's OS detection. */
  osOverride: boolean | null;
}

/**
 * One line describing what a profile scan will do, e.g.
 * `SYN stealth · ports from "Quick scan" (22,80,443) · timing T4 · OS detection`.
 */
export function profileSummary(c: ProfileChoice): string {
  if (!c.profile) return "";
  const parts = [scanTypeShortLabel(c.scanMode || c.profile.scan_type)];
  const override = c.portsOverride.trim();
  if (override) {
    parts.push("ports " + abbreviatePorts(override));
  } else if (c.profile.ports) {
    parts.push(
      `ports from "${c.profile.name ?? c.profile.id}" (${abbreviatePorts(c.profile.ports)})`,
    );
  } else {
    parts.push("nmap top 1000 ports");
  }
  const timing = TIMING_LEVELS[c.profile.timing?.template ?? ""];
  if (timing) parts.push("timing " + timing);
  if (c.osOverride ?? profileOSDetection(c.profile)) parts.push("OS detection");
  return parts.join(" · ");
}

/** Profile settings to send: the profile plus only the changed fields. */
export function profileSettings(c: ProfileChoice): ScanSettings {
  const settings: ScanSettings = { profile_id: c.profile?.id };
  if (c.scanMode) settings.scan_type = c.scanMode;
  if (c.portsOverride.trim()) settings.ports = c.portsOverride.trim();
  if (c.osOverride !== null && c.osOverride !== profileOSDetection(c.profile)) {
    settings.os_detection = c.osOverride;
  }
  return settings;
}

export function customSummary(
  scanType: ScanType,
  ports: string,
  osDetection: boolean,
): string {
  const parts = [scanTypeShortLabel(scanType)];
  parts.push(ports.trim() ? "ports " + abbreviatePorts(ports.trim()) : "no ports yet");
  if (osDetection) parts.push("OS detection");
  return parts.join(" · ");
}

// Stop at the warning threshold even for a full range. Overlapping ranges
// count once within a protocol, and a prefix applies until the next prefix.
export function hasManyPorts(spec: string, bothProtocols = false): boolean {
  // A stored profile may hold empty entries; the server drops them and runs it.
  const tokens = spec
    .toUpperCase()
    .split(",")
    .map((t) => t.trim())
    .filter(Boolean);
  if (validatePortSpec(tokens.join(","))) return false;
  const ports = new Set<string>();
  let protocols = bothProtocols ? "TU" : "T";
  for (const part of tokens) {
    if (part[1] === ":") protocols = part[0];
    const range = part.replace(/^[TU]:/, "");
    if (range === "-" || range === "*") return true;
    const [first, last = first] = range.split("-").map(Number);
    for (let port = first; port <= last; port++) {
      for (const protocol of protocols) ports.add(protocol + port);
      if (ports.size >= LARGE_SCAN_PORTS) return true;
    }
  }
  return false;
}

const IPV4_OR_CIDR = /^(\d{1,3}\.){3}\d{1,3}(\/\d{1,2})?$/;
const IPV6_OR_CIDR = /^[0-9a-fA-F:]*:[0-9a-fA-F:.]*(\/\d{1,3})?$/;

/** Whether s looks like an IP address or CIDR range (not a hostname). */
export function isIPOrCIDR(s: string): boolean {
  return IPV4_OR_CIDR.test(s) || IPV6_OR_CIDR.test(s);
}

/**
 * Where a Smart scan would run: one CIDR or IP, or a reason it can't.
 * Smart scan plans each host from what the inventory already knows, so it
 * takes a single network or host, as POST /smart-scan/trigger-batch does.
 */
export type SmartScope = { cidr: string } | { problem: string };

export function smartScopeFor(targets: string[]): SmartScope {
  if (targets.length === 0) {
    return { problem: "Choose a network or enter one IP or CIDR range." };
  }
  if (targets.length > 1 || !isIPOrCIDR(targets[0])) {
    return {
      problem:
        "Smart scan works on one network or host at a time: enter a single IP or CIDR range, or use a profile.",
    };
  }
  return { cidr: targets[0] };
}

/**
 * The knowledge-gap groups Smart scan queues hosts for. gap is the value of the
 * smart_gap filter field that lists a group's hosts.
 */
export function smartSuggestionGroups(summary: SuggestionSummary) {
  return [
    { label: "No OS info", gap: "no_os_info", ...summary.no_os_info },
    { label: "No open ports", gap: "no_ports", ...summary.no_ports },
    { label: "No service banners", gap: "no_services", ...summary.no_services },
    { label: "Stale (>30 days)", gap: "stale", ...summary.stale },
  ];
}

/** Hosts Smart scan would queue, at most: groups can overlap. */
export function smartEligibleCount(summary: SuggestionSummary): number {
  return smartSuggestionGroups(summary).reduce((n, g) => n + (g.count ?? 0), 0);
}

/**
 * The toast text for a Smart scan batch: what it queued, which hosts it
 * skipped because a scan of theirs is already queued or running, which it
 * skipped as not up, ignored, excluded or because another host holds their
 * address, and how many it could not queue.
 */
export function smartBatchMessage(result: BatchResult): string {
  const plural = (n: number) => (n === 1 ? "" : "s");
  const queued = result.queued ?? 0;
  const inFlight = result.in_flight ?? 0;
  const excluded = result.excluded ?? 0;
  const vacated = result.vacated ?? 0;
  const unavailable = result.unavailable ?? 0;
  const failed = result.failed ?? 0;
  const parts = [];
  if (queued) parts.push(`Smart scan queued for ${queued} host${plural(queued)}.`);
  if (inFlight) {
    parts.push(
      `${inFlight} host${plural(inFlight)} already ${inFlight === 1 ? "has" : "have"} ` +
        "a scan queued or running.",
    );
  }
  if (failed) parts.push(`Could not queue a scan for ${failed} host${plural(failed)}.`);
  if (!queued && !inFlight && !excluded && !vacated && !unavailable && !failed) {
    parts.push("No hosts needed scanning.");
  }
  if (unavailable) {
    parts.push(`Skipped ${unavailable} host${plural(unavailable)} not up or ignored by scanning.`);
  }
  if (excluded) parts.push(`Skipped ${excluded} excluded host${plural(excluded)}.`);
  if (vacated) {
    parts.push(
      `Skipped ${vacated} host${plural(vacated)} whose address was taken over by another host.`,
    );
  }
  return parts.join(" ");
}

/**
 * Whether Smart scan can run for scope with the given preview. Returns a
 * reason when it can't; the panel shows the same reason.
 */
export function smartBlocker(
  scope: SmartScope,
  summary: SuggestionSummary | undefined,
): string | null {
  if ("problem" in scope) return scope.problem;
  if (!summary) return "Loading the Smart scan preview…";
  if ((summary.total_hosts ?? 0) === 0) {
    return (
      `No known hosts in ${scope.cidr} yet. Smart scan plans each host from what ` +
      "discovery and earlier scans found, so run discovery on it first, or use a profile."
    );
  }
  if (smartEligibleCount(summary) === 0) {
    return "Every known host here is already well covered. Nothing to queue.";
  }
  return null;
}

/**
 * State for the How section: the chosen option, the profile choice with its
 * overrides, and the custom settings.
 */
export function useScanHow(
  options: { defaultHow?: ScanHow; defaultCustomPorts?: string } = {},
) {
  const [how, setHow] = useState<ScanHow>(options.defaultHow ?? "profile");
  const [excludeSlow, setExcludeSlow] = useState(false);
  const [profileId, setProfileIdState] = useState("");
  const [scanMode, setScanMode] = useState<ScanType | "">("");
  const [portsOverride, setPortsOverride] = useState("");
  const [profileOS, setProfileOS] = useState<boolean | null>(null);
  const [customScanType, setCustomScanType] = useState<ScanType>("connect");
  const [customPorts, setCustomPorts] = useState(options.defaultCustomPorts ?? "");
  const [customOS, setCustomOS] = useState(false);

  const {
    data: profilesData,
    isLoading: profilesLoading,
    isError: profilesError,
  } = useProfiles({
    page: 1,
    page_size: 100,
  });
  const profiles = profilesData?.data ?? [];
  const selectedProfile = profiles.find((p) => p.id === profileId) ?? null;

  const choice: ProfileChoice = {
    profile: selectedProfile,
    scanMode,
    portsOverride,
    osOverride: profileOS,
  };

  function setProfileId(id: string) {
    setProfileIdState(id);
    // A new profile brings its own OS detection default.
    setProfileOS(null);
  }

  const osDetection =
    how === "profile" ? (profileOS ?? profileOSDetection(selectedProfile)) : customOS;

  function setOsDetection(value: boolean) {
    if (how === "profile") setProfileOS(value);
    else setCustomOS(value);
  }

  // A profile without explicit ports uses the default top 1,000 ports.
  const profilePorts = portsOverride.trim() || selectedProfile?.ports;
  const manyPorts =
    how === "custom"
      ? hasManyPorts(customPorts)
      : how === "profile" &&
        selectedProfile !== null &&
        (!profilePorts || hasManyPorts(
          profilePorts,
          selectedProfile.udp_scan && (scanMode || selectedProfile.scan_type) !== "udp",
        ));

  const summary =
    how === "profile"
      ? profileSummary(choice)
      : how === "custom"
        ? customSummary(customScanType, customPorts, customOS)
        : "";

  /** A message for the first invalid field, or null. Smart is checked by the caller. */
  function validate(): string | null {
    if (how === "profile") {
      if (!profileId) return "Please select a profile.";
      return portsOverride.trim() ? validatePortSpec(portsOverride.trim()) : null;
    }
    if (how === "custom") {
      if (!customPorts.trim()) {
        return "Ports are required. Enter a port number, range, or list (e.g. 22,80,443 or 1-1024).";
      }
      return validatePortSpec(customPorts.trim());
    }
    return null;
  }

  /** The settings to send for the profile and custom options. */
  function settings(): ScanSettings {
    if (how === "profile") return profileSettings(choice);
    return {
      scan_type: customScanType,
      ports: customPorts.trim(),
      ...(customOS ? { os_detection: true } : {}),
    };
  }

  return {
    how,
    setHow,
    manyPorts,
    excludeSlow,
    setExcludeSlow,
    profiles,
    profilesLoading,
    profilesError,
    profileId,
    setProfileId,
    selectedProfile,
    scanMode,
    setScanMode,
    portsOverride,
    setPortsOverride,
    customScanType,
    setCustomScanType,
    customPorts,
    setCustomPorts,
    osDetection,
    setOsDetection,
    summary,
    validate,
    settings,
  };
}

export type ScanHowState = ReturnType<typeof useScanHow>;

// Keep only the original host selections still present in the editable targets.
export function selectedOwners(targets: string[], owners?: Record<string, string>) {
  const entries = Object.entries(owners ?? {}).filter(([ip]) => targets.includes(ip));
  return entries.length ? Object.fromEntries(entries) : undefined;
}

export function hostOwner(ip?: string, id?: string) {
  return ip && id ? { [ip]: id } : undefined;
}
