import { describe, expect, it } from "vitest";
import type { FilterGroup } from "../../lib/filter-expr";
import {
  MISSING_DATA,
  SCORE_BANDS,
  gapStage,
  hasCondition,
  toggleCondition,
  toggleScoreBand,
  withoutScoreBand,
} from "./coverage-filter";

const [name, os] = MISSING_DATA.map((m) => m.condition);
const [low, , , high] = SCORE_BANDS.map((b) => b.condition);
const up = { field: "status", cmp: "is", value: "up" } as const;
const down = { field: "status", cmp: "is", value: "down" } as const;

describe("toggleCondition", () => {
  it("adds and removes conditions", () => {
    const one = toggleCondition(null, name!);
    expect(one).toEqual({ op: "AND", conditions: [name] });
    const two = toggleCondition(one, os!);
    expect(two).toEqual({ op: "AND", conditions: [name, os] });
    expect(hasCondition(two, name!)).toBe(true);
    expect(toggleCondition(two, name!)).toEqual({ op: "AND", conditions: [os] });
    expect(toggleCondition(one, name!)).toBeNull();
  });

  it("narrows an OR filter as a whole and restores it", () => {
    const either: FilterGroup = { op: "OR", conditions: [up, down] };
    const narrowed = toggleCondition(either, name!);
    expect(narrowed).toEqual({ op: "AND", conditions: [either, name] });
    expect(toggleCondition(narrowed, name!)).toEqual(either);
  });

  it("does not take one side of an OR for a required condition", () => {
    expect(hasCondition({ op: "OR", conditions: [up, name!] }, name!)).toBe(false);
  });
});

describe("toggleScoreBand", () => {
  it("replaces the selected band and keeps the other conditions", () => {
    const filter: FilterGroup = { op: "AND", conditions: [up, low!] };
    expect(toggleScoreBand(filter, high!)).toEqual({ op: "AND", conditions: [up, high] });
    expect(toggleScoreBand(filter, low!)).toEqual({ op: "AND", conditions: [up] });
    expect(withoutScoreBand({ op: "AND", conditions: [low!] })).toBeNull();
  });
});

describe("gapStage", () => {
  const is = (field: string, value: string) => ({ field, cmp: "is", value }) as const;
  const and = (...conditions: FilterGroup["conditions"]): FilterGroup => ({ op: "AND", conditions });

  it.each([
    [is("missing", "name"), "identity_enrichment"],
    [is("missing", "os"), "os_detection"],
    [is("missing", "device_type"), "device_identification"],
    [is("missing", "ports"), "refresh"],
    [is("missing", "services"), "service_scan"],
    [{ field: "port_scan_age_days", cmp: "gt", value: "7" } as const, "refresh"],
    [is("smart_gap", "no_os_info"), "os_detection"],
    [is("smart_gap", "no_ports"), "port_expansion"],
    [is("smart_gap", "no_services"), "service_scan"],
    [is("smart_gap", "stale"), "refresh"],
  ])("fills %o with %s", (condition, stage) => {
    expect(gapStage(and(up, condition))).toBe(stage);
  });

  it("names no stage when the filter has no one gap to fill", () => {
    expect(gapStage(null)).toBeUndefined();
    expect(gapStage(and(up, is("missing", "mac")))).toBeUndefined();
    expect(gapStage(and({ field: "missing", cmp: "is_not", value: "os" }))).toBeUndefined();
    expect(gapStage(and({ field: "port_scan_age_days", cmp: "lt", value: "7" }))).toBeUndefined();
    expect(gapStage(and(is("missing", "os"), is("missing", "name")))).toBeUndefined();
  });

  it("finds the gap in a nested group", () => {
    expect(gapStage(and(up, and(is("missing", "os"))))).toBe("os_detection");
  });
});
