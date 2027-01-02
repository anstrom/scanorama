import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, useLocation } from "@tanstack/react-router";
import { beforeEach, expect, it, vi } from "vitest";
import type { CatalogProduct } from "../../api/hooks/use-catalog";
import type { IdentityRecognitionPath } from "../../api/generated";
import { renderWithRouter } from "../../test/utils";
import { markSignedIn, resetAuthForTests } from "../../lib/auth";
import { ProductsPage } from "../products";

const { catalog, detail, counts } = vi.hoisted(() => ({ catalog: vi.fn(), detail: vi.fn(), counts: vi.fn() }));
vi.mock("../../api/hooks/use-local-rules", () => ({ useLocalRules: () => ({}) }));
vi.mock("../../api/hooks/use-catalog", () => ({ useCatalog: catalog, useCatalogProduct: detail, useProductCounts: counts }));

const entry = (id: string, name: string, vendor: string, fields: Partial<CatalogProduct> = {}): CatalogProduct => ({
  id, name, vendor, kind: "hardware", source: "bundled", aliases: [], models: [], lifecycle: { mapped: false }, ...fields,
});
const models = Array.from({ length: 14 }, (_, i) => entry(`acme-s${i}`, `Acme S${i}`, "Acme", {
  parent: "acme", model: `S${i}`, models: [`S${i}`], model_codes: [`a${i + 60}`],
}));
const products = [
  entry("acme", "Acme Robot Vacuum", "Acme", { models: models.map((m) => m.model!) }), ...models,
  entry("acme-os", "Acme OS", "Acme", { kind: "os" }),
  entry("box", "Cube", "Beta"),
  entry("local-hifi", "Sample Hi-Fi", "Example Labs", { source: "private", host_filter: "~" + "c".repeat(64) }),
];

function setupDefaultMocks() {
  resetAuthForTests();
  markSignedIn();
  catalog.mockReturnValue({ data: { products } });
  counts.mockReturnValue({ data: { acme: 2, "acme-s13": 1, "acme-os": 3, box: 1 } });
  detail.mockImplementation((id) => {
    const product = products.find((p) => p.id === id);
    return { data: product && { product, recognition: [], rules: [], structured_rules: [] } };
  });
}
beforeEach(setupDefaultMocks);

function Location() {
  return <output>{useLocation({ select: (location) => location.searchStr })}</output>;
}

async function openCatalog(search: Record<string, unknown> = {}) {
  const user = userEvent.setup();
  const view = await renderWithRouter(<><ProductsPage /><Location />
    <Link to="/products" search={{ view: "all", ...search } as never}>Catalog link</Link>
  </>, { path: "/products" });
  await user.click(screen.getByText("Catalog link"));
  return { user, ...view };
}

const button = (name: string | RegExp) => screen.getByRole("button", { name });
const row = (name: string) => button(name).closest("tr")!;
const cells = (name: string) => within(row(name)).getAllByRole("cell").slice(1).map((c) => c.textContent);

it("opens a maker, a family and its models with totals that add up", async () => {
  const { user } = await openCatalog();
  expect(screen.getByText("3 makers, 18 products, 14 models")).toBeVisible();
  const maker = button("Acme");
  expect(maker).toHaveAttribute("aria-expanded", "false");
  expect(cells("Acme")).toEqual(["14", "6"]);
  expect(screen.queryByText("Acme OS")).toBeNull();
  maker.focus();
  await user.keyboard("{Enter}");
  expect(maker).toHaveAttribute("aria-expanded", "true");
  expect(cells("Acme Robot Vacuum")).toEqual(["14", "3"]);
  expect(row("Acme OS")).toHaveTextContent("OS");
  expect(cells("Acme OS")).toEqual(["", "3"]);
  await user.click(button("Models of Acme Robot Vacuum"));
  expect(screen.getByText("Exact model not known").closest("tr")).toHaveTextContent("2");
  expect(screen.getByRole("link", { name: "1 host with Acme S13" })).toHaveAttribute("href", "/hosts?product=acme-s13");
  await user.click(maker);
  expect(screen.queryByText("Acme OS")).toBeNull();
});

it("starts a long list short, keeps models with hosts and moves focus to the first new row", async () => {
  const { user } = await openCatalog();
  await user.click(button("Acme"));
  await user.click(button("Models of Acme Robot Vacuum"));
  expect(button("S9")).toBeVisible();
  expect(button("S13")).toBeVisible();
  expect(screen.queryByRole("button", { name: "S10" })).toBeNull();
  await user.click(button("Show 3 more of Acme Robot Vacuum"));
  expect(button("S10")).toHaveFocus();
  expect(screen.queryByText(/^Show \d+ more$/)).toBeNull();
});

