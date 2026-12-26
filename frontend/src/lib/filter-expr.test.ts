import { describe, it, expect } from "vitest";
import { parseFilterParam, pruneEmptyConditions, serializeFilter } from "./filter-expr";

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
    ["an oversized value", "A".repeat(9000)],
  ])("rejects %s", (_name, encoded) => {
    expect(parseFilterParam(encoded)).toBeNull();
  });
});
