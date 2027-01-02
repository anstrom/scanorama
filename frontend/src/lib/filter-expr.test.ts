// @vitest-environment node
import { describe, it, expect } from "vitest";
import {
  hasGroupName,
  parseFilterParam,
  hostsFilter,
  pruneEmptyConditions,
  resolveGroupNames,
  serializeFilter,
  type FilterCondition,
  type FilterGroup,
} from "./filter-expr";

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

describe("serializeFilter", () => {
  const tagged = (value: string) =>
    ({ op: "AND", conditions: [{ field: "tags", cmp: "contains", value }] }) as const;

  it.each(["servers", "Büro", "サーバー", "rack 🖥️", "1–5", 'a "quoted" \\ value', "del\u007f"])(
    "round-trips %j",
    (value) => {
      const group = { op: "AND", conditions: [{ field: "tags", cmp: "contains", value }] };
      const encoded = serializeFilter(tagged(value) as never);
      expect(encoded).toMatch(/^[\w-]+$/);
      expect(parseFilterParam(encoded)).toEqual(group);
    },
  );

  it("does not escape Latin-1 characters, which would lengthen the link", () => {
    const plain = btoa(JSON.stringify(tagged("Büro"))).replace(/\//g, "_").replace(/=+$/, "");
    expect(serializeFilter(tagged("Büro") as never)).toBe(plain);
    expect(parseFilterParam(plain)).toEqual(tagged("Büro"));
  });
});

describe("parseFilterParam", () => {
  const enc = (v: unknown) => serializeFilter(v as never);
  const cond = { field: "status", cmp: "is", value: "up" };

  it("reads a well-formed group", () => {
    const group = { op: "OR", conditions: [cond, { op: "AND", conditions: [cond] }] };
    expect(parseFilterParam(enc(group))).toEqual(group);
  });

  it("drops extra keys from a saved link", () => {
    const encoded = enc({ op: "AND", extra: true, conditions: [{ ...cond, value2: "unused" }] });
    expect(parseFilterParam(encoded)).toEqual({ op: "AND", conditions: [cond] });
  });

  it.each([
    ["nothing", undefined],
    ["text that is not base64", "!!!"],
    ["a number", "NQ"],
    ["null conditions", enc({ op: "AND", conditions: null })],
    ["no conditions", enc({ op: "AND", conditions: [] })],
    ["an unknown operator", enc({ op: "XOR", conditions: [cond] })],
    ["a lone condition", enc(cond)],
    ["a condition without a value", enc({ op: "AND", conditions: [{ field: "status", cmp: "is" }] })],
    ["an unknown comparison", enc({ op: "AND", conditions: [{ ...cond, cmp: "drop" }] })],
    ["a non-object condition", enc({ op: "AND", conditions: [5] })],
    ["an array", enc([cond])],
    ["too many conditions", enc({ op: "AND", conditions: Array.from({ length: 21 }, () => cond) })],
    ["a long value", enc({ op: "AND", conditions: [{ ...cond, value: "x".repeat(300) }] })],
    [
      "too deep nesting",
      enc({
        op: "AND",
        conditions: [{ op: "AND", conditions: [{ op: "AND", conditions: [{ op: "AND", conditions: [{ op: "AND", conditions: [cond] }] }] }] }],
      }),
    ],
    [
      "a condition one level too deep",
      enc({
        op: "AND",
        conditions: [{ op: "AND", conditions: [{ op: "AND", conditions: [{ op: "AND", conditions: [cond] }] }] }],
      }),
    ],
    ["an oversized value", "A".repeat(9000)],
  ])("rejects %s", (_name, encoded) => {
    expect(parseFilterParam(encoded)).toBeNull();
  });
});

describe("host_id filters", () => {
  const ids = (n: number) =>
    Array.from({ length: n }, (_, i) => `00000000-0000-0000-0000-${String(i).padStart(12, "0")}`).join(",");
  const link = (field: string, value: string) => hostsFilter({ field, cmp: "is", value });

  it("takes up to 100 IDs, past the text limit of other fields", () => {
    expect(parseFilterParam(link("host_id", ids(100)))).not.toBeNull();
    expect(parseFilterParam(link("host_id", ids(101)))).toBeNull();
    expect(parseFilterParam(link("hostname", ids(100)))).toBeNull();
  });
});

describe("resolveGroupNames", () => {
  const id = "50000000-0000-4000-8000-000000000001";
  const groups = [{ id, name: "Servers" }];
  const group = (value: string): FilterCondition => ({ field: "group", cmp: "is", value });

  it("replaces a group's name with its ID, also in a sub-group", () => {
    const status: FilterCondition = { field: "status", cmp: "is", value: "Servers" };
    const saved: FilterGroup = {
      op: "AND",
      conditions: [status, group("Servers"), { op: "OR", conditions: [group("Servers")] }],
    };
    expect(hasGroupName(saved)).toBe(true);
    const resolved = resolveGroupNames(saved, groups);
    expect(resolved).toEqual({
      op: "AND",
      conditions: [status, group(id), { op: "OR", conditions: [group(id)] }],
    });
    expect(hasGroupName(resolved)).toBe(false);
  });

  it("keeps a name no group has, instead of dropping the condition", () => {
    const saved: FilterGroup = { op: "AND", conditions: [group("Gone"), group(id)] };
    expect(resolveGroupNames(saved, groups)).toBe(saved);
    expect(hasGroupName(saved)).toBe(true);
  });
});
