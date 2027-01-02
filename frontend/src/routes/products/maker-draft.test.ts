import { describe, expect, it } from "vitest";
import type { EvidencerulesLocalModelTable, EvidencerulesProductEntry } from "../../api/generated";
import {
  buildPattern, describePattern, isMakerProduct, knownNames, makerDraft, makerProblems, makerRuleId, makerTable,
  parseModels, readPattern, serverProblem, type MakerDraft,
} from "./maker-draft";

const entry = (id: string, vendor: string, name: string, fields: object = {}, source = "bundled") => ({
  source, version: "1", product: { id, kind: "hardware", vendor, name, ...fields },
}) as EvidencerulesProductEntry;
const products = [
  entry("birch-hub", "Birch Labs", "Birch hub"),
  entry("birch-hub-2", "Birch Labs", "Birch hub 2", { model: "Birch hub 2" }),
  entry("birch-os", "Birch Labs", "Birch OS", { kind: "os" }),
  entry("local-cedar", "Cedar", "Cedar readers", {}, "private"),
];
const filled: MakerDraft = {
  maker: "Aster Works", family: "Aster readers", input: "network_name", example: "aster-r2b", code: "r2b",
  adapter: "", list: "r1; Aster R1\nr2b; Aster R2", source: "", license: "",
};
const problems = (patch: Partial<MakerDraft>, ownId?: string) => makerProblems({ ...filled, ...patch }, products, ownId);
const rows = (text: string) => parseModels(text).rows.map(({ line, code, model }) => [line, code, model]);

describe("the pasted list", () => {
  it.each([
    ["a tab", "r1\tAster R1, blue\nr2\tAster R2", [[1, "r1", "Aster R1, blue"], [2, "r2", "Aster R2"]]],
    ["a semicolon", "r1;Aster R1\nr2 ; Aster R2, blue", [[1, "r1", "Aster R1"], [2, "r2", "Aster R2, blue"]]],
    ["a comma", "r1,Aster R1\nr2, Aster R2", [[1, "r1", "Aster R1"], [2, "r2", "Aster R2"]]],
    ["spaces", "r1   Aster R1\nr2 Aster R2, blue", [[1, "r1", "Aster R1"], [2, "r2", "Aster R2, blue"]]],
    ["a comma or spaces", "r1, Aster R1\nr2 Aster R2", [[1, "r1", "Aster R1"], [2, "r2", "Aster R2"]]],
    ["spaces after codes with commas", "Mac14,2 MacBook Air\nr9 Other", [[1, "Mac14,2", "MacBook Air"], [2, "r9", "Other"]]],
    ["a tab after codes with commas", "Mac14,2\tMacBook Air", [[1, "Mac14,2", "MacBook Air"]]],
    ["a semicolon after codes with commas", "Mac14,2; MacBook Air", [[1, "Mac14,2", "MacBook Air"]]],
  ])("splits at %s", (_, text, want) => expect(rows(text)).toEqual(want));

  it("keeps the line numbers across blank lines and Windows line ends", () => {
    expect(rows("\r\nr1\tAster R1\r\n  \r\n\r\nr2\tAster R2\t\r\n")).toEqual([[2, "r1", "Aster R1"], [5, "r2", "Aster R2"]]);
  });

  it("uses one separator for the whole list, so that other lines stand out", () => {
    expect(rows("r1\tAster R1\nr2, Aster R2")).toEqual([[1, "r1", "Aster R1"], [2, "r2, Aster R2", ""]]);
    expect(rows("")).toEqual([]);
  });
});