it("shortens the list of makers", async () => {
  catalog.mockReturnValue({ data: { products: Array.from({ length: 40 }, (_, i) => entry(`p${i}`, `Maker ${i} thing`, `Maker ${i}`)) } });
  const { user } = await openCatalog();
  expect(screen.getAllByRole("row")).toHaveLength(27);
  await user.click(button("Show 15 more makers"));
  expect(screen.getAllByRole("row")).toHaveLength(41);
  expect(button("Maker 25 thing")).toHaveFocus();
});

it("finds a model by its code without putting the text in the URL", async () => {
  const { user } = await openCatalog();
  const search = screen.getByRole("searchbox");
  await user.type(search, "A65");
  expect(screen.getByText("1 maker, 2 products, 1 model")).toBeVisible();
  expect(button("S5")).toBeVisible();
  expect(button("Models of Acme Robot Vacuum")).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByRole("status").textContent).toBe("?view=all");
  await user.clear(search);
  expect(button("Acme")).toHaveAttribute("aria-expanded", "false");
  await user.type(search, "beta");
  expect(button("Cube")).toBeVisible();
  await user.type(search, "xyz");
  expect(screen.getByText("No entries match these filters.")).toBeVisible();
});

it("opens a product from its row and returns the focus", async () => {
  const { user } = await openCatalog();
  await user.click(button("Cube"));
  expect(screen.getByRole("dialog", { name: "Cube" })).toHaveTextContent("1 host on your network");
  expect(screen.getByRole("status")).toHaveTextContent("id=box");
  await user.keyboard("{Escape}");
  expect(button("Cube")).toHaveFocus();
});

it("marks added products and keeps them out of the URL", async () => {
  const { user } = await openCatalog();
  expect(row("Sample Hi-Fi")).toHaveTextContent("Example LabsSample Hi-Fiadded by you");
  expect(screen.getAllByText("added by you")).toHaveLength(1);
  await user.click(button("Sample Hi-Fi"));
  expect(within(screen.getByRole("dialog")).getByText("added by you")).toBeVisible();
  expect(screen.getByRole("status").textContent).toBe("?view=all");
});

it("keeps old links working and counts products where there are no models", async () => {
  const { user } = await openCatalog({ kind: "os", sort: "kind", order: "desc", page: 4, id: "acme-os" });
  expect(screen.getByRole("dialog", { name: "Acme OS" })).toBeVisible();
  await user.keyboard("{Escape}");
  expect(screen.getByRole("columnheader", { name: "Products" })).toBeVisible();
  expect(screen.getByText("1 maker, 1 product")).toBeVisible();
  expect(cells("Acme OS")).toEqual(["1", "3"]);
});

it("sorts makers by name and hosts through the URL", async () => {
  const { user } = await openCatalog();
  const first = () => screen.getAllByRole("row")[1];
  const maker = screen.getByRole("columnheader", { name: "Maker" });
  expect(maker).toHaveAttribute("aria-sort", "ascending");
  await user.click(maker);
  expect(first()).toHaveTextContent("Example Labs");
  await user.click(screen.getByRole("columnheader", { name: "Your hosts" }));
  expect(first()).toHaveTextContent("Acme");
  expect(screen.getByRole("status")).toHaveTextContent("sort=hosts");
});

it("says when the catalog is empty", async () => {
  catalog.mockReturnValue({ data: { products: [] } });
  await openCatalog();
  expect(screen.getByText("The product catalog is empty.")).toBeVisible();
});

it("shows a placeholder while loading", async () => {
  catalog.mockReturnValue({ isLoading: true });
  const { container } = await openCatalog();
  expect(screen.getByRole("columnheader", { name: "Maker" })).toBeVisible();
  expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
});

it("offers another try after an error", async () => {
  const refetch = vi.fn();
  catalog.mockReturnValue({ isError: true, refetch });
  const { user } = await openCatalog();
  await user.click(button("Retry catalog"));
  expect(refetch).toHaveBeenCalledOnce();
});

