import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, useLocation } from "@tanstack/react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { ApiError } from "../api/errors";
import { list, details } from "../test/fixtures/catalog.json";
import { renderWithRouter } from "../test/utils";
import { beginSignOut, markAuthRequired, markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { ProductsPage } from "./products";

const { catalog, detail } = vi.hoisted(() => ({
  catalog: vi.fn(), detail: vi.fn(),
}));
vi.mock("../api/hooks/use-catalog", () => ({ useCatalog: catalog, useCatalogProduct: detail }));

function setupDefaultMocks() {
  catalog.mockReturnValue({ data: list });
  detail.mockImplementation((id) => ({ data: details.find((d) => d.product.id === id) }));
  resetAuthForTests();
  markSignedIn();
}
beforeEach(setupDefaultMocks);

function Location() {
  return <output>{useLocation({ select: (location) => location.searchStr })}</output>;
}

const renderPage = () => renderWithRouter(<><ProductsPage /><Location />
  <Link to="/products" search={{ id: "synology-dsm" }}>Shared entry</Link>
</>, { path: "/products" });

it("filters and sorts locally, keeping typed names out of the URL", async () => {
  const user = userEvent.setup();
  await renderPage();
  const kind = screen.getByLabelText("Kind");
  await user.selectOptions(kind, "os");
  expect(screen.getByText("2 of 6 products")).toBeVisible();
  expect(screen.queryByText("GitLab")).toBeNull();
  await user.click(screen.getByRole("columnheader", { name: "Product / ID" }));
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("FRITZ!OS");
  const search = screen.getByRole("searchbox");
  await user.type(search, "FritzOS");
  expect(screen.getByText("1 of 6 products")).toBeVisible();
  expect(screen.getByText("FRITZ!OS")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("kind=os");
  expect(screen.getByRole("status")).not.toHaveTextContent("FritzOS");
  await user.clear(search);
  await user.type(search, "diskstation manager");
  expect(screen.getByText("DSM")).toBeVisible();
  await user.selectOptions(kind, "software");
  expect(screen.getByText(/No entries match/)).toBeVisible();
});

it("paginates after ranking exact matches and resets the page on search", async () => {
  const phone = details[0].product;
  catalog.mockReturnValue({ data: { ...list, products: [
    ...Array.from({ length: 50 }, (_, i) => ({ ...phone, name: `A ${i} iPhone 6`, id: `a-${i}`, aliases: [] })),
    phone,
  ] } });
  const user = userEvent.setup();
  await renderPage();
  await user.click(screen.getByLabelText("Next page"));
  expect(screen.getByText("Page 2 of 2")).toBeVisible();
  await user.type(screen.getByRole("searchbox"), "iPhone 6");
  expect(screen.getByText("Page 1 of 2")).toBeVisible();
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("apple-iphone-6");
});

it("keeps the product page size in the URL and returns to the first row", async () => {
  const products = Array.from({ length: 67 }, (_, i) => ({
    ...details[0].product, name: `Item ${i}`, id: `item-${i}`,
  }));
  catalog.mockReturnValue({ data: { ...list, products } });
  const user = userEvent.setup();
  await renderPage();
  const size = screen.getByLabelText("Rows per page");
  expect(size).toHaveValue("50");
  await user.click(screen.getByLabelText("Next page"));
  expect(screen.getAllByRole("row")).toHaveLength(18);
  await user.selectOptions(size, "100");
  expect(screen.getByRole("status").textContent).toBe("?size=100");
  expect(screen.getByText("Page 1 of 1")).toBeVisible();
  expect(screen.getAllByRole("row")).toHaveLength(68);
  await user.selectOptions(size, "25");
  expect(screen.getAllByRole("row")).toHaveLength(26);
  await user.click(screen.getByLabelText("Next page"));
  expect(screen.getByRole("status")).toHaveTextContent("size=25");
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("Item 25");
  await user.selectOptions(size, "50");
  expect(screen.getByRole("status").textContent).toBe("");
});

it("opens by keyboard, restores focus and follows shared product links", async () => {
  const user = userEvent.setup();
  await renderPage();
  const phone = screen.getByRole("button", { name: "iPhone 6" });
  phone.focus();
  await user.keyboard("{Enter}");
  const drawer = screen.getByRole("dialog", { name: "iPhone 6" });
  expect(within(drawer).getByRole("link")).toHaveAttribute("href", "/products?id=apple-iphone");
  expect(drawer).toHaveTextContent("iphone · device-support · 6");
  expect(drawer).toHaveTextContent("Apple iPhone 6");
  expect(drawer).toHaveTextContent("Support depends on the installed release");
  await user.keyboard("{Escape}");
  expect(phone).toHaveFocus();
  await user.click(screen.getByText("Shared entry"));
  expect(detail).toHaveBeenCalledWith("synology-dsm");
  expect(screen.getByRole("dialog")).toHaveTextContent("Synology DiskStation");
  expect(screen.getByRole("dialog")).toHaveTextContent("host · os · name · DSM");
  await user.click(screen.getByLabelText("Close product details"));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it.each([404, 503])("explains a failed detail request (%s)", async (status) => {
  detail.mockReturnValue({ error: new ApiError(status, {}) });
  await renderPage();
  await userEvent.click(screen.getByText("Apple iPhone 6"));
  expect(screen.getByRole("alert")).toHaveTextContent(status === 404 ? "no longer" : "Could not load");
});

it("explains bundled-only mode and an empty catalog", async () => {
  resetAuthForTests();
  markSessionKnown();
  catalog.mockReturnValue({ data: { ...list, products: [] } });
  await renderPage();
  expect(screen.getByText(/Only bundled products/)).toBeVisible();
  expect(screen.getByText(/catalog is empty/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Local rules" })).toBeNull();
});

it("reports catalog failures", async () => {
  catalog.mockReturnValue({ isError: true });
  await renderPage();
  expect(screen.getByText(/Could not load the product catalog/)).toBeVisible();
});

it("shows loading states for the catalog and deep links", async () => {
  catalog.mockReturnValue({ isLoading: true });
  detail.mockReturnValue({ isLoading: true });
  const { container } = await renderPage();
  await userEvent.click(screen.getByText("Shared entry"));
  expect(container.querySelectorAll(".animate-pulse")).toHaveLength(2);
});

function localCatalog(source = "private") {
  const entry = { ...details[0].product, id: "local-hifi", name: "Sample Hi-Fi", source, parent: "local-family" };
  const parent = { ...entry, id: "local-family", name: "Sample family", parent: undefined };
  catalog.mockReturnValue({ data: { ...list, products: [...list.products, entry, parent] } });
  detail.mockImplementation((id) => ({ data: { ...details[0], product: id === entry.id ? entry : parent } }));
}

it.each(["private", "administrator"])("keeps the %s selection and its parent out of history", async (source) => {
  localCatalog(source);
  const user = userEvent.setup();
  await renderPage();
  await user.click(screen.getByRole("button", { name: "Sample Hi-Fi" }));
  const drawer = screen.getByRole("dialog", { name: "Sample Hi-Fi" });
  expect(screen.getByRole("status")).not.toHaveTextContent("id=");
  expect(within(drawer).queryByRole("link")).toBeNull();
  await user.click(within(drawer).getByRole("button", { name: "local-family" }));
  expect(screen.getByRole("dialog", { name: "Sample family" })).toBeVisible();
  expect(screen.getByRole("status")).not.toHaveTextContent("id=");
});

it("replaces a non-bundled ID already in the URL, preserving filters", async () => {
  localCatalog();
  await renderWithRouter(<><ProductsPage /><Location />
    <Link to="/products" search={{ id: "local-hifi", kind: "hardware" }}>Old link</Link>
  </>, { path: "/products" });
  await userEvent.click(screen.getByText("Old link"));
  await waitFor(() => expect(screen.getByRole("status").textContent).toBe("?kind=hardware"));
});

it.each(["sign-out", "401", "user change"])("drops local state on %s", async (event) => {
  localCatalog();
  const user = userEvent.setup();
  await renderPage();
  await user.type(screen.getByRole("searchbox"), "Sample");
  await user.click(screen.getByRole("button", { name: "Sample Hi-Fi" }));
  expect(screen.getByRole("dialog")).toBeVisible();
  if (event === "sign-out") act(() => beginSignOut());
  if (event !== "user change") {
    act(() => markAuthRequired());
    expect(screen.queryByRole("dialog")).toBeNull();
  }
  act(() => markSignedIn());
  expect(screen.getByRole("searchbox")).toHaveValue("");
  expect(screen.queryByRole("dialog")).toBeNull();
});
