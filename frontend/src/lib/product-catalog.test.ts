import { describe, expect, it } from "vitest";
import type { CatalogProduct } from "../api/hooks/use-catalog";
import { groupByMaker, searchCatalog, shorten, type Maker, type ProductNode } from "./product-catalog";

const entry = (id: string, vendor: string, fields: Partial<CatalogProduct> = {}): CatalogProduct => ({
  id, vendor, name: id, kind: "hardware", source: "bundled", aliases: [], models: [], lifecycle: { mapped: false }, ...fields,
});
const model = (id: string, vendor: string, parent: string, fields: Partial<CatalogProduct> = {}) =>
  entry(id, vendor, { parent, model: id, models: [id], ...fields });

const products = [
  entry("vacuums", "Acme", { name: "Acme Robot Vacuum", models: ["S7", "S8 Pro"] }),
  model("S7", "Acme", "vacuums", { model_codes: ["a51"] }),
  model("S8 Pro", "Acme", "vacuums", { model_codes: ["a70", "Unit14,2"] }),
  entry("acme-os", "Acme", { name: "Acme OS", kind: "os" }),
  entry("box", "Beta", { name: "Beta Box", aliases: ["Cube"] }),
  entry("local-hifi", "Example Labs", { name: "Sample Hi-Fi", source: "private", models: ["HF 1", "HF 2"] }),
];
const counts = { vacuums: 2, "S8 Pro": 1, "acme-os": 3, box: 4 };
const byMaker = { by: "maker", direction: "asc" } as const;
const all = groupByMaker(products, counts, byMaker);

/** An outline such as "Acme > Acme Robot Vacuum* > S7", with a star for an opened group. */
function outline(makers: Maker[]) {
  const walk = (node: ProductNode, path: string): string[] => {
    const here = `${path} > ${node.product.name}${node.found ? "*" : ""}`;
    return [here, ...node.children.flatMap((child) => walk(child, here))];
  };
  return makers.flatMap((m) => m.nodes.flatMap((node) => walk(node, m.name)));
}

describe("groupByMaker", () => {
  it("counts exact models and adds up hosts at every level", () => {
    expect(all.map((m) => [m.name, m.products, m.models, m.hosts, m.single, m.local])).toEqual([
      ["Acme", 4, 2, 6, false, false],
      ["Beta", 1, 0, 4, true, false],
      ["Example Labs", 1, 2, 0, false, true],
    ]);
    const family = all[0].nodes.find((n) => n.product.id === "vacuums")!;
    expect([family.models, family.hosts]).toEqual([2, 3]);
    expect(family.names).toEqual([]);
    expect(all[2].nodes[0].names).toEqual(["HF 1", "HF 2"]);
  });

  it("sorts makers and their products by name or hosts", () => {
    const makers = (by: "maker" | "hosts", direction: "asc" | "desc") =>
      groupByMaker(products, counts, { by, direction }).map((m) => m.name);
    expect(makers("maker", "desc")).toEqual(["Example Labs", "Beta", "Acme"]);
    expect(makers("hosts", "desc")).toEqual(["Acme", "Beta", "Example Labs"]);
    expect(makers("hosts", "asc")).toEqual(["Example Labs", "Beta", "Acme"]);
  });

  it("keeps every product once when makers differ in case or parents are unusable", () => {
    const odd = [
      entry("local-a", "ACME", { source: "private", parent: "local-b" }),
      entry("local-b", "acme", { source: "private", parent: "local-a" }),
      entry("local-c", "Acme ", { source: "private", parent: "local-a" }),
      entry("other", "Beta", { parent: "vacuums" }),
      entry("lost", "Beta", { parent: "missing" }),
      products[0],
    ];
    const makers = groupByMaker(odd, {}, byMaker);
    expect(makers.map((m) => [m.name, m.products])).toEqual([["Acme", 4], ["Beta", 2]]);
  });
});

describe("searchCatalog", () => {
  const search = (query: string) => searchCatalog(all, query, counts);

  it.each(["a70", "A70", "acme a70", "unit14,2", "S8 Pro"])("finds only the model for %s and opens its groups", (query) => {
    const makers = search(query);
    expect(outline(makers)).toEqual(["Acme > Acme Robot Vacuum*", "Acme > Acme Robot Vacuum* > S8 Pro"]);
    expect(makers[0].models).toBe(1);
  });

  it("shows everything of a maker without opening its families", () => {
    const makers = search("acme");
    expect(makers.map((m) => [m.name, m.products, m.hosts])).toEqual([["Acme", 4, 6]]);
    expect(outline(makers).join()).not.toContain("*");
  });

  it("keeps the models of a family that matches", () => {
    expect(outline(search("robot vacuum"))).toEqual([
      "Acme > Acme Robot Vacuum", "Acme > Acme Robot Vacuum > S7", "Acme > Acme Robot Vacuum > S8 Pro",
    ]);
  });

  it("finds aliases and listed models, and nothing for other text", () => {
    expect(outline(search("cube"))).toEqual(["Beta > Beta Box"]);
    expect(outline(search("HF 2"))).toEqual(["Example Labs > Sample Hi-Fi"]);
    expect(search("nothing")).toEqual([]);
    expect(search("  ")).toBe(all);
  });

  it("puts the best match first at every level", () => {
    const makers = groupByMaker([
      entry("f", "Acme", { name: "Family" }),
      model("m1", "Acme", "f", { name: "Big Phantom" }), model("m2", "Acme", "f", { name: "Phantom" }),
      entry("a", "Aardvark", { name: "Old Phantom" }),
    ], {}, byMaker);
    const found = searchCatalog(makers, "phantom", {});
    expect(found.map((m) => m.name)).toEqual(["Acme", "Aardvark"]);
    expect(found[0].nodes[0].children.map((n) => n.product.name)).toEqual(["Phantom", "Big Phantom"]);
  });
});

it("never hides an item with hosts or just one item", () => {
  const items = [0, 0, 0, 0, 2].map((hosts, i) => ({ i, hosts }));
  expect(shorten(items, 2).map((x) => x.i)).toEqual([0, 1, 4]);
  expect(shorten(items, 4)).toBe(items);
});

it("stays quick with a thousand products", () => {
  const many = Array.from({ length: 1000 }, (_, i) => i % 50
    ? model(`m${i}`, `Maker ${i % 40}`, `m${i - (i % 50)}`, { model_codes: [`c${i}`] })
    : entry(`m${i}`, `Maker ${i % 40}`));
  const started = performance.now();
  const makers = groupByMaker(many, {}, byMaker);
  expect(makers.reduce((sum, m) => sum + m.products, 0)).toBe(1000);
  expect(searchCatalog(makers, "c777", {})[0].products).toBeGreaterThan(0);
  expect(performance.now() - started).toBeLessThan(1000);
});
