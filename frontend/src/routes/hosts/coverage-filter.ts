// The coverage panel's filters: conditions it adds to and removes from the
// advanced filter in the URL.

import type { components } from "../../api/types";
import { isFilterGroup, type FilterCondition, type FilterExpr, type FilterGroup } from "../../lib/filter-expr";

type Coverage = components["schemas"]["handlers.HostCoverageResponse"];

const missing = (value: string): FilterCondition => ({ field: "missing", cmp: "is", value });

export const MISSING_DATA = [
  { key: "name", label: "Name", condition: missing("name") },
  { key: "os", label: "OS family", condition: missing("os") },
  { key: "device_type", label: "Device type", condition: missing("device_type") },
  { key: "mac", label: "MAC address", condition: missing("mac") },
] as const satisfies readonly {
  key: keyof NonNullable<Coverage["missing"]>;
  label: string;
  condition: FilterCondition;
}[];

/** How old a port scan may be before the coverage view's preset selects it. */
export const PORT_SCAN_PRESET_DAYS = 7;

/** Gaps in what scans have found; count reads each one from the coverage response. */
export const SCAN_GAPS: readonly {
  label: string;
  name: string;
  condition: FilterCondition;
  count: (c: Coverage) => number | undefined;
}[] = [
  {
    label: "Never scanned",
    name: "Never port-scanned",
    condition: missing("ports"),
    count: (c) => c.missing?.ports,
  },
  {
    label: `Not in ${PORT_SCAN_PRESET_DAYS} days`,
    name: `Not port-scanned in ${PORT_SCAN_PRESET_DAYS} days`,
    condition: { field: "port_scan_age_days", cmp: "gt", value: String(PORT_SCAN_PRESET_DAYS) },
    count: (c) => c.not_port_scanned_7d,
  },
  {
    label: "Unknown services",
    name: "Unidentified services",
    condition: missing("services"),
    count: (c) => c.missing?.services,
  },
];

export type SmartStage = NonNullable<components["schemas"]["handlers.triggerFilteredRequest"]["stage"]>;

const MISSING_STAGES: Record<string, SmartStage> = {
  name: "identity_enrichment",
  os: "os_detection",
  device_type: "device_identification",
  ports: "refresh",
  services: "service_scan",
};

const SMART_GAP_STAGES: Record<string, SmartStage> = {
  no_os_info: "os_detection",
  no_ports: "port_expansion",
  no_services: "service_scan",
  stale: "refresh",
};

function stagesIn(expr: FilterExpr): (SmartStage | undefined)[] {
  if (isFilterGroup(expr)) return expr.conditions.flatMap(stagesIn);
  if (expr.field === "port_scan_age_days") return expr.cmp === "gt" ? ["refresh"] : [];
  if (expr.cmp !== "is") return [];
  if (expr.field === "missing") return [MISSING_STAGES[expr.value]];
  if (expr.field === "smart_gap") return [SMART_GAP_STAGES[expr.value]];
  return [];
}

/** The smart scan stage that fills the gap the filter selects hosts by, if it names one. */
export function gapStage(filter: FilterGroup | null): SmartStage | undefined {
  const stages = new Set((filter ? stagesIn(filter) : []).filter((s) => s !== undefined));
  return stages.size === 1 ? [...stages][0] : undefined;
}

/** The bands of the API's score distribution; scores are whole numbers. */
export const SCORE_BANDS = [
  { key: "0_25", label: "0–24", condition: { field: "knowledge_score", cmp: "lt", value: "25" } },
  { key: "25_50", label: "25–49", condition: { field: "knowledge_score", cmp: "between", value: "25", value2: "49" } },
  { key: "50_75", label: "50–74", condition: { field: "knowledge_score", cmp: "between", value: "50", value2: "74" } },
  { key: "75_100", label: "75–100", condition: { field: "knowledge_score", cmp: "gt", value: "74" } },
] as const satisfies readonly {
  key: keyof NonNullable<Coverage["knowledge_score"]>;
  label: string;
  condition: FilterCondition;
}[];

function sameCondition(expr: FilterExpr, c: FilterCondition): boolean {
  return (
    !isFilterGroup(expr) &&
    expr.field === c.field && expr.cmp === c.cmp && expr.value === c.value && expr.value2 === c.value2
  );
}

/** The conditions every host must meet: an OR of several is one of them. */
function requiredConditions(filter: FilterGroup | null): FilterExpr[] {
  if (!filter) return [];
  return filter.op === "AND" || filter.conditions.length === 1 ? filter.conditions : [filter];
}

function allOf(conditions: FilterExpr[]): FilterGroup | null {
  const [first] = conditions;
  if (!first) return null;
  // What is left of a filter that was wrapped to add a condition.
  if (conditions.length === 1 && isFilterGroup(first)) return first;
  return { op: "AND", conditions };
}

export function hasCondition(filter: FilterGroup | null, condition: FilterCondition): boolean {
  return requiredConditions(filter).some((c) => sameCondition(c, condition));
}

/** Removes the condition if the filter requires it, and otherwise adds it. */
export function toggleCondition(filter: FilterGroup | null, condition: FilterCondition): FilterGroup | null {
  const conditions = requiredConditions(filter);
  const others = conditions.filter((c) => !sameCondition(c, condition));
  return allOf(others.length < conditions.length ? others : [...conditions, condition]);
}

/** The filter without a score band. */
export function withoutScoreBand(filter: FilterGroup | null): FilterGroup | null {
  if (!SCORE_BANDS.some((b) => hasCondition(filter, b.condition))) return filter;
  return allOf(
    requiredConditions(filter).filter((c) => !SCORE_BANDS.some((b) => sameCondition(c, b.condition))),
  );
}

/** Selects a score band in place of any other, or clears it when selected. */
export function toggleScoreBand(filter: FilterGroup | null, band: FilterCondition): FilterGroup | null {
  const rest = withoutScoreBand(filter);
  return hasCondition(filter, band) ? rest : toggleCondition(rest, band);
}
