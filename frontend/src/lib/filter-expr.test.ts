import { describe, it, expect } from "vitest";
import { pruneEmptyConditions } from "./filter-expr";

describe("pruneEmptyConditions", () => {
  it("keeps filled conditions and drops empty ones", () => {
    expect(
      pruneEmptyConditions({
        op: "AND",
        conditions: [
          { field: "status", cmp: "is", value: "up" },
          { field: "vendor", cmp: "contains", value: "" },
        ],
      }),
    ).toEqual({
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    });
  });

  it("drops a between condition without its second value", () => {
    expect(
      pruneEmptyConditions({
        op: "AND",
        conditions: [
          { field: "scan_count", cmp: "between", value: "1" },
          { field: "scan_count", cmp: "between", value: "1", value2: "5" },
        ],
      }),
    ).toEqual({
      op: "AND",
      conditions: [{ field: "scan_count", cmp: "between", value: "1", value2: "5" }],
    });
  });

  it("drops a nested group left with no conditions", () => {
    expect(
      pruneEmptyConditions({
        op: "AND",
        conditions: [
          { field: "status", cmp: "is", value: "up" },
          { op: "OR", conditions: [{ field: "vendor", cmp: "contains", value: "" }] },
        ],
      }),
    ).toEqual({
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    });
  });

  it("returns null when nothing is filled in", () => {
    expect(
      pruneEmptyConditions({
        op: "AND",
        conditions: [{ field: "status", cmp: "is", value: "" }],
      }),
    ).toBeNull();
  });
});
