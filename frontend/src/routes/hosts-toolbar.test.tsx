// The bar above the hosts list and the two-line list on phones.

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { markSessionKnown, resetAuthForTests } from "../lib/auth";
import { hostsFilter } from "../lib/filter-expr";
import { identityCase } from "../test/identity";
import { useHosts } from "../api/hooks/use-hosts";
import { HostsPage } from "./hosts";
import { makeUseHostsResult, mockHosts, openFilters, pickMore } from "./hosts-test-fixtures";

const mutation = vi.hoisted(() => () => ({ mutateAsync: vi.fn(), isPending: false }));
vi.mock("../api/hooks/use-hosts", () => ({
  useHosts: vi.fn(), useUpdateHost: mutation, useBulkDeleteHosts: mutation,
  useReclassifyAllDeviceTypes: mutation, useBulkSetDeviceType: mutation, useBulkSetHostOS: mutation,
}));
vi.mock("../api/hooks/use-dashboard", () => ({
  useStatsSummary: () => ({
    data: { hosts_by_status: { up: 60, down: 13 }, hosts_by_os_family: [{ family: "Linux", count: 2 }] },
  }),
}));
vi.mock("../api/hooks/use-catalog", () => ({
  useCatalog: () => ({ data: { products: [{ id: "gitlab", name: "GitLab" }] } }),
}));
vi.mock("../api/hooks/use-tags", () => ({ useTags: () => ({ data: [] }), useUpdateHostTags: mutation }));
vi.mock("../api/hooks/use-groups", () => ({ useGroups: () => ({ data: [] }), useAddHostsToGroup: mutation }));
vi.mock("../api/hooks/use-host-coverage", () => ({
  useHostCoverage: () => ({ data: undefined, isError: false }),
  useHostCoverageDetails: () => ({ data: undefined, isError: false }),
}));
vi.mock("../components/toast-provider", () => ({ useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }) }));
vi.mock("./hosts/host-detail-panel", () => ({
  HostDetailPanel: ({ host }: { host: { ip_address?: string } }) => <div role="dialog">{host.ip_address}</div>,
}));
vi.mock("../components", async (original) => ({
  ...(await original<typeof import("../components")>()),
  RunScanModal: () => <div data-testid="run-scan-modal" />,
}));
vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  useSearch: vi.fn(), useNavigate: vi.fn(),
}));

const urlState = createUrlState();
const list = (data: object[] = mockHosts, total = data.length) =>
  vi.mocked(useHosts).mockReturnValue(makeUseHostsResult({
    data: { data, pagination: { page: 1, page_size: 25, total_items: total, total_pages: 1 } },
  }));
const filtersButton = () => screen.getByRole("button", { name: /^Filters/ });

beforeEach(() => {
  resetAuthForTests();
  markSessionKnown();
  urlState.reset();
  vi.mocked(useSearch).mockImplementation(urlState.useSearch as never);
  vi.mocked(useNavigate).mockReturnValue(urlState.navigate as never);
  list();
});

const ALL_FILTERS = {
  vendor: "Acme", os: "Linux", class: "manual", scanning: "paused", conflicts: "pending",
  product: "gitlab", net: "192.0.2.0/24",
  filter: hostsFilter({ field: "open_port", cmp: "is", value: "443" }),
};
const LABELS: [string, string, string][] = [
  ["vendor", "Clear Maker filter", "Maker:Acme"],
  ["os", "Clear Operating system filter", "Operating system:Linux"],
  ["class", "Clear Identification filter", "Identification:Set manually"],
  ["scanning", "Clear Automatic scanning filter", "Automatic scanning:Paused"],
  ["conflicts", "Clear MAC address filter", "MAC address:Conflict"],
  ["product", "Clear Product filter", "Product:GitLab"],
  ["net", "Clear Network filter", "Network:192.0.2.0/24"],
  ["filter", "Clear Your own conditions filter", "Your own conditions:1"],
];

