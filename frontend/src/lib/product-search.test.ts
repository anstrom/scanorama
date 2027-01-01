import { expect, it } from "vitest";
import { searchProducts } from "./product-search";

const family = { id: "devialet-phantom", name: "Devialet Phantom", aliases: ["Phantom"] };
const models = Array.from({ length: 12 }, (_, i) => ({
  id: `devialet-phantom-${i}`, name: `Devialet Phantom ${i}`,
}));

it.each(["devialet-phantom", "DEVIALET Phantom", "Phantom"])(
  "ranks the exact family before the picker limit for %s", (term) => {
    const products = [...models, family];
    expect(searchProducts(products, term).slice(0, 8)).toEqual([family, ...models.slice(0, 7)]);
    expect(products.at(-1)).toBe(family);
  },
);

it("ignores punctuation in both directions and keeps the supplied sort within groups", () => {
  const os = { id: "avm-fritz-os", name: "FRITZ!OS" };
  const products = [{ id: "other", name: "Fritz OS tools" }, os, family];
  expect(searchProducts(products, "FritzOS")).toEqual([os, products[0]]);
  expect(searchProducts(products, "fritz.os")).toEqual([os, products[0]]);
  expect(searchProducts(products, "  ")).toEqual(products);
  expect(searchProducts(products, "!")).toEqual([]);
});

it("uses vendor, family and models as partial matches", () => {
  const entry = { ...family, models: ["HF 2"], vendor: "Example", family: "Audio", model: "R9" };
  for (const query of ["hf-2", "example", "audio", "r9"]) {
    expect(searchProducts([entry], query)).toEqual([entry]);
  }
});

it("matches names and queries without accents", () => {
  const speaker = { id: "speaker", name: "Haut-parleur connecté" };
  expect(searchProducts([speaker], "connecte")).toEqual([speaker]);
  expect(searchProducts([family], "Dévialet")).toEqual([family]);
});

it("places prefixes between exact matches and mid-word matches", () => {
  const prefix = { id: "speaker", name: "Phantom Classic" };
  expect(searchProducts([models[0], prefix, family], "Phantom")).toEqual([family, prefix, models[0]]);
});

it("finds words across the vendor and models", () => {
  const product = { id: "local-hifi", name: "Sample Hi-Fi", vendor: "Example Labs", models: ["HF 1", "HF 2"] };
  expect(searchProducts([family, product], "Example Labs HF 2")).toEqual([product]);
  expect(searchProducts([product], "Example Labs HF 3")).toEqual([]);
});

it("finds model codes as written", () => {
  const six = { id: "apple-iphone-6-plus", name: "iPhone 6 Plus", vendor: "Apple", model_codes: ["iPhone7,1"] };
  const seven = { id: "apple-iphone-7", name: "iPhone 7", vendor: "Apple", model_codes: ["iPhone9,1", "iPhone9,3"] };
  expect(searchProducts([seven, six], "iphone7,1")).toEqual([six]);
  expect(searchProducts([six, seven], "iPhone 7")).toEqual([seven]);
  expect(searchProducts([six, seven], "apple iPhone9,3")).toEqual([seven]);
  expect(searchProducts([six, seven], "iPhone9")).toEqual([seven]);
});
