// Filter expression types for the advanced filter builder.
// These mirror the FilterExpr types accepted by the backend's ?filter= query param.

import { z } from "./zod";
import { generateId } from "./utils";
import { DEVICE_TYPES } from "./device-types";

// -- Core types ----------------------------------------------------------------

export type FilterCmp =
  | "is"
  | "is_not"
  | "contains"
  | "gt"
  | "lt"
  | "between";

export type FilterGroupOp = "AND" | "OR";

/** A leaf condition: field op value */
export interface FilterCondition {
  field: string;
  cmp: FilterCmp;
  value: string;
  value2?: string; // only for "between"
}

/** A group: AND/OR of sub-expressions */
export interface FilterGroup {
  op: FilterGroupOp;
  conditions: FilterExpr[];
}

export type FilterExpr = FilterCondition | FilterGroup;

export function isFilterGroup(expr: FilterExpr): expr is FilterGroup {
  return "op" in expr && "conditions" in expr;
}

// Browser presets and links can carry keys from older versions. Copy the
// parts of each node that the API uses before sending the filter back.
function cleanFilterGroup(group: FilterGroup): FilterGroup {
  return { op: group.op, conditions: group.conditions.map(cleanFilterExpr) };
}

function cleanFilterExpr(expr: FilterExpr): FilterExpr {
  if (isFilterGroup(expr)) return cleanFilterGroup(expr);
  const { field, cmp, value, value2 } = expr;
  return cmp === "between" && value2 !== undefined
    ? { field, cmp, value, value2 }
    : { field, cmp, value };
}

/**
 * Drops conditions still waiting for a value, and groups left with none, so a
 * half-filled draft can be applied: the API rejects an empty value with 400.
 * Returns null when nothing is left.
 */
export function pruneEmptyConditions(group: FilterGroup): FilterGroup | null {
  const conditions: FilterExpr[] = [];
  for (const c of group.conditions) {
    if (isFilterGroup(c)) {
      const sub = pruneEmptyConditions(c);
      if (sub) conditions.push(sub);
    } else if (c.value !== "" && !(c.cmp === "between" && !c.value2)) {
      conditions.push(c);
    }
  }
  return conditions.length > 0 ? { ...group, conditions } : null;
}

/** Whether a group condition holds a group's name; the API takes only its ID. */
function isGroupName(c: FilterCondition): boolean {
  return c.field === "group" && c.value !== "" && !z.string().uuid().safeParse(c.value).success;
}

/**
 * Replaces group names with group IDs. Filters saved before the builder sent
 * IDs (in a bookmark or a preset) hold names. A name no group has now is kept,
 * so the filter fails rather than match hosts it was not meant to. Returns the
 * same filter when there is nothing to replace.
 */
export function resolveGroupNames(
  filter: FilterGroup,
  groups: { id: string; name: string }[],
): FilterGroup {
  const conditions = filter.conditions.map((c) => {
    if (isFilterGroup(c)) return resolveGroupNames(c, groups);
    const id = isGroupName(c) && groups.find((g) => g.name === c.value)?.id;
    return id ? { ...c, value: id } : c;
  });
  const changed = conditions.some((c, i) => c !== filter.conditions[i]);
  return changed ? { ...filter, conditions } : filter;
}

/** Whether a filter holds a group name, which resolveGroupNames may replace. */
export function hasGroupName(filter: FilterGroup): boolean {
  return filter.conditions.some((c) => (isFilterGroup(c) ? hasGroupName(c) : isGroupName(c)));
}

export function isFilterCondition(expr: FilterExpr): expr is FilterCondition {
  return "field" in expr && "cmp" in expr;
}

// -- Field metadata -----------------------------------------------------------

export type FilterFieldType =
  | "enum"
  | "text"
  | "number"
  | "number_count"
  | "date"
  | "port"
  | "tag"
  | "group"
  | "age"
  | "network"
  | "hosts";

export interface FilterFieldMeta {
  field: string;
  label: string;
  type: FilterFieldType;
  values?: string[];
}

