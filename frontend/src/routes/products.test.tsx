import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, useLocation } from "@tanstack/react-router";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithRouter } from "../test/utils";
import { ProductsPage } from "./products";
import { ProductMatch } from "./hosts/product-match";

const { catalog, host, setProduct, clearProduct, setHook, can } = vi.hoisted(
  () => ({
    catalog: vi.fn(),
    host: vi.fn(),
    setProduct: vi.fn(),
    clearProduct: vi.fn(),
    setHook: vi.fn(),
    can: vi.fn(),
  }),
);
vi.mock("../api/hooks/use-products", () => ({
  useProducts: catalog,
  useHostProducts: host,
  useSetHostProduct: setHook,
  useClearHostProduct: () => ({ mutateAsync: clearProduct, isPending: false }),
}));
vi.mock("../lib/permissions", () => ({ useCan: can }));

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
      diagnostics: [],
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
  setProduct.mockReset().mockResolvedValue({});
  clearProduct.mockReset().mockResolvedValue(undefined);
  setHook.mockReturnValue({ mutateAsync: setProduct, isPending: false });
  can.mockReturnValue(true);
}
beforeEach(setupDefaultMocks);

function CatalogLocation() {
  const search = useLocation({ select: (location) => location.searchStr });
  return <output>{search}</output>;
}

it("pages the catalog, resets on filters and keeps the view in the URL", async () => {
  const { data } = catalog();
  catalog.mockReturnValue({ data: {
    ...data,
    products: Array.from({ length: 51 }, (_, i) => ({
      ...data.products[0], id: `item-${i}`, name: `Player ${i}`,
    })),
  } });
  const user = userEvent.setup();
  await renderWithRouter(<><ProductsPage /><CatalogLocation /></>, { path: "/products" });
  expect(screen.getByText("Page 1 of 2")).toBeVisible();
  expect(screen.queryByText("Player 50")).toBeNull();
  await user.click(screen.getByLabelText("Next page"));
  expect(screen.getByText("Player 50")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("page=2");
  await user.selectOptions(screen.getByLabelText("Kind"), "product");
  expect(screen.getByText("Page 1 of 2")).toBeVisible();
  await user.click(screen.getByRole("checkbox"));
  await user.type(screen.getByRole("searchbox"), "item-50");
  expect(await screen.findByText(/q=item-50/)).toHaveTextContent("rules=true");
  expect(screen.getByRole("status")).toHaveTextContent("kind=product");
  expect(screen.getByRole("status")).not.toHaveTextContent("page=");
  expect(screen.queryByText("Player 0")).toBeNull();
});

it("restores filters and opens product details by row, keyboard and link", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<>
    <ProductsPage />
    <Link to="/products" search={{ q: "Stereo", kind: "product", rules: true }}>Filtered</Link>
    <Link to="/products" search={{ id: "stack" }}>Shared entry</Link>
    <CatalogLocation />
  </>, { path: "/products" });
  await user.click(screen.getByText("Filtered"));
  expect(screen.getByRole("searchbox")).toHaveValue("Stereo");
  expect(screen.getByLabelText("Kind")).toHaveValue("product");
  expect(screen.getByRole("checkbox")).toBeChecked();
  await user.click(screen.getByText("Acme"));
  expect(screen.getByRole("dialog", { name: "Player" })).toHaveTextContent("http.title");
  expect(screen.getByRole("status")).toHaveTextContent("id=model-1");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByRole("searchbox")).toHaveValue("Stereo");
  screen.getByRole("button", { name: "Player" }).focus();
  await user.keyboard("{Enter}");
  await user.click(screen.getByLabelText("Close product details"));
  await user.click(screen.getByText("Shared entry"));
  expect(screen.getByRole("dialog", { name: "Stack" })).toBeVisible();
});

it("explains a shared entry that is no longer in the catalog", async () => {
  await renderWithRouter(<>
    <ProductsPage />
    <Link to="/products" search={{ id: "retired" }}>Old entry</Link>
  </>, { path: "/products" });
  await userEvent.click(screen.getByText("Old entry"));
  expect(screen.getByRole("dialog")).toHaveTextContent("no longer in the catalog");
});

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
  await renderWithRouter(<ProductsPage />, { path: "/products" });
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
  await renderWithRouter(<ProductsPage />, { path: "/products" });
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

