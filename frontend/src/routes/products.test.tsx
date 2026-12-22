import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, it, vi } from "vitest";
import { renderWithRouter } from "../test/utils";
import { ProductsPage } from "./products";
import { ProductMatch } from "./hosts/product-match";

const { catalog, host } = vi.hoisted(() => ({
  catalog: vi.fn(),
  host: vi.fn(),
}));
vi.mock("../api/hooks/use-products", () => ({
  useProducts: catalog,
  useHostProducts: host,
}));

const product = { id: "model-1", name: "Player", signals: ["http_title"] };
const platform = { id: "stack", name: "Stack", signals: ["http_server"] };
const empty = {
  product_id: "",
  ambiguous: false,
  candidates: [],
  platforms: [],
  platform_candidates: [],
};

function setupDefaultMocks() {
  catalog.mockReturnValue({
    data: {
      schema_version: 1,
      catalog_version: "abc123",
      products: [
        {
          ...product,
          kind: "product",
          manufacturer: "Acme",
          aliases: ["Stereo"],
          capabilities: ["http.title"],
        },
        {
          ...platform,
          kind: "platform",
          manufacturer: "",
          aliases: [],
          capabilities: [],
        },
        {
          ...platform,
          id: "generic",
          name: "Services",
          kind: "generic",
          manufacturer: "",
          aliases: [],
          capabilities: [],
        },
      ],
    },
  });
  host.mockReturnValue({ data: empty });
}
beforeEach(setupDefaultMocks);

it("distinguishes device type hints from entries with matching rules", async () => {
  const user = userEvent.setup();
  const { data } = catalog();
  catalog.mockReturnValue({
    data: {
      ...data,
      products: [
        ...data.products,
        {
          ...data.products[0],
          id: "hint",
          name: "Example",
          signals: [],
          capabilities: [],
        },
      ],
    },
  });
  await renderWithRouter(<ProductsPage />);
  expect(screen.getByText(/device type hints only/)).toBeVisible();
  expect(screen.getByText("No matching rules")).toBeVisible();
  expect(screen.getByText("Example")).toBeVisible();
  await user.click(
    screen.getByRole("checkbox", { name: "With matching rules" }),
  );
  expect(screen.queryByText("Example")).toBeNull();
  expect(screen.getByText("Player")).toBeVisible();
});

it("filters by name, ID, alias, manufacturer and kind", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<ProductsPage />);
  expect(screen.getByText(/3 of 3 entries · Schema 1/)).toBeVisible();
  expect(screen.getByText("abc123")).toBeVisible();
  expect(screen.getByText("http_title")).toBeVisible();
  expect(screen.getByText("http.title")).toBeVisible();
  const search = screen.getByRole("searchbox");
  for (const term of ["PLAYER", "model-1", "stereo", "acme"]) {
    await user.type(search, term);
    expect(screen.getByText("Player")).toBeVisible();
    expect(screen.getByText(/1 of 3/)).toBeVisible();
    await user.clear(search);
  }
  await user.selectOptions(screen.getByRole("combobox"), "generic");
  expect(screen.getByText("Services")).toBeVisible();
  expect(screen.queryByText("Player")).toBeNull();
  await user.type(search, "xyz");
  expect(screen.getByText(/No entries match/)).toBeVisible();
});

it("handles an empty catalog and unresolved product", async () => {
  catalog.mockReturnValue({
    data: { products: [], catalog_version: "abc", schema_version: 1 },
  });
  await renderWithRouter(
    <>
      <ProductsPage />
      <ProductMatch hostId="one" />
    </>,
  );
  expect(screen.getByText(/catalog is empty/)).toBeVisible();
  expect(screen.getByText("Product unresolved")).toBeVisible();
});

it("shows loading states", async () => {
  catalog.mockReturnValue({ isLoading: true });
  host.mockReturnValue({ isLoading: true });
  const { container } = await renderWithRouter(
    <>
      <ProductsPage />
      <ProductMatch hostId="one" />
    </>,
  );
  expect(container.querySelectorAll(".animate-pulse")).toHaveLength(2);
});

it("shows separate errors", async () => {
  catalog.mockReturnValue({ isError: true });
  host.mockReturnValue({ isError: true });
  await renderWithRouter(
    <>
      <ProductsPage />
      <ProductMatch hostId="one" />
    </>,
  );
  expect(screen.getByText(/Could not load the product catalog/)).toBeVisible();
  expect(screen.getByText(/Could not load product evidence/)).toBeVisible();
});

it("links the resolved product to the catalog", async () => {
  host.mockReturnValue({
    data: { ...empty, product_id: product.id, candidates: [product] },
  });
  await renderWithRouter(<ProductMatch hostId="one" />);
  expect(screen.getByRole("link", { name: "Player" })).toHaveAttribute(
    "href",
    "/products?id=model-1",
  );
  expect(screen.getByText("http_title")).toBeVisible();
  expect(screen.queryByText("Product unresolved")).toBeNull();
});

it("keeps competing products unresolved alongside platform evidence", async () => {
  host.mockReturnValue({
    data: {
      ...empty,
      ambiguous: true,
      candidates: [product, { ...product, id: "two", name: "Radio" }],
      platforms: [platform],
    },
  });
  await renderWithRouter(<ProductMatch hostId="one" />);
  for (const text of [
    "Product unresolved",
    "Competing candidates",
    "Player",
    "Radio",
    "Platform",
    "Stack",
    "http_server",
  ]) {
    expect(screen.getByText(text)).toBeVisible();
  }
});

it("offers the products on a matched platform while the product is unresolved", async () => {
  host.mockReturnValue({
    data: {
      ...empty,
      platforms: [platform],
      platform_candidates: [
        {
          id: "model-1",
          name: "Player",
          manufacturer: "Acme",
          platforms: ["stack"],
        },
        {
          id: "model-2",
          name: "Radio",
          manufacturer: "Beta",
          platforms: ["stack"],
        },
      ],
    },
  });
  await renderWithRouter(<ProductMatch hostId="one" />);
  expect(screen.getByText("Product unresolved")).toBeVisible();
  expect(screen.getByText("Products on this platform")).toBeVisible();
  expect(screen.getByRole("link", { name: "Player" })).toHaveAttribute(
    "href",
    "/products?id=model-1",
  );
  expect(screen.getByText("Acme")).toBeVisible();
  expect(screen.getByRole("link", { name: "Radio" })).toBeVisible();
});

it("shows no platform product list when nothing matched or a product resolved", async () => {
  await renderWithRouter(<ProductMatch hostId="one" />);
  expect(screen.queryByText("Products on this platform")).toBeNull();

  host.mockReturnValue({
    data: {
      ...empty,
      product_id: product.id,
      candidates: [product],
      platforms: [platform],
      platform_candidates: [
        {
          id: "model-2",
          name: "Radio",
          manufacturer: "Beta",
          platforms: ["stack"],
        },
      ],
    },
  });
  await renderWithRouter(<ProductMatch hostId="two" />);
  expect(screen.getByRole("link", { name: "Player" })).toBeVisible();
  expect(screen.queryByText("Products on this platform")).toBeNull();
});