export const SMART_GAPS = [
  { gap: "no_os_info", label: "OS detection due" },
  { gap: "no_ports", label: "Needs port scan" },
  { gap: "no_services", label: "No service banners" },
  { gap: "stale", label: "Stale (>30 days)" },
] as const;

export const FILTER_FIELDS: FilterFieldMeta[] = [
  { field: "status", label: "Status", type: "enum", values: ["up", "down", "unknown", "gone"] },
  { field: "os_family", label: "OS Family", type: "text" },
  { field: "device_type", label: "Device Type", type: "enum", values: DEVICE_TYPES },
  {
    field: "missing",
    label: "Missing Data",
    type: "enum",
    values: ["name", "os", "device_type", "mac", "ports", "services"],
  },
  { field: "port_scan_age_days", label: "Port Scan Age (days)", type: "age" },
  { field: "smart_gap", label: "Smart Scan Gap", type: "enum", values: SMART_GAPS.map(({ gap }) => gap) },
  { field: "knowledge_score", label: "Knowledge Score", type: "number" },
  { field: "ip_address", label: "IP address", type: "text" },
  { field: "network", label: "Network (CIDR)", type: "network" },
  { field: "vendor", label: "Vendor", type: "text" },
  { field: "mac_address", label: "MAC address", type: "text" },
  { field: "notes", label: "Notes", type: "text" },
  { field: "service", label: "Service", type: "text" },
  { field: "hostname", label: "Hostname", type: "text" },
  { field: "response_time_ms", label: "Response Time (ms)", type: "number" },
  { field: "first_seen", label: "First Seen", type: "date" },
  { field: "last_seen", label: "Last Seen", type: "date" },
  { field: "open_port", label: "Open Port", type: "port" },
  { field: "scan_count", label: "Scan Count", type: "number_count" },
  { field: "tags", label: "Tags", type: "tag" },
  { field: "group", label: "Group", type: "group" },
  { field: "host_id", label: "Host IDs", type: "hosts" },
];

export function getFieldMeta(field: string): FilterFieldMeta | undefined {
  return FILTER_FIELDS.find((f) => f.field === field);
}

export function getOperatorsForType(type: FilterFieldType): FilterCmp[] {
  switch (type) {
    case "enum":   return ["is", "is_not"];
    case "text":   return ["is", "is_not", "contains"];
    case "number":
    case "number_count": return ["is", "is_not", "gt", "lt", "between"];
    case "date":   return ["gt", "lt", "between"];
    case "port":   return ["is", "is_not"];
    case "tag":    return ["contains", "is_not"];
    case "network":
    case "group":
    case "hosts":  return ["is", "is_not"];
    case "age":    return ["gt", "lt"];
  }
}

export const CMP_LABELS: Record<FilterCmp, string> = {
  is: "is",
  is_not: "is not",
  contains: "contains",
  gt: ">",
  lt: "<",
  between: "between",
};

export function defaultOperatorForType(type: FilterFieldType): FilterCmp {
  if (type === "date" || type === "age") return "gt";
  if (type === "tag") return "contains";
  return "is";
}

export function blankCondition(field: string): FilterCondition {
  const meta = getFieldMeta(field) ?? FILTER_FIELDS[0]!;
  return { field: meta.field, cmp: defaultOperatorForType(meta.type), value: "" };
}

// -- URL serialisation --------------------------------------------------------