describe("Hosts toolbar", () => {
  it("keeps only the search, Status and Type in view", () => {
    render(<HostsPage />);
    expect(screen.getAllByRole("combobox").map((c) => c.getAttribute("aria-label"))).toEqual([
      "Filter by status", "Filter by device type", "Rows per page",
    ]);
    expect(screen.queryByRole("group", { name: "Filters" })).not.toBeInTheDocument();
    expect(filtersButton()).toHaveTextContent(/^Filters$/);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("shows Status and Type on their own control, without a label", () => {
    urlState.reset({ status: "up", type: "printer" });
    list(mockHosts, 3);
    render(<HostsPage />);
    expect(screen.getByRole("combobox", { name: "Filter by status" })).toHaveDisplayValue("Status: Up");
    expect(screen.getByRole("combobox", { name: "Filter by device type" })).toHaveDisplayValue("Type: Printer");
    expect(screen.queryByRole("button", { name: /^Clear/ })).not.toBeInTheDocument();
    expect(filtersButton()).toHaveTextContent(/^Filters$/);
    expect(screen.getByRole("status")).toHaveTextContent("3 of 73 hosts");
  });

  it.each(LABELS)("shows the %s filter from a link as a label that removes it", async (key, clear, text) => {
    urlState.reset({ ...ALL_FILTERS, page: 2 });
    render(<HostsPage />);
    const remove = screen.getByRole("button", { name: clear });
    expect(remove.parentElement).toHaveTextContent(text);
    await userEvent.click(remove);
    const rest: Record<string, unknown> = { ...ALL_FILTERS };
    delete rest[key];
    expect(urlState.search).toEqual(rest);
    expect(screen.queryByRole("button", { name: clear })).not.toBeInTheDocument();
    expect(filtersButton()).toHaveFocus();
  });

  it("counts the filters in the panel", () => {
    urlState.reset(ALL_FILTERS);
    render(<HostsPage />);
    // Product and network have no control there, only their label.
    expect(filtersButton()).toHaveTextContent("Filters: 6");
  });

  it("clears all filters but the search text", async () => {
    urlState.reset({ ...ALL_FILTERS, status: "up", q: "office", sort: "ip_address", order: "asc" });
    render(<HostsPage />);
    await openFilters();
    await userEvent.click(screen.getByRole("button", { name: "Clear all" }));
    expect(urlState.search).toEqual({ q: "office", sort: "ip_address", order: "asc" });
    expect(screen.getByRole("textbox", { name: "Maker" })).toHaveValue("");
    await userEvent.click(screen.getByRole("button", { name: "Clear all" }));
    expect(urlState.length).toBe(2);
  });

  it("moves the focus into the filters, and back on Escape, keeping conditions not applied yet", async () => {
    render(<HostsPage />);
    await openFilters();
    expect(screen.getByRole("group", { name: "Filters" })).toHaveFocus();
    await userEvent.tab();
    expect(screen.getByRole("textbox", { name: "Maker" })).toHaveFocus();
    await userEvent.click(screen.getByRole("button", { name: "Combine your own conditions…" }));
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Filter value" }), "down");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("group", { name: "Filters" })).not.toBeInTheDocument();
    expect(filtersButton()).toHaveFocus();
    await openFilters();
    expect(screen.getByRole("combobox", { name: "Filter value" })).toHaveValue("down");
  });

  it("closes only the presets on Escape", async () => {
    render(<HostsPage />);
    await openFilters();
    await userEvent.click(screen.getByRole("button", { name: "Combine your own conditions…" }));
    const presets = screen.getByRole("button", { name: "Filter presets" });
    await userEvent.click(presets);
    await userEvent.keyboard("{Escape}");
    expect(presets).toHaveAttribute("aria-expanded", "false");
    expect(presets).toHaveFocus();
    expect(screen.getByRole("group", { name: "Filters" })).toBeVisible();
  });

  it("opens the conditions from a link with the filters", async () => {
    urlState.reset({ filter: ALL_FILTERS.filter });
    render(<HostsPage />);
    expect(screen.queryByTestId("filter-builder")).not.toBeInTheDocument();
    await openFilters();
    expect(screen.getByTestId("filter-builder")).toBeVisible();
  });

  it("switches between List and Coverage", async () => {
    render(<HostsPage />);
    const view = within(screen.getByRole("group", { name: "View" }));
    expect(view.getByRole("button", { name: "List" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(view.getByRole("button", { name: "Coverage" }));
    expect(urlState.search).toEqual({ view: "coverage" });
    await userEvent.click(view.getByRole("button", { name: "Coverage" }));
    expect(urlState.length).toBe(2);
    await userEvent.click(view.getByRole("button", { name: "List" }));
    expect(urlState.search).toEqual({});
  });

  it("exports the list as it is filtered and sorted", async () => {
    vi.stubGlobal("location", { href: "" });
    urlState.reset({ vendor: "Acme", sort: "ip_address", order: "asc" });
    render(<HostsPage />);
    await pickMore("Export as JSON");
    expect(window.location.href).toBe(
      "/api/v1/hosts/export?format=json&sort_by=ip_address&sort_order=asc&vendor=Acme",
    );
    vi.unstubAllGlobals();
  });
});

describe("Hosts on a phone", () => {
  beforeEach(() => {
    vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn() }));
  });
  afterEach(() => vi.unstubAllGlobals());
  const entries = () => screen.getAllByRole("listitem");

  it("keeps search, Filters and More in view and lists each host in two lines", () => {
    list([{
      ...mockHosts[0], ip_address: "192.0.2.1", display_name: "Office switch", device_type: "switch",
      identity: identityCase("one-entry-per-kind-and-subject"),
      addresses: [{ id: "host-1", ip_address: "192.0.2.1" }, { id: "b", ip_address: "192.0.2.2" }],
    }, { id: "c", ip_address: "192.0.2.3", status: "down" }]);
    render(<HostsPage />);
    expect(screen.getAllByRole("combobox").map((c) => c.getAttribute("aria-label"))).toEqual(["Rows per page"]);
    expect(screen.queryByRole("table")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "New scan" })).not.toBeInTheDocument();
    expect(entries()[0]).toHaveTextContent("upOffice switchSwitchDiskStation192.0.2.1 +1");
    // Without a name the address takes its place.
    expect(entries()[1]).toHaveTextContent(/^down192\.0\.2\.3——$/);
  });

  it("has Status and Type in the panel and shows them as labels", async () => {
    urlState.reset({ status: "up" });
    render(<HostsPage />);
    expect(filtersButton()).toHaveTextContent("Filters: 1");
    await openFilters();
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Type" }), "printer");
    expect(urlState.search).toEqual({ status: "up", type: "printer" });
    await userEvent.click(screen.getByRole("button", { name: "Clear Status filter" }));
    await userEvent.click(screen.getByRole("button", { name: "Clear Type filter" }));
    expect(urlState.search).toEqual({});
  });

  it("has New scan, the view and the sort order in More", async () => {
    render(<HostsPage />);
    await pickMore("Sort");
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Sort by" }), "open_ports");
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "Order" }), "asc");
    expect(urlState.search).toEqual({ sort: "open_ports", order: "asc" });
    // The value the list is sorted by shows under the two lines.
    expect(entries()[0]).toHaveTextContent("Ports3");
    await userEvent.keyboard("{Escape}");
    await pickMore("New scan");
    expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
    await pickMore("Coverage");
    expect(urlState.search.view).toBe("coverage");
    await pickMore("List");
    expect(urlState.search.view).toBeUndefined();
  });

  it("adds every other column on request", async () => {
    list([{
      ...mockHosts[0], tags: ["printer"], vendor: "Acme", knowledge_score: 40,
      device_type_source: "inferred", device_type_confidence: 55, response_time_avg_ms: 12,
      scan_duration_ms: 12000, scan_port_count: 100,
    }]);
    render(<HostsPage />);
    await pickMore("Choose columns");
    for (const box of screen.getAllByRole("checkbox", { checked: false })) {
      if (box.closest('[role="group"][aria-label="Choose columns"]')) await userEvent.click(box);
    }
    const terms = [...entries()[0]!.querySelectorAll("dt")].map((dt) => [dt.textContent, dt.nextSibling?.textContent]);
    expect(terms).toEqual([
      ["Status", "up"], ["Confidence", "55%"], ["Avg RTT", "12 ms"], ["Time/port", "120 ms/port"],
      ["OS", "—"], ["Software", "—"], ["MAC Address", "AA:BB:CC:DD:EE:FF"], ["Vendor", "Acme"],
      ["Ports", "3"], ["Tags", "printer"], ["Last seen", expect.any(String)], ["Scans", "5"],
      ["Score", "40"], ["Port scanned", "Never"],
    ]);
  });

  it("selects hosts without opening them, and the whole page", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("checkbox", { name: "Select 192.168.1.1" }));
    expect(urlState.search).toEqual({});
    expect(screen.getByText("1 selected")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("checkbox", { name: "Select all hosts on this page" }));
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /delete selected/i })).toBeInTheDocument();
  });

  it("opens a host by tap and by keyboard", async () => {
    const id = "10000000-0000-4000-8000-000000000001";
    list([{ ...mockHosts[0], id }]);
    render(<HostsPage />);
    screen.getByRole("group", { name: "Hosts table" }).focus();
    await userEvent.keyboard("{ArrowDown}{Enter}");
    expect(urlState.search).toEqual({ hostId: id });
    urlState.navigate({ search: {} });
    await userEvent.click(entries()[0]!);
    expect(urlState.search).toEqual({ hostId: id });
  });

  it("shows loading, empty and failed lists", () => {
    vi.mocked(useHosts).mockReturnValue(makeUseHostsResult({ isLoading: true, data: undefined }));
    const { rerender, container } = render(<HostsPage />);
    expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    list([]);
    rerender(<HostsPage />);
    expect(screen.getByText("No hosts found.")).toBeInTheDocument();
    vi.mocked(useHosts).mockReturnValue(makeUseHostsResult({ isError: true, data: undefined }));
    rerender(<HostsPage />);
    expect(screen.getByText("Failed to load hosts.")).toBeInTheDocument();
  });
});