it("names rejected rules with their recovery, and leaves out notices", async () => {
  const { data } = catalog();
  catalog.mockReturnValue({
    data: {
      ...data,
      diagnostics: [
        { source: "private", message: "local-dsm replaces a built-in entry" },
        {
          source: "private",
          message: "local-old: unsupported schema_version",
          recovery: "Revise or disable this rule.",
        },
      ],
    },
  });
  await renderWithRouter(<ProductsPage />, { path: "/products" });
  const alert = screen.getByRole("alert");
  expect(alert).toHaveTextContent("The product catalog needs attention");
  expect(within(alert).getAllByRole("listitem")).toHaveLength(1);
  expect(alert).toHaveTextContent("local-old: unsupported schema_version");
  expect(alert).toHaveTextContent("Revise or disable this rule.");
  // The rules that do apply are still listed.
  expect(screen.getByText("Player")).toBeVisible();
});

it("shows no warning when every rule applies", async () => {
  await renderWithRouter(<ProductsPage />, { path: "/products" });
  expect(screen.queryByRole("alert")).toBeNull();
});

it("handles an empty catalog and unresolved product", async () => {
  catalog.mockReturnValue({
    data: {
      products: [],
      catalog_version: "abc",
      schema_version: 1,
      diagnostics: [],
    },
  });
  await renderWithRouter(
    <>
      <ProductsPage />
      <ProductMatch hostId="one" />
    </>,
    { path: "/products" },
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
    { path: "/products" },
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
    { path: "/products" },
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

describe("the user's answer about a host's product", () => {
  const radio = {
    id: "model-2",
    name: "Radio",
    manufacturer: "Beta",
    platforms: ["stack"],
  };
  const resolved = {
    ...empty,
    product_id: product.id,
    candidates: [product],
  };
  const onPlatform = {
    ...empty,
    platforms: [platform],
    platform_candidates: [radio],
  };
  const answered = {
    status: "confirmed",
    product_id: "model-2",
    product_name: "Radio",
    manufacturer: "Beta",
    reason: "label on the back",
  };
  const button = (name: string) => screen.getByRole("button", { name });
  const noButton = (name: string | RegExp) =>
    expect(screen.queryByRole("button", { name })).toBeNull();
  const sent = (status: string, productId?: string, reason?: string) => ({
    hostId: "one",
    answer: { status, product_id: productId, reason },
  });

  async function show(data: object) {
    host.mockReturnValue({ data });
    const user = userEvent.setup();
    await renderWithRouter(<ProductMatch hostId="one" />);
    return user;
  }

  it("confirms an automatically matched product in one click", async () => {
    const user = await show(resolved);
    expect(screen.queryByText("Which product is this?")).toBeNull();
    await user.click(button("Confirm Player"));
    expect(setProduct).toHaveBeenCalledWith(sent("confirmed", "model-1"));
  });

  it("can attach a model directly to an automatic match", async () => {
    const user = await show(resolved);
    await user.click(button("Choose model"));
    await user.type(screen.getByRole("textbox", { name: "Model" }), "Series 2");
    await user.click(button("Save model"));
    expect(setProduct).toHaveBeenCalledWith({
      hostId: "one",
      answer: { status: "confirmed", product_id: "model-1", model: "Series 2" },
    });
  });

  it("shows the saved model and retains the reason on edit", async () => {
    const user = await show({ ...empty, user_product: { ...answered, model: "Series 1" } });
    expect(screen.getByText("Model: Series 1")).toBeVisible();
    await user.click(button("Edit model"));
    const field = screen.getByRole("textbox", { name: "Model" });
    expect(field).toHaveValue("Series 1");
    await user.clear(field);
    await user.type(field, "Series 3");
    await user.click(button("Save model"));
    expect(setProduct).toHaveBeenCalledWith({
      hostId: "one",
      answer: { status: "confirmed", product_id: "model-2", model: "Series 3", reason: answered.reason },
    });
  });

  it("preserves a model when reconfirming the same product from the catalog", async () => {
    const user = await show({ ...empty, user_product: { ...answered, product_id: "model-1", model: "Series 1" } });
    await user.click(button("Change"));
    await user.type(screen.getByRole("searchbox"), "Player");
    await user.click(button("Confirm Player"));
    expect(setProduct).toHaveBeenCalledWith({
      hostId: "one",
      answer: { status: "confirmed", product_id: "model-1", model: "Series 1", reason: answered.reason },
    });
  });

  it("offers the other answers after rejecting a match", async () => {
    const user = await show(resolved);
    await user.click(button("Not this"));
    expect(screen.getByText("Which product is this?")).toBeVisible();
    await user.click(button("None of these"));
    expect(setProduct).toHaveBeenCalledWith(sent("none"));
  });

  it("closes the choices on cancel", async () => {
    const user = await show(resolved);
    await user.click(button("Not this"));
    await user.click(button("Cancel"));
    expect(screen.queryByText("Which product is this?")).toBeNull();
    expect(setProduct).not.toHaveBeenCalled();
  });

  it("confirms a platform candidate with a reason", async () => {
    const user = await show(onPlatform);
    await user.type(screen.getByLabelText("Reason (optional)"), "  seen it ");
    await user.click(button("Confirm Radio"));
    expect(setProduct).toHaveBeenCalledWith(
      sent("confirmed", "model-2", "seen it"),
    );
  });

  it("blocks every answer while the reason is over its limit", async () => {
    const user = await show({ ...onPlatform, candidates: [product] });
    const reason = screen.getByLabelText("Reason (optional)");
    const answers = ["Confirm Radio", "Confirm Player", "None of these", "Don't know"];
    fireEvent.change(reason, { target: { value: "界".repeat(501) } });
    expect(reason).toHaveValue("界".repeat(501));
    expect(screen.getByRole("alert")).toHaveTextContent("501 of 500 characters");
    for (const name of answers) expect(button(name)).toBeDisabled();

    fireEvent.change(reason, { target: { value: "😀".repeat(500) } });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await user.click(button("None of these"));
    expect(setProduct).toHaveBeenCalledWith(sent("none", undefined, "😀".repeat(500)));
  });

  it("confirms one of several competing candidates", async () => {
    const user = await show({
      ...empty,
      ambiguous: true,
      candidates: [product, { ...product, id: "two", name: "Tuner" }],
    });
    await user.click(button("Confirm Tuner"));
    expect(setProduct).toHaveBeenCalledWith(sent("confirmed", "two"));
  });

  it.each([
    ["None of these", "none"],
    ["Don't know", "unknown"],
  ])("records %s", async (name, status) => {
    const user = await show(empty);
    await user.click(button(name));
    expect(setProduct).toHaveBeenCalledWith(sent(status));
  });

  it("picks any product from the catalog", async () => {
    const user = await show(empty);
    const search = screen.getByRole("searchbox", {
      name: "Search the product catalog",
    });
    expect(screen.queryByRole("list", { name: "Catalog results" })).toBeNull();

    // Platforms and generic packs are not products.
    await user.type(search, "stack");
    expect(screen.getByText("No products match.")).toBeVisible();

    await user.clear(search);
    await user.type(search, "stereo");
    const results = screen.getByRole("list", { name: "Catalog results" });
    expect(within(results).getByText("Player")).toBeVisible();
    await user.click(button("Confirm Player"));
    expect(setProduct).toHaveBeenCalledWith(sent("confirmed", "model-1"));
  });

  it("lists a limited number of catalog hits", async () => {
    const { data } = catalog();
    catalog.mockReturnValue({
      data: {
        ...data,
        products: Array.from({ length: 11 }, (_, i) => ({
          ...data.products[0],
          id: `model-${i}`,
          name: `Model ${i}`,
        })),
      },
    });
    const user = await show(empty);
    await user.type(screen.getByRole("searchbox"), "model");
    expect(screen.getAllByRole("listitem")).toHaveLength(8);
    expect(screen.getByText(/3 more/)).toBeVisible();
  });

  it.each([
    [{ isLoading: true }, null],
    [{ isError: true }, "Could not load the product catalog."],
  ])("handles a catalog that is not available", async (result, message) => {
    catalog.mockReturnValue(result);
    const user = await show(empty);
    await user.type(screen.getByRole("searchbox"), "a");
    if (message) expect(screen.getByText(message)).toBeVisible();
    else expect(document.querySelector(".animate-pulse")).not.toBeNull();
    expect(button("None of these")).toBeEnabled();
  });

  it("shows a saved answer beside the unchanged match", async () => {
    await show({ ...resolved, user_product: answered });
    const answer = screen.getByRole("group", { name: "Your answer" });
    expect(within(answer).getByRole("link", { name: "Radio" })).toHaveAttribute(
      "href",
      "/products?id=model-2",
    );
    expect(within(answer).getByText("label on the back")).toBeVisible();
    expect(screen.getByRole("link", { name: "Player" })).toBeVisible();
    noButton(/^Confirm /);
    noButton("Not this");
  });

  it.each([
    [{ status: "none", product_id: "", product_name: "" }, "None of these"],
    [{ status: "unknown", product_id: "", product_name: "" }, "Unknown"],
    [
      { status: "confirmed", product_id: "gone", product_name: "" },
      "gone (not in the catalog)",
    ],
  ])("names the saved answer %o", async (saved, text) => {
    await show({
      ...empty,
      user_product: { ...saved, manufacturer: "", reason: "" },
    });
    const answer = screen.getByRole("group", { name: "Your answer" });
    expect(answer).toHaveTextContent(text);
  });

  it("changes a saved answer", async () => {
    const user = await show({ ...onPlatform, user_product: answered });
    expect(screen.queryByText("Which product is this?")).toBeNull();
    await user.click(button("Change"));
    // The current answer needs no second confirmation.
    noButton("Confirm Radio");
    // The saved reason is kept unless the user edits it.
    expect(screen.getByLabelText("Reason (optional)")).toHaveValue(
      "label on the back",
    );
    await user.click(button("Don't know"));
    expect(setProduct).toHaveBeenCalledWith(
      sent("unknown", undefined, "label on the back"),
    );
    expect(screen.queryByText("Which product is this?")).toBeNull();
  });

  it("clears a saved answer", async () => {
    const user = await show({ ...empty, user_product: answered });
    await user.click(button("Clear"));
    expect(clearProduct).toHaveBeenCalledWith("one");
  });

  it("hides every write control from readers", async () => {
    can.mockReturnValue(false);
    await show({
      ...onPlatform,
      candidates: [product],
      user_product: answered,
    });
    expect(screen.getByText("label on the back")).toBeVisible();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("searchbox")).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(can).toHaveBeenCalledWith("PUT", "/hosts/one/product");
    expect(can).toHaveBeenCalledWith("DELETE", "/hosts/one/product");
  });

  it("hides write controls from readers before any answer", async () => {
    can.mockReturnValue(false);
    await show(resolved);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("disables controls while saving", async () => {
    setHook.mockReturnValue({ mutateAsync: setProduct, isPending: true });
    await show(onPlatform);
    for (const name of ["Confirm Radio", "None of these", "Don't know"]) {
      expect(button(name)).toBeDisabled();
    }
  });

  it("reports a failed save and keeps the reason", async () => {
    setProduct.mockRejectedValue(new Error("host not found"));
    const user = await show(empty);
    const reason = screen.getByLabelText("Reason (optional)");
    await user.type(reason, "kept");
    await user.click(button("None of these"));
    expect(await screen.findByText("host not found")).toBeVisible();
    expect(reason).toHaveValue("kept");
  });

  it("reports a failed clear", async () => {
    clearProduct.mockRejectedValue(new Error("not cleared"));
    const user = await show({ ...empty, user_product: answered });
    await user.click(button("Clear"));
    expect(await screen.findByText("not cleared")).toBeVisible();
  });

  it("does not carry a typed reason to another host", async () => {
    function Switcher() {
      const [id, setId] = useState("one");
      return (
        <>
          <button type="button" onClick={() => setId("two")}>
            next host
          </button>
          <ProductMatch hostId={id} />
        </>
      );
    }
    const user = userEvent.setup();
    await renderWithRouter(<Switcher />);
    await user.type(screen.getByLabelText("Reason (optional)"), "for one");
    await user.click(button("next host"));
    expect(screen.getByLabelText("Reason (optional)")).toHaveValue("");
  });
});
