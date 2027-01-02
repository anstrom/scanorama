import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Link, useLocation } from "@tanstack/react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { ApiError } from "../api/errors";
import { list, details } from "../test/fixtures/catalog.json";
import { renderWithRouter } from "../test/utils";
import { beginSignOut, markAuthRequired, markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { ProductsPage } from "./products";

const { catalog, detail, counts } = vi.hoisted(() => ({
  catalog: vi.fn(), detail: vi.fn(), counts: vi.fn(),
}));
vi.mock("../api/hooks/use-local-rules", () => ({ useLocalRules: () => ({}) }));
vi.mock("../api/hooks/use-catalog", () => ({ useCatalog: catalog, useCatalogProduct: detail, useProductCounts: counts }));

function setupDefaultMocks() {
  // Every product has a host, so the page starts with the list of found products.
  counts.mockReturnValue({ data: new Proxy({}, { get: () => 1 }) });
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

it("shows why the catalog only has bundled products", async () => {
  catalog.mockReturnValue({ data: { ...list, diagnostics: [{
    source: "private", message: "Local rules were not applied.",
    recovery: "Check the local rules directory and reload rules.",
  }] } });
  await renderPage();
  expect(screen.getByText("Local rules were not applied.")).toBeVisible();
  expect(screen.getByRole("button", { name: "iPhone 6" })).toBeVisible();
});

it("filters and sorts locally, keeping typed names out of the URL", async () => {
  const user = userEvent.setup();
  await renderPage();
  const kind = screen.getByLabelText("Kind");
  await user.selectOptions(kind, "os");
  expect(screen.getByText("2 of 6 products")).toBeVisible();
  expect(screen.queryByText("GitLab")).toBeNull();
  await user.click(screen.getByRole("columnheader", { name: "Product" }));
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("DSM");
  await user.click(screen.getByRole("columnheader", { name: "Product" }));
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
  expect(within(screen.getAllByRole("row")[1]).getByRole("button", { name: "iPhone 6" })).toBeVisible();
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

it("explains which certificate identifies Talos Linux", async () => {
  const product = { ...details[0].product, id: "talos-linux", name: "Talos Linux", kind: "os" };
  catalog.mockReturnValue({ data: { ...list, products: [product] } });
  detail.mockReturnValue({ data: {
    product, rules: [], structured_rules: [], recognition: [{
      source: "certificate", suggestion_only: false, conditions: [
        { field: "open_tcp_port", operator: "exact", values: ["50000"] },
        { field: "dns_san", operator: "exact", values: ["talos"] },
        { field: "dns_san", operator: "exact", values: ["talos.default"] },
      ],
    }],
  } });
  await renderPage();
  await userEvent.click(screen.getByRole("button", { name: "Talos Linux" }));
  expect(screen.getByRole("dialog")).toHaveTextContent(
    "The TLS certificate on open TCP port 50000 must list talos and talos.default.",
  );
});

it("opens by keyboard, restores focus and follows shared product links", async () => {
  const user = userEvent.setup();
  await renderPage();
  const phone = screen.getByRole("button", { name: "iPhone 6" });
  phone.focus();
  await user.keyboard("{Enter}");
  const drawer = screen.getByRole("dialog", { name: "iPhone 6" });
  expect(within(drawer).getByRole("link", { name: "iPhone" })).toHaveAttribute("href", "/products?id=apple-iphone");
  expect(drawer).toHaveTextContent("Model is iPhone7,2");
  expect(drawer).toHaveTextContent("Apple iPhone 6");
  expect(drawer).not.toHaveTextContent(/support|mapping/i);
  expect(drawer).toHaveTextContent("apple-iphone-6");
  await user.keyboard("{Escape}");
  expect(phone).toHaveFocus();
  await user.click(screen.getByText("Shared entry"));
  expect(detail).toHaveBeenCalledWith("synology-dsm");
  expect(screen.getByRole("dialog")).toHaveTextContent("Synology DiskStation");
  expect(screen.getByRole("dialog")).toHaveTextContent("OS name is DSM");
  expect(screen.getByRole("dialog")).toHaveTextContent("suggestion only");
  await user.click(screen.getByLabelText("Close product details"));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it.each([404, 503])("explains a failed detail request (%s)", async (status) => {
  const refetch = vi.fn();
  detail.mockReturnValue({ error: new ApiError(status, {}), refetch });
  await renderPage();
  await userEvent.click(screen.getByText("iPhone 6"));
  expect(screen.getByRole("alert")).toHaveTextContent(status === 404 ? "no longer" : "Could not load");
  if (status === 404) {
    expect(screen.getByRole("alert")).toHaveTextContent("choose another product");
  } else {
    expect(screen.getByRole("alert")).toHaveTextContent("Try again");
    await userEvent.click(screen.getByRole("button", { name: "Retry product details" }));
    expect(refetch).toHaveBeenCalledOnce();
  }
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
  const refetch = vi.fn();
  catalog.mockReturnValue({ isError: true, refetch });
  await renderPage();
  expect(screen.getByRole("alert")).toHaveTextContent("Could not load the product catalog. Try again.");
  await userEvent.click(screen.getByRole("button", { name: "Retry catalog" }));
  expect(refetch).toHaveBeenCalledOnce();
});

it("shows loading states for the catalog and deep links", async () => {
  catalog.mockReturnValue({ isLoading: true });
  detail.mockReturnValue({ isLoading: true });
  const { container } = await renderPage();
  await userEvent.click(screen.getByText("Shared entry"));
  expect(container.querySelectorAll(".animate-pulse")).toHaveLength(2);
});

function localCatalog(source = "private") {
  const entry = { ...details[0].product, id: "local-hifi", name: "Sample Hi-Fi", host_filter: "~" + "c".repeat(64), source, parent: "local-family" };
  const parent = { ...entry, id: "local-family", name: "Sample family", parent: undefined };
  catalog.mockReturnValue({ data: { ...list, products: [...list.products, entry, parent] } });
  detail.mockImplementation((id) => ({ data: { ...details[0], recognition: [], product: id === entry.id ? entry : parent } }));
}

it.each(["private", "administrator"])("keeps the %s selection and its parent out of history", async (source) => {
  localCatalog(source);
  const user = userEvent.setup();
  await renderPage();
  await user.click(screen.getByRole("button", { name: "Sample Hi-Fi" }));
  const drawer = screen.getByRole("dialog", { name: "Sample Hi-Fi" });
  expect(screen.getByRole("status")).not.toHaveTextContent("id=");
  expect(within(drawer).getByRole("link").getAttribute("href")).not.toContain("local-");
  await user.click(within(drawer).getByRole("button", { name: "Sample family" }));
  expect(screen.getByRole("dialog", { name: "Sample family" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "Sample family added by you" })).toHaveFocus();
  await user.tab();
  expect(screen.getByRole("button", { name: "Close product details" })).toHaveFocus();
  await user.keyboard("{Escape}");
  expect(screen.getByRole("button", { name: "Sample Hi-Fi" })).toHaveFocus();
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

it("leads with found products, links to their hosts and keeps the view in the URL", async () => {
  counts.mockReturnValue({ data: { "apple-iphone-6": 2, gitlab: 12 } });
  await renderPage();
  expect(screen.getByRole("button", { name: "On your network" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getAllByRole("columnheader").map((el) => el.textContent))
    .toEqual(["Product", "Hosts", "Kind", "Vendor", "Models"]);
  expect(screen.getAllByRole("row")).toHaveLength(3);
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("GitLab");
  expect(screen.getByRole("link", { name: "12 hosts with GitLab" })).toHaveAttribute("href", "/hosts?product=gitlab");
  expect(screen.queryByText("apple-iphone-6")).toBeNull();
  expect(screen.queryByText("Apple iPhone 6")).toBeNull();
  expect(screen.queryByText(/support dates|mapping/i)).toBeNull();
  const user = userEvent.setup();
  await user.click(screen.getByRole("columnheader", { name: "Hosts" }));
  expect(screen.getAllByRole("row")[1]).toHaveTextContent("iPhone 6");
  await user.click(screen.getByRole("button", { name: "All makes and models" }));
  expect(screen.getByRole("status")).toHaveTextContent("view=all");
  expect(screen.getByRole("columnheader", { name: "Maker" })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "On your network" }));
  expect(screen.getByRole("status")).not.toHaveTextContent("view=");
  await user.click(screen.getByText("iPhone 6"));
  const drawer = within(screen.getByRole("dialog"));
  expect(drawer.getByText("2 hosts")).toHaveAttribute("href", "/hosts?product=apple-iphone-6");
  expect(drawer.getByText("How it is recognized")).toBeVisible();
  expect(drawer.getByText("SNMP description is Apple iPhone 6")).toBeVisible();
});

it("shows the whole catalog when nothing was found and explains manual selection", async () => {
  counts.mockReturnValue({ data: {} });
  detail.mockReturnValue({ data: { ...details[0], recognition: [] } });
  await renderPage();
  expect(screen.getByText(/No products found on your network/)).toBeVisible();
  expect(screen.getByRole("button", { name: "All makes and models" })).toHaveAttribute("aria-pressed", "true");
  await userEvent.type(screen.getByRole("searchbox"), "iPhone 6");
  await userEvent.click(screen.getByRole("button", { name: "iPhone 6" }));
  expect(screen.getByText(/Scanorama cannot recognize this by itself/)).toBeVisible();
});

it("keeps the catalog available without claiming zero hosts when counts fail", async () => {
  counts.mockReturnValue({ isError: true });
  await renderPage();
  expect(screen.getByRole("alert")).toHaveTextContent("Could not load host counts");
  expect(screen.getByRole("button", { name: "Apple" })).toBeVisible();
  expect(screen.getByText(/^5 makers/)).toBeVisible();
  expect(screen.queryByText("0")).toBeNull();
});

it("links local products without putting their IDs in browser history", async () => {
  localCatalog();
  counts.mockReturnValue({ data: { "local-hifi": 1 } });
  await renderPage();
  expect(screen.getByText("Local")).toBeVisible();
  const link = screen.getByRole("link", { name: "1 host with Sample Hi-Fi" });
  expect(link.getAttribute("href")).toContain("/hosts?product=");
  expect(link.getAttribute("href")).not.toContain("local-hifi");
  await userEvent.click(screen.getByText("Sample Hi-Fi"));
  expect(screen.getByRole("dialog")).toHaveTextContent("See Local rules");
});

it.each([
  {
    name: "Home Assistant", kind: "software", suggestion: false, sourceLabel: "mDNS services",
    message: "Announces _home-assistant._tcp and a scan confirms the advertised port is open",
    path: { source: "report", signal: "mdns-service", scope: "listener", conditions: [
      { field: "name", operator: "exact", values: ["_home-assistant._tcp"] },
      { field: "port_state", operator: "exact", values: ["open"] },
    ] },
  },
  {
    name: "iPad", kind: "hardware", suggestion: true,
    message: "Reports a model code in this family with no exact catalog match",
    path: { source: "identifier", signal: "mdns.device", conditions: [
      { field: "model", operator: "regex", values: [String.raw`\A(?:iPad[1-9][0-9]*,[1-9][0-9]*)\z`] },
    ] },
  },
  {
    name: "Apple Watch", kind: "hardware", suggestion: false,
    message: "Network name is watch and port 62078/tcp is open and the adapter maker matches Apple, " +
      "unless the maker is unknown or the MAC address is missing or randomized",
    path: { source: "name", conditions: [
      { field: "network_name", operator: "exact", values: ["watch"] },
      { field: "open_port", operator: "exact", values: ["62078/tcp"] },
      { field: "adapter_vendor", operator: "if_known_brand", values: ["Apple"] },
    ] },
  },
  {
    name: "Sony PlayStation", kind: "hardware", suggestion: false,
    message: "port 9295/tcp is open and the adapter maker matches Sony, AzureWave, Foxconn, or Hon Hai, " +
      "unless the maker is unknown or the MAC address is missing or randomized",
    path: { source: "name", conditions: [
      { field: "network_name", operator: "regex", values: ["^(?:ps4-[a-z0-9]{6}|ps5-[0-9]{3})$"] },
      { field: "open_port", operator: "exact", values: ["9295/tcp"] },
      { field: "adapter_vendor", operator: "if_known_brand", values: ["Sony", "AzureWave", "Foxconn", "Hon Hai"] },
    ] },
  },
  {
    name: "ESP8266", kind: "hardware", suggestion: true,
    message: "Network name is esp_ followed by the last six digits of the MAC address and network adapter maker is Espressif Inc.",
    path: { source: "name", conditions: [
      { field: "network_name", operator: "regex", values: ["^esp_(?P<mac>[0-9a-f]{6})$"] },
      { field: "adapter_vendor", operator: "exact", values: ["Espressif Inc."] },
      { field: "mac", operator: "suffix_capture", values: ["mac"] },
    ] },
  },
  {
    name: "Chromecast", kind: "hardware", suggestion: false,
    message: "Reports model Chromecast Ultra and announces _googlecast._tcp",
    path: { source: "reply", signal: "mdns.service", conditions: [
      { field: "model", operator: "exact", values: ["Chromecast Ultra"] },
      { field: "type", operator: "exact", values: ["_googlecast._tcp"] },
    ] },
  },
  {
    name: "Example receiver", kind: "hardware", suggestion: false, sourceLabel: "AirPlay device information",
    message: "Manufacturer is Example Audio and model is Receiver 42",
    path: { source: "reply", signal: "airplay.info", conditions: [
      { field: "manufacturer", operator: "exact", values: ["Example Audio"] },
      { field: "model", operator: "exact", values: ["Receiver 42"] },
    ] },
  },
])("explains the $name recognition conditions", async ({ name, kind, suggestion, message, path, sourceLabel }) => {
  const product = { ...details[0].product, id: "sample", name, kind };
  catalog.mockReturnValue({ data: { ...list, products: [product] } });
  detail.mockReturnValue({ data: { ...details[0], product, recognition: [{ ...path, suggestion_only: suggestion }] } });
  await renderPage();
  await userEvent.click(screen.getByRole("button", { name }));
  const drawer = screen.getByRole("dialog");
  if (sourceLabel) expect(within(drawer).getByText(sourceLabel)).toBeVisible();
  expect(drawer).toHaveTextContent(message);
  expect(drawer.textContent?.includes("suggestion only")).toBe(suggestion);
  expect(drawer).not.toHaveTextContent(/OS name|cannot recognize|\?P<mac>|\[1-9\]/);
});

it("summarizes SNMP product ID lists once and preserves other evidence", async () => {
  const product = { ...details[0].product, id: "sample-switch", name: "Sample Switch" };
  catalog.mockReturnValue({ data: { ...list, products: [product] } });
  detail.mockReturnValue({ data: { ...details[0], product, recognition: [
    ...Array.from({ length: 6 }, (_, i) => ({ source: "evidence", suggestion_only: true,
      conditions: [{ field: "snmp_oid", operator: "regex", values: [`^1[.]3[.]6[.](?:${i}|1234)$`] }],
    })),
    { source: "evidence", suggestion_only: true,
      conditions: [{ field: "snmp_text", operator: "prefix", values: ["Sample Switch"] }] },
  ] } });
  await renderPage();
  await userEvent.click(screen.getByRole("button", { name: "Sample Switch" }));
  const drawer = screen.getByRole("dialog");
  expect(within(drawer).getByText("SNMP product ID belongs to this family")).toBeVisible();
  expect(within(drawer).getByText("SNMP description starts with Sample Switch")).toBeVisible();
  expect(drawer).not.toHaveTextContent(/1234|Show \d+ more/);
});

it("keeps requirements together, translates patterns and collapses long lists", async () => {
  detail.mockReturnValue({ data: { ...details[0], recognition: [
    { source: "reply", signal: "mdns.service", conditions: [
      { field: "type", operator: "exact", values: ["_sample._tcp"] },
      { field: "model", operator: "exact", values: ["Demo"] },
    ] },
    ...Array.from({ length: 5 }, (_, i) => ({ source: "evidence", suggestion_only: true,
      conditions: [{ field: "http_title", operator: "prefix", values: [`Sample ${i}`] }],
    })),
  ] } });
  await renderPage();
  await userEvent.click(screen.getByText("iPhone 6"));
  const drawer = screen.getByRole("dialog");
  expect(drawer).toHaveTextContent("Announces _sample._tcp and model is Demo");
  const last = screen.getByText("Web page title starts with Sample 4");
  expect(last).not.toBeVisible();
  await userEvent.click(screen.getByText("Show 1 more"));
  expect(last).toBeVisible();
});