const pattern = "^acme-(?P<code>[a-z][0-9]+)$";
const table = { fallback: "acme", source: "https://github.com/example/acme-models/blob/main/list.py", license: "Apache-2.0" };
const maker = { field: "adapter_vendor", operator: "brand", values: ["Acme"] };
const codes = (operator: string, ...values: string[]) => ({ field: "model_code", operator, values });
const byName = (code: ReturnType<typeof codes>, example?: string): IdentityRecognitionPath => ({
  source: "name", suggestion_only: false, model_table: { ...table, example },
  conditions: [{ field: "network_name", operator: "regex", values: [pattern] }, code,
    { field: "device_type", operator: "exact", values: ["appliance"] }, maker],
});
const byReport = (code: ReturnType<typeof codes>, example?: string): IdentityRecognitionPath => ({
  source: "reported_model", signal: "mdns.device", suggestion_only: false,
  model_table: { ...table, source: "https://www.example.com/models", license: "MIT License", example },
  conditions: [{ field: "model", operator: "regex", values: [pattern] }, code, maker],
});

async function panel(id: string, recognition: IdentityRecognitionPath[]) {
  detail.mockReturnValue({ data: { product: products.find((p) => p.id === id), recognition, rules: [], structured_rules: [] } });
  await openCatalog({ id });
  const dialog = screen.getByRole("dialog");
  expect(dialog).not.toHaveTextContent("?P<code>");
  return dialog;
}

it("explains a model that a code table names", async () => {
  const dialog = await panel("acme-s1", [byName(codes("exact", "a61", "a99"), "acme-a61")]);
  expect(dialog).toHaveTextContent("The network name has the format that Acme uses, with the model code a61 or a99, " +
    "the device type is Appliance, and the network adapter is made by Acme.");
  expect(dialog).toHaveTextContent("With an unknown code, the host shows as “Acme Robot Vacuum”.");
  expect(within(dialog).getByText("Example name").parentElement).toHaveTextContent("acme-a61");
  expect(within(dialog).getByRole("link", { name: "acme-models" })).toHaveAttribute("href", table.source);
  expect(dialog).toHaveTextContent("acme-models, Apache-2.0 license");
  expect(dialog).not.toHaveTextContent("cannot recognize");
});

it("explains a family, and cites each of several lists once", async () => {
  const dialog = await panel("acme", [byName(codes("unmapped", "a61")), byName(codes("exact", "a98")), byReport(codes("unmapped", "Unit14,2"))]);
  expect(dialog).toHaveTextContent("2 hosts on your network without an exact model");
  expect(dialog).toHaveTextContent("with a model code that is not in the list, the device type is Appliance");
  expect(dialog).toHaveTextContent("The host shows as “Acme Robot Vacuum”.");
  expect(dialog).toHaveTextContent("Scanorama suggests “Acme Robot Vacuum”.");
  expect(within(dialog).queryByText("Example name")).toBeNull();
  expect(within(dialog).getAllByRole("link", { name: "acme-models" })).toHaveLength(1);
  expect(dialog).toHaveTextContent("example.com, MIT License");
  expect(dialog).not.toHaveTextContent("MIT License license");
});

it("explains a code that the device reports, as written", async () => {
  const dialog = await panel("acme-s1", [byReport(codes("exact", "Unit14,2"), "acme-Unit14,2")]);
  expect(dialog).toHaveTextContent("The model that the device reports over mDNS has the format that Acme uses, " +
    "with the model code Unit14,2, and the network adapter is made by Acme.");
  expect(dialog).toHaveTextContent("With an unknown code, Scanorama only suggests “Acme Robot Vacuum”.");
  expect(dialog).toHaveTextContent("Example of a reported modelacme-Unit14,2");
});

it("keeps the text of other rules", async () => {
  const dialog = await panel("box", [{ source: "evidence", suggestion_only: true,
    conditions: [{ field: "http_title", operator: "exact", values: ["Cube"] }] }]);
  expect(dialog).toHaveTextContent("Web page title is Cube");
  expect(dialog).not.toHaveTextContent("Where the model list comes from");
});

