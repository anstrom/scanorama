import { describe, expect, it } from "vitest";
import type { FilterGroup } from "../../lib/filter-expr";
import {
  MISSING_DATA,
  SCORE_BANDS,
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