describe("the pattern", () => {
  it.each([
    ["aster-r2b", "r2b", "^aster-(?P<code>[a-z0-9]+)$"],
    ["Mac14,2", "Mac14,2", "^(?P<code>[a-z0-9,]+)$"],
    ["a.b+(c)[d]-r_2-x-end$", "r_2-x", "^a\\.b\\+\\(c\\)\\[d\\]-(?P<code>[a-z0-9_-]+)-end\\$$"],
    ["R2-r2-unit", "r2", "^R2-(?P<code>[a-z0-9]+)-unit$"],
  ])("is built from %s and read back", (example, code, pattern) => {
    expect(buildPattern(example, code)).toBe(pattern);
    expect(readPattern(pattern, ["other.", code])).toEqual({ example, code });
  });

  it("finds the code without regard to case", () => {
    expect(buildPattern(" ASTER-R2B ", "r2b")).toBe("^ASTER-(?P<code>[a-z0-9]+)$");
    expect(buildPattern("aster", "r2")).toBeUndefined();
    expect(buildPattern("aster-", "-")).toBeUndefined();
  });

  it.each(["^aster-(?P<code>[a-z]+)$", "^(?:a|b)-(?P<code>[a-z0-9]+)$", "^aster\\-(?P<code>[a-z0-9]+)$", "^a.?(?P<code>[a-z0-9]+)$"])(
    "leaves %s to the pattern field", (pattern) => expect(readPattern(pattern, ["r2"])).toBeUndefined());

  it("says what matches", () => {
    expect(describePattern({ ...filled, example: "aster-r2-x", code: "r2" })).toBe(
      "Matches network names that start with “aster-”, followed by a code of letters and digits, and end with “-x”. Upper and lower case are the same.");
    expect(describePattern({ ...filled, input: "mdns.device", example: "Mac14,2", code: "Mac14,2" })).toMatch(
      /^Matches all reported models that have only letters, digits, and commas\. Set the network adapter maker/);
  });
});

describe("the rule ID", () => {
  it.each([
    ["Aster Works", "Readers", "local-aster-works-readers"],
    ["Aster", "Aster readers", "local-aster-readers"],
    ["Åster & Søn", "R/2", "local-aster-s-n-r-2"],
    ["星", "読取機", "local-maker"],
  ])("comes from %s and %s", (maker, family, want) => expect(makerRuleId(maker, family, [])).toBe(want));

  it("is unique and short enough", () => {
    expect(makerRuleId("Aster", "Readers", ["local-aster-readers", "local-aster-readers-2"])).toBe("local-aster-readers-3");
    const long = makerRuleId("a".repeat(120), "b", []);
    expect(long).toHaveLength(96);
    const next = makerRuleId("a".repeat(120), "b", [long]);
    expect(next).toHaveLength(96);
    expect(next).toMatch(/a-2$/);
  });

  it("finds the rule of a family or model", () => {
    const hash = "0123456789abcdef".repeat(2);
    expect(isMakerProduct("local-aster", "local-aster")).toBe(true);
    expect(isMakerProduct("local-aster", `local-aster-model-${hash}`)).toBe(true);
    expect(isMakerProduct("local-aster", `local-aster-model-b-model-${hash}`)).toBe(false);
    expect(isMakerProduct("local-aster", "local-aster-2")).toBe(false);
  });
});

describe("the saved table", () => {
  const table: EvidencerulesLocalModelTable = {
    vendor: "Aster Works", family: "Aster readers", input: "mdns.device", pattern: "^aster-(?P<code>[a-z0-9,]+)$",
    adapter_brand: "Aster Works", source: "https://example.com/list", license: "CC0",
    rows: [{ code: "R1", model: "Aster R1" }, { code: "r2,1", model: "Aster R2, blue" }],
  };
  it.each([
    ["a simple pattern", table],
    ["its own pattern", { ...table, pattern: "^(?:a|b)(?P<code>[a-z0-9,]+)$" }],
    ["a semicolon in a model", { ...table, rows: [{ code: "r1,1", model: "Aster; R1" }] }],
    ["only the required fields", { vendor: "A", family: "B", input: "network_name", pattern: table.pattern, rows: table.rows }],
  ] as [string, EvidencerulesLocalModelTable][])("keeps every field with %s", (_, saved) => {
    expect(makerTable(makerDraft(saved, products), products)).toEqual(saved);
  });

  it("uses the ID of a bundled family in both directions", () => {
    const { input, pattern, rows } = table;
    const saved = { input, pattern, rows, family_id: "birch-hub" };
    const draft = makerDraft(saved, products);
    expect(draft).toMatchObject({ maker: "Birch Labs", family: "Birch hub" });
    expect(makerTable(draft, products)).toEqual(saved);
    expect(makerTable({ ...filled, maker: "birch labs", family: " Birch HUB " }, products)).toMatchObject({ family_id: "birch-hub" });
  });

  it("offers known makers, and the bundled families of one", () => {
    expect(knownNames(products, "birch labs")).toEqual({ makers: ["Birch Labs", "Cedar"], families: ["Birch hub"] });
  });
});