it.each(["exact", "unmapped"])("explains optional adapter makers for %s reported codes", async (operator) => {
  const mapped = operator === "exact";
  const path = byReport(codes(operator, "Mac14,2"), mapped ? "Mac14,2" : undefined);
  const knownMaker = { field: "adapter_vendor", operator: "if_known_brand", values: ["Apple", "Apple, Inc.", "Apple Inc."] };
  path.conditions = [path.conditions[0], path.conditions[1], knownMaker];
  path.model_table = { ...path.model_table!, fallback: "apple-mac" };
  const family = entry("apple-mac", "Apple Mac", "Apple");
  const mac = entry("apple-macbook-air-m2-2022", "MacBook Air (M2, 2022)", "Apple", { parent: family.id });
  catalog.mockReturnValue({ data: { products: [family, mac] } });
  const product = mapped ? mac : family;
  detail.mockReturnValue({ data: { product, recognition: [path], rules: [], structured_rules: [] } });
  await openCatalog({ id: product.id });
  const dialog = screen.getByRole("dialog", { name: product.name });
  expect(dialog).toHaveTextContent("If the adapter maker is known, it must be Apple. A private MAC address is fine.");
  expect(dialog).toHaveTextContent(mapped
    ? "With an unknown code, the host list shows “Apple Mac”."
    : "The host list shows “Apple Mac”.");
  expect(dialog).not.toHaveTextContent("Apple, Inc.");
  if (mapped) expect(dialog).toHaveTextContent("Example of a reported modelMac14,2");
});

it("searches and shows more models in an Apple-sized group without changing its totals", async () => {
  const family = entry("apple-mac", "Apple Mac", "Apple");
  const air = entry("apple-macbook-air-m2-2022", "MacBook Air (M2, 2022)", "Apple", {
    parent: family.id, model: "MacBook Air (M2, 2022)", model_codes: ["Mac14,2"],
  });
  const others = Array.from({ length: 244 }, (_, index) => {
    const name = `Mac model ${244 - index}`;
    return entry(`example-model-${index}`, name, "Apple", { parent: family.id, model: name });
  });
  catalog.mockReturnValue({ data: { products: [family, ...others, air] } });
  counts.mockReturnValue({ data: { [family.id]: 1, [air.id]: 2 } });

  const { user } = await openCatalog();
  const search = screen.getByRole("searchbox");
  for (const code of ["Mac14,2", "mac14,2"]) {
    await user.type(search, code);
    expect(screen.getByText("1 maker, 2 products, 1 model")).toBeVisible();
    expect(button(air.name)).toBeVisible();
    await user.clear(search);
  }

  expect(cells("Apple")).toEqual(["245", "3"]);
  await user.click(button("Apple"));
  expect(cells("Apple Mac")).toEqual(["245", "3"]);
  await user.click(button("Models of Apple Mac"));
  expect(button(air.name)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Mac model 244" })).toBeNull();
  await user.click(button(/Show \d+ more of Apple Mac/));

  const visibleNames = Array.from(screen.getByRole("table").querySelectorAll("tbody tr[data-row] button"))
    .map((item) => item.textContent);
  expect(visibleNames.filter((name) => name?.startsWith("Mac model "))).toHaveLength(244);
  expect(visibleNames.indexOf("Mac model 2")).toBeLessThan(visibleNames.indexOf("Mac model 10"));
  expect(cells("Apple Mac")).toEqual(["245", "3"]);
});

it.each([
  { adapter: undefined, license: undefined },
  { adapter: maker, license: "Example license" },
])("finds local model codes and explains their table without exposing them in the URL", async ({ adapter, license }) => {
  const family = entry("local-readers", "Readers", "Example Labs", { source: "private" });
  const model = entry("local-reader-r2", "Reader R2", "Example Labs", {
    source: "private", parent: family.id, model: "R2", model_codes: ["private-code"],
  });
  catalog.mockReturnValue({ data: { products: [family, model] } });
  detail.mockReturnValue({ data: { product: model, rules: [], structured_rules: [], recognition: [{
    source: "local_rule", suggestion_only: true, model_table: { fallback: family.id, license },
    conditions: [codes("exact", "private-code"), ...(adapter ? [adapter] : [])],
  }] } });
  const { user } = await openCatalog();
  await user.type(screen.getByRole("searchbox"), "private-code");
  await user.click(button("Reader R2"));
  const dialog = screen.getByRole("dialog");
  expect(dialog).toHaveTextContent("The network name matches the table's pattern, with the model code private-code");
  expect(dialog).toHaveTextContent("With an unknown code, Scanorama suggests “Readers”.");
  expect(dialog).not.toHaveTextContent("See Local rules");
  expect(dialog).toHaveTextContent("Scanorama suggests this model");
  if (adapter) {
    expect(dialog).toHaveTextContent("the network adapter is made by Acme");
    expect(dialog).toHaveTextContent("Example license");
    expect(within(dialog).queryByRole("link", { name: "Example license" })).toBeNull();
  } else {
    expect(dialog).not.toHaveTextContent("network adapter");
    expect(dialog).not.toHaveTextContent("Where the model list comes from");
  }
  expect(screen.getByRole("status").textContent).toBe("?view=all");
});
