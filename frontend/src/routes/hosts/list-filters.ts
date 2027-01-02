// Filter options of the hosts list.

import type { OSFamilyCount } from "../../api/hooks/use-dashboard";
import { DEVICE_TYPES, DEVICE_TYPE_META, type DeviceType } from "../../lib/device-types";
import { OS_FAMILIES } from "../../lib/os-families";
import type { HostsSearch, HostStatus } from "./search";

// ── What each filter value is called ───────────────────────────────────────

export const STATUS_LABELS: Record<HostStatus, string> = {
  up: "Up", down: "Down", unknown: "Unknown", gone: "Gone",
};

export const SCANNING_LABELS: Record<NonNullable<HostsSearch["scanning"]>, string> = {
  active: "On", paused: "Paused",
};

export const CONFLICT_LABELS: Record<NonNullable<HostsSearch["conflicts"]>, string> = {
  pending: "Conflict", none: "No conflict",
};

export const TYPE_LABELS = Object.fromEntries(
  DEVICE_TYPES.map((type) => [type, DEVICE_TYPE_META[type].label]),
) as Record<DeviceType, string>;

// ── OS family filter options ───────────────────────────────────────────────

/** The os filter value for general hosts without an OS group. */
export const OS_UNKNOWN = "Unknown";

/** The normalized OS families, offered while the stats summary is unavailable. */
const OS_FAMILY_FALLBACK: readonly string[] = OS_FAMILIES;

/**
 * OS filter options: the families hosts actually have (largest first, as the
 * stats summary returns them), then Unknown. Without a summary (loading or
 * failed) every normalized family is offered. The current selection stays
 * listed even if no host has it any more.
 */
export function osFamilyOptions(
  counts: OSFamilyCount[] | undefined,
  selected: string,
): string[] {
  if (!counts) {
    const all = [...OS_FAMILY_FALLBACK];
    if (selected && selected !== OS_UNKNOWN && !all.includes(selected)) all.push(selected);
    return [...all, OS_UNKNOWN];
  }
  const families = counts
    .filter((c) => c.count > 0 && c.family && c.family !== OS_UNKNOWN)
    .map((c) => c.family);
  if (selected && selected !== OS_UNKNOWN && !families.includes(selected)) {
    families.push(selected);
  }
  return [...families, OS_UNKNOWN];
}

// ── Classification filter ─────────────────────────────────────────────────

/** Inferred types at or below this confidence count as low confidence. */
export const LOW_CONFIDENCE = 59;

/** The classification filter choices and the GET /hosts params each sends. */
export const CLASSIFICATION_FILTERS = {
  "": { label: "Any", params: {} },
  low: {
    label: `Low confidence (≤ ${LOW_CONFIDENCE}%)`,
    params: { max_confidence: LOW_CONFIDENCE },
  },
  inferred: { label: "Inferred", params: { device_type_source: "inferred" } },
  confirmed: { label: "Confirmed", params: { device_type_source: "confirmed" } },
  manual: { label: "Set manually", params: { device_type_source: "manual" } },
  unclassified: { label: "Not classified", params: { device_type_source: "unclassified" } },
} as const satisfies Record<
  string,
  {
    label: string;
    params: {
      max_confidence?: number;
      device_type_source?: "inferred" | "confirmed" | "manual" | "unclassified";
    };
  }
>;

export type ClassificationFilter = keyof typeof CLASSIFICATION_FILTERS;

export const CLASSIFICATION_LABELS = Object.fromEntries(
  Object.entries(CLASSIFICATION_FILTERS).filter(([value]) => value !== "").map(([value, f]) => [value, f.label]),
) as Record<Exclude<ClassificationFilter, "">, string>;