describe("problems", () => {
  it("accepts a complete form", () => expect(problems({})).toEqual([]));

  it("asks for the required fields in their order", () => {
    expect(makerProblems(makerDraft(undefined, products), products).map((p) => p.field))
      .toEqual(["maker", "family", "example", "code", "list"]);
  });

  it.each([
    [{ maker: "a".repeat(121) }, "maker", /120/],
    [{ maker: "Birch Labs", family: "Birch hub 2" }, "family", /already has a product/],
    [{ maker: "Cedar", family: "Cedar Readers" }, "family", /already added/],
    [{ example: "aster-r2b.example.net" }, "example", /Enter only “aster-r2b”/],
    [{ code: "r9" }, "code", /isn't in the example/],
    [{ code: "-r2b" }, "code", /Start the code with a letter/],
    [{ pattern: "aster" }, "pattern", /Start the pattern/],
    [{ pattern: "" }, "pattern", /Enter a pattern/],
    [{ adapter: "a".repeat(121) }, "adapter", /120/],
    [{ source: "http://example.com" }, "source", /https/],
  ] as [Partial<MakerDraft>, string, RegExp][])("finds %o", (patch, field, message) => {
    expect(problems(patch)).toEqual([{ field, message: expect.stringMatching(message) }]);
  });

  it("lets a maker keep its own name", () => {
    expect(problems({ maker: "Cedar", family: "Cedar readers" }, "local-cedar")).toEqual([]);
  });

  it.each([
    ["r1; A\n\nR1; B", 3, /“R1” is already on line 1/],
    ["r1; A\nr2", 2, /Enter a model after the code, with a semicolon/],
    ["r1; A\n; B", 2, /Enter a code/],
    ["r1; A\nr2; B; C", 2, /two columns/],
    ["r1; A\nr 2; B", 2, /isn't a code/],
    ["r1; A\nr2-x; B", 2, /has a hyphen, but the code in your example doesn't/],
    [`r1; A\n${"r".repeat(65)}; B`, 2, /64/],
    [`r1; A\nr2; ${"B".repeat(121)}`, 2, /120/],
  ])("names the line in %j", (list, line, message) => {
    expect(problems({ list })).toEqual([{ field: "list", line, message: expect.stringMatching(message) }]);
  });

  it("leaves the fit of a code to the server when the pattern was written by hand", () => {
    expect(problems({ pattern: "^(?P<code>.+)$", list: "r2-x; B" })).toEqual([]);
  });

  it("stops at 500 rows", () => {
    const list = (n: number) => Array.from({ length: n }, (_, i) => `r${i}; M${i}`).join("\n");
    expect(problems({ list: list(500) })).toEqual([]);
    expect(problems({ list: list(501) })).toEqual([{ field: "list", message: "Use up to 500 lines. This list has 501." }]);
  });

  it("puts the server's answer at the line that the user sees", () => {
    const draft = { ...filled, list: "r1; A\n\n\nr2; B" };
    expect(serverProblem({ field: "model", row: 2, message: "this name conflicts" }, draft))
      .toEqual({ field: "list", line: 4, message: "This name conflicts." });
    expect(serverProblem({ field: "pattern", message: "no" }, draft)?.field).toBe("example");
    expect(serverProblem({ field: "pattern", message: "no" }, { ...draft, pattern: "x" })?.field).toBe("pattern");
    expect(serverProblem({ field: "adapter_brand", message: "no" }, draft)?.field).toBe("adapter");
    expect(serverProblem({ field: "model_table", message: "too big" }, draft)).toBeUndefined();
  });
});