export function serializeFilter(expr: FilterExpr | null): string | undefined {
  if (!expr) return undefined;
  try {
    // btoa takes only Latin-1, so write other characters as JSON escapes.
    const json = JSON.stringify(expr).replace(
      /[\u0100-\uffff]/g,
      (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`,
    );
    return btoa(json).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  } catch { return undefined; }
}

/** Encoded Hosts-page `?filter=` value matching hosts that meet every condition. */
export function hostsFilter(...conditions: FilterCondition[]): string | undefined {
  return serializeFilter({ op: "AND", conditions });
}

/** Encoded Hosts-page `?filter=` value matching hosts with `port` open (any protocol). */
export function openPortHostsFilter(port: number): string | undefined {
  return hostsFilter({ field: "open_port", cmp: "is", value: String(port) });
}

/**
 * Encoded Hosts-page `?filter=` value matching hosts with any of `ports` open
 * (the filter takes at most 20 conditions); undefined when there are none.
 */
export function openPortsHostsFilter(ports: number[]): string | undefined {
  if (ports.length === 0) return undefined;
  return serializeFilter({
    op: "OR",
    conditions: ports.map((p) => ({ field: "open_port", cmp: "is", value: String(p) })),
  });
}

const FILTER_CMPS: readonly string[] = ["is", "is_not", "contains", "gt", "lt", "between"];
/** The limits the API enforces, so a hostile link fails here rather than there. */
const MAX_FILTER_DEPTH = 3;
const MAX_FILTER_CONDITIONS = 20;
const MAX_FILTER_TEXT = 256;
/** A host_id value lists up to 100 comma-separated UUIDs. */
const MAX_HOST_IDS_TEXT = 3699;
const MAX_ENCODED_FILTER = 8192;

function isWellFormedExpr(expr: unknown, depth: number): boolean {
  if (typeof expr !== "object" || expr === null || Array.isArray(expr)) return false;
  if (depth > MAX_FILTER_DEPTH) return false; // conditions count too, as in the API
  const e = expr as Record<string, unknown>;
  if ("conditions" in e || "op" in e) {
    return (
      (e.op === "AND" || e.op === "OR") &&
      Array.isArray(e.conditions) &&
      e.conditions.length > 0 &&
      e.conditions.length <= MAX_FILTER_CONDITIONS &&
      e.conditions.every((c) => isWellFormedExpr(c, depth + 1))
    );
  }
  const max = e.field === "host_id" ? MAX_HOST_IDS_TEXT : MAX_FILTER_TEXT;
  const text = (v: unknown) => typeof v === "string" && v.length <= max;
  return (
    text(e.field) &&
    typeof e.cmp === "string" &&
    FILTER_CMPS.includes(e.cmp) &&
    text(e.value) &&
    (e.value2 === undefined || text(e.value2))
  );
}

/**
 * The group a `?filter=` value encodes, or null when it is missing, not
 * decodable or not a well-formed group (an AND/OR of conditions within the
 * API's size limits). Links are untrusted, so use this, not deserializeFilter,
 * for the URL.
 */
export function parseFilterParam(encoded: string | undefined): FilterGroup | null {
  if (!encoded || encoded.length > MAX_ENCODED_FILTER) return null;
  const expr = deserializeFilter(encoded);
  return expr && typeof expr === "object" && isFilterGroup(expr) && isWellFormedExpr(expr, 0)
    ? cleanFilterGroup(expr)
    : null;
}

export function deserializeFilter(encoded: string | undefined): FilterExpr | null {
  if (!encoded) return null;
  try {
    return JSON.parse(atob(encoded.replace(/-/g, "+").replace(/_/g, "/"))) as FilterExpr;
  } catch { return null; }
}

// -- localStorage presets -----------------------------------------------------

export interface FilterPreset {
  id: string;
  name: string;
  expr: FilterExpr;
  createdAt: string;
}

const PRESETS_KEY = "scanorama:filter-presets:hosts";

export function loadFilterPresets(): FilterPreset[] {
  try {
    const raw = localStorage.getItem(PRESETS_KEY);
    if (!raw) return [];
    return (JSON.parse(raw) as FilterPreset[]).map((preset) => ({
      ...preset,
      expr: cleanFilterExpr(preset.expr),
    }));
  } catch { return []; }
}

export function saveFilterPreset(name: string, expr: FilterExpr): FilterPreset {
  const preset: FilterPreset = { id: generateId(), name: name.trim(), expr, createdAt: new Date().toISOString() };
  const all = loadFilterPresets();
  all.unshift(preset);
  localStorage.setItem(PRESETS_KEY, JSON.stringify(all.slice(0, 20)));
  return preset;
}

export function deleteFilterPreset(id: string): void {
  localStorage.setItem(PRESETS_KEY, JSON.stringify(loadFilterPresets().filter((p) => p.id !== id)));
}
