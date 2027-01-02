import { render, screen, fireEvent, within, act } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";
import { ToastProvider } from "../components/toast-provider";
import { ServicesPage } from "./services";
import { servicesSearchSchema } from "./services/search";
import { hostsSearchSchema } from "./hosts/search";
import { deserializeFilter } from "../lib/filter-expr";

vi.mock("../api/hooks/use-services", () => ({
  useServices: vi.fn(),
  useServiceHosts: vi.fn(),
  useServiceSummary: vi.fn(),
}));

vi.mock("../api/hooks/use-networks", () => ({
  useNetworks: vi.fn(),
}));

import {
  useServices,
  useServiceHosts,
  useServiceSummary,
} from "../api/hooks/use-services";
import { useNetworks } from "../api/hooks/use-networks";

const mockUseServices = vi.mocked(useServices);
const mockUseServiceHosts = vi.mocked(useServiceHosts);
const mockUseServiceSummary = vi.mocked(useServiceSummary);
const mockUseNetworks = vi.mocked(useNetworks);

const NET_1 = "30000000-0000-4000-8000-000000000001";
const NET_2 = "30000000-0000-4000-8000-000000000002";

const GROUPS = [
  {
    service: "ssh",
    product: "OpenSSH",
    version: "9.6p1",
    category: "remote",
    ports: ["22/tcp", "2222/tcp"],
    host_count: 3,
    port_count: 4,
    service_host_count: 12,
    version_count: 5,
    first_seen: "2026-12-01T08:00:00Z",
    last_seen: "2026-12-17T08:00:00Z",
    signals: ["version_spread"],
  },
  {
    service: "telnet",
    product: "",
    version: "",
    category: "remote",
    ports: ["23/tcp"],
    host_count: 1,
    port_count: 1,
    service_host_count: 1,
    version_count: 0,
    signals: ["cleartext", "single_host", "new"],
  },
];

const SUMMARY = {
  open_ports: 80,
  hosts: 36,
  services: 15,
  products: 9,
  attention: {
    cleartext: 1,
    database: 2,
    single_host: 4,
    new: 3,
    version_spread: 5,
    all: 7,
  },
  version_spread_total: 1,
  version_spread: [
    {
      service: "ssh",
      product: "OpenSSH",
      host_count: 6,
      versions: [
        { version: "7.4p1", host_count: 1 },
        { version: "9.6p1", host_count: 3 },
        { version: "10.2p1", host_count: 2 },
      ],
    },
  ],
};

const HOSTS = [
  {
    host_id: "550e8400-e29b-41d4-a716-446655440001",
    ip_address: "10.0.0.5",
    hostname: "old.example.test",
    display_name: "new.example.test",
    display_name_source: "ptr",
    status: "up",
    port: 22,
    protocol: "tcp",
    service: "ssh",
    product: "OpenSSH",
    version: "9.6p1",
    banner: "SSH OpenSSH_9.6p1",
    first_seen: "2026-12-01T08:00:00Z",
    last_seen: "2026-12-17T08:00:00Z",
  },
  {
    host_id: "550e8400-e29b-41d4-a716-446655440002",
    ip_address: "10.0.0.9",
    hostname: "",
    display_name: "10.0.0.9",
    display_name_source: "ip",
    status: "down",
    port: 2222,
    protocol: "tcp",
    banner: "",
  },
];

function servicesResult(overrides: Record<string, unknown> = {}) {
  return {
    data: {
      data: GROUPS,
      pagination: { page: 1, page_size: 50, total_items: 2, total_pages: 1 },
    },
    isLoading: false,
    isError: false,
    ...overrides,
  } as unknown as ReturnType<typeof useServices>;
}

function summaryResult(overrides: Record<string, unknown> = {}) {
  return {
    data: SUMMARY,
    isLoading: false,
    isError: false,
    ...overrides,
  } as unknown as ReturnType<typeof useServiceSummary>;
}

function hostsResult(overrides: Record<string, unknown> = {}) {
  return {
    data: {
      data: HOSTS,
      pagination: { page: 1, page_size: 100, total_items: 2, total_pages: 1 },
    },
    isLoading: false,
    isError: false,
    ...overrides,
  } as unknown as ReturnType<typeof useServiceHosts>;
}

function setupDefaultMocks() {
  mockUseServices.mockReturnValue(servicesResult());
  mockUseServiceSummary.mockReturnValue(summaryResult());
  mockUseServiceHosts.mockReturnValue(hostsResult());
  mockUseNetworks.mockReturnValue({
    data: { data: [{ id: NET_1, name: "LAN", cidr: "10.0.0.0/24" }] },
  } as unknown as ReturnType<typeof useNetworks>);
}

/**
 * Renders the page in a router with the real search validation and a memory
 * history, so filters written to the URL are read back and Back works.
 */
async function renderServices(url = "/services") {
  const rootRoute = createRootRoute({ component: Outlet });
  const servicesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/services",
    component: ServicesPage,
    validateSearch: servicesSearchSchema,
  });
  const hostsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/hosts",
    component: () => <p>Hosts page</p>,
    validateSearch: hostsSearchSchema,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([servicesRoute, hostsRoute]),
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  let result!: ReturnType<typeof render>;
  await act(async () => {
    result = render(
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>,
    );
  });
  return { ...result, router };
}

/** The validated search params of the current URL. */
function urlSearch(router: Awaited<ReturnType<typeof renderServices>>["router"]) {
  return router.state.matches.at(-1)?.search;
}

// Navigation is asynchronous, so interactions settle inside act.
async function click(el: Element) {
  await act(async () => {
    fireEvent.click(el);
  });
}
async function change(el: Element, init: { target: { value: string } }) {
  await act(async () => {
    fireEvent.change(el, init);
  });
}
async function back(router: Awaited<ReturnType<typeof renderServices>>["router"]) {
  await act(async () => {
    router.history.back();
  });
}

/** The query the list hook was last called with. */
function lastListParams() {
  return mockUseServices.mock.calls.at(-1)?.[0] ?? {};
}

describe("ServicesPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("renders service rows with product, version, ports, hosts and signals", async () => {
    await renderServices();
    const table = screen.getByRole("table", { name: "Services" });

    const ssh = within(table).getByRole("button", {
      name: "Show hosts running ssh OpenSSH 9.6p1",
    });
    const row = ssh.closest("tr") as HTMLElement;
    expect(within(row).getByText("OpenSSH")).toBeInTheDocument();
    expect(within(row).getByText("9.6p1")).toBeInTheDocument();
    expect(within(row).getByText("22/tcp, 2222/tcp")).toBeInTheDocument();
    expect(within(row).getByText("3")).toBeInTheDocument();
    expect(within(row).getByText("Several versions")).toBeInTheDocument();

    const telnet = within(table)
      .getByRole("button", { name: "Show hosts running telnet" })
      .closest("tr") as HTMLElement;
    expect(within(telnet).getByText("Not encrypted")).toBeInTheDocument();
    expect(within(telnet).getByText("On one host")).toBeInTheDocument();
    expect(within(telnet).getByText("New this week")).toBeInTheDocument();
  });

  it("renders the column headers", async () => {
    await renderServices();
    for (const name of [
      "Service",
      "Product",
      "Version",
      "Ports",
      "Hosts",
      "First seen",
      "Last seen",
      "Signals",
    ]) {
      expect(screen.getByRole("columnheader", { name })).toBeInTheDocument();
    }
  });

  it("shows the totals and the group count of each attention filter", async () => {
    await renderServices();
    expect(screen.getByText("80 open ports on 36 hosts, with 15 kinds of service and 9 programs recognized.")).toBeVisible();

    const attention = screen.getByRole("group", { name: "Service labels" });
    expect(
      within(attention).getByRole("button", { name: "Not encrypted 1" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "Databases 2" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "On one host 4" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "New this week 3" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "Several versions 1" }),
    ).toBeInTheDocument();
  });

  it("requests the default order and no filters at first", async () => {
    await renderServices();
    expect(lastListParams()).toEqual({
      network_id: undefined,
      port: undefined,
      protocol: undefined,
      search: undefined,
      service: undefined,
      product: undefined,
      version: undefined,
      attention: undefined,
      sort_by: "host_count",
      sort_order: "desc",
      page: 1,
      page_size: 50,
    });
  });

  it("counts attention matches within the same text filters as the list", async () => {
    vi.useFakeTimers();
    mockUseServiceSummary.mockImplementation((params) =>
      summaryResult({ data: {
        ...SUMMARY,
        attention: { ...SUMMARY.attention, database: params?.search === "ssh" ? 0 : 2 },
      } }),
    );
    await renderServices("/services?service=ssh&product=OpenSSH&version=9.6");
    await change(screen.getByLabelText("Search services"), { target: { value: " ssh " } });
    await act(async () => { await vi.advanceTimersByTimeAsync(500); });
    await click(screen.getByRole("button", { name: "Databases 0" }));
    const filters = { search: "ssh", service: "ssh", product: "OpenSSH", version: "9.6" };
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[0]).toMatchObject(filters);
    expect(lastListParams()).toMatchObject({ ...filters, attention: "database" });
  });

  it("toggles an attention filter", async () => {
    await renderServices();
    const button = screen.getByRole("button", { name: "Not encrypted 1" });

    await click(button);
    expect(lastListParams().attention).toBe("cleartext");
    expect(button).toHaveAttribute("aria-pressed", "true");

    await click(button);
    expect(lastListParams().attention).toBeUndefined();
    expect(button).toHaveAttribute("aria-pressed", "false");
  });

  it("applies protocol and network to the list and the summary", async () => {
    await renderServices();
    expect(screen.getByRole("option", { name: "LAN (10.0.0.0/24)" })).toBeInTheDocument();

    await change(screen.getByLabelText("Filter by network"), {
      target: { value: NET_1 },
    });
    await change(screen.getByLabelText("Filter by protocol"), {
      target: { value: "udp" },
    });

    expect(lastListParams()).toMatchObject({ network_id: NET_1, protocol: "udp" });
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[0]).toMatchObject({
      network_id: NET_1,
      port: undefined,
      protocol: "udp",
    });
  });

  it("pages through the networks and keeps an off-page selection", async () => {
    mockUseNetworks.mockImplementation(((params: { page?: number }) => ({
      data: {
        data:
          params.page === 2
            ? [{ id: NET_2, name: "DMZ", cidr: "10.9.0.0/24" }]
            : [{ id: NET_1, name: "LAN", cidr: "10.0.0.0/24" }],
        pagination: { total_pages: 2 },
      },
    })) as unknown as typeof useNetworks);
    await renderServices();
    expect(screen.getByText("Networks 1/2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Earlier networks" })).toBeDisabled();

    await change(screen.getByLabelText("Filter by network"), {
      target: { value: NET_1 },
    });
    await click(screen.getByRole("button", { name: "Later networks" }));

    expect(screen.getByText("Networks 2/2")).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "DMZ (10.9.0.0/24)" })).toBeInTheDocument();
    // The chosen network is still selected and still filters the list.
    expect(screen.getByLabelText("Filter by network")).toHaveValue(NET_1);
    expect(screen.getByRole("option", { name: "LAN (10.0.0.0/24)" })).toBeInTheDocument();
    expect(lastListParams().network_id).toBe(NET_1);
  });

  it("shows no network pager for a single page", async () => {
    await renderServices();
    expect(screen.queryByRole("button", { name: "Later networks" })).not.toBeInTheDocument();
  });

  it("debounces one search and keeps the exact port from a link", async () => {
    vi.useFakeTimers();
    await renderServices("/services?port=22");
    await change(screen.getByLabelText("Search services"), { target: { value: " 443 " } });
    expect(lastListParams().search).toBeUndefined();
    await act(async () => { await vi.advanceTimersByTimeAsync(300); });
    expect(lastListParams()).toMatchObject({ search: "443", port: 22 });
    expect(screen.getByRole("button", { name: "Remove filter Port: 22" })).toBeVisible();
  });

  it.each(["0", "65536", "99999", "abc"])("hides results for an invalid linked port %s", async (value) => {
    await renderServices(`/services?port=${value}`);
    expect(screen.getByText(/Invalid port filter/)).toBeVisible();
    expect(screen.queryByText("OpenSSH")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /next/i })).not.toBeInTheDocument();
    expect(mockUseServices.mock.calls.at(-1)?.[1]).toBe(false);
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[1]).toBe(false);
  });

  it.each(["1", "65535"])("accepts the linked port %s", async (value) => {
    await renderServices(`/services?port=${value}`);
    expect(screen.queryByText(/Invalid port filter/)).not.toBeInTheDocument();
    expect(lastListParams().port).toBe(Number(value));
  });

  it("sorts by a clicked column and flips the order on a second click", async () => {
    await renderServices();

    await click(screen.getByRole("columnheader", { name: "Service" }));
    expect(lastListParams()).toMatchObject({ sort_by: "service", sort_order: "asc" });

    await click(screen.getByRole("columnheader", { name: "Service" }));
    expect(lastListParams()).toMatchObject({ sort_by: "service", sort_order: "desc" });

    await click(screen.getByRole("columnheader", { name: "Last seen" }));
    expect(lastListParams()).toMatchObject({ sort_by: "last_seen", sort_order: "desc" });
  });

  it("expands a row into the hosts running that exact group", async () => {
    await renderServices();
    expect(mockUseServiceHosts).not.toHaveBeenCalled();

    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));

    // Empty product and version select the ports without one.
    expect(mockUseServiceHosts.mock.calls.at(-1)?.[0]).toEqual({
      network_id: undefined,
      port: undefined,
      protocol: undefined,
      service: "telnet",
      product: "",
      version: "",
      page_size: 100,
    });
    const hosts = screen.getByRole("table", { name: "Hosts running telnet" });
    const link = within(hosts).getByRole("link", { name: "10.0.0.5" });
    expect(link.getAttribute("href")).toContain(
      "hostId=550e8400-e29b-41d4-a716-446655440001",
    );
    expect(within(hosts).getByText("new.example.test")).toBeInTheDocument();
    expect(within(hosts).queryByText("old.example.test")).not.toBeInTheDocument();
    // An unnamed host's address is not repeated as its name.
    expect(within(hosts).getAllByText("10.0.0.9")).toHaveLength(1);
    expect(within(hosts).getByText("22/tcp")).toBeInTheDocument();
    expect(within(hosts).getByText("SSH OpenSSH_9.6p1")).toBeInTheDocument();
    expect(within(hosts).getByText("(down)")).toBeInTheDocument();

    await click(screen.getByRole("button", { name: "Hide hosts running telnet" }));
    expect(screen.queryByRole("table", { name: "Hosts running telnet" })).not.toBeInTheDocument();
  });

  it("shows loading, error and empty states for the expanded hosts", async () => {
    mockUseServiceHosts.mockReturnValue(hostsResult({ data: undefined, isLoading: true }));
    await renderServices();
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.getByLabelText("Loading hosts")).toBeInTheDocument();

    mockUseServiceHosts.mockReturnValue(hostsResult({ data: undefined, isError: true }));
    await click(screen.getByRole("button", { name: "Show hosts running ssh OpenSSH 9.6p1" }));
    expect(
      screen.getByText("Failed to load the hosts for this service."),
    ).toBeInTheDocument();

    mockUseServiceHosts.mockReturnValue(
      hostsResult({ data: { data: [], pagination: { total_items: 0 } } }),
    );
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(
      screen.getByText("No host runs this service any more."),
    ).toBeInTheDocument();
  });

  it("says when the expanded host list is cut off", async () => {
    mockUseServiceHosts.mockReturnValue(
      hostsResult({
        data: { data: HOSTS, pagination: { total_items: 240 } },
      }),
    );
    await renderServices();
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.getByText("Showing the first 2 of 240 ports.")).toBeInTheDocument();
  });

  it("lists the oldest version first and opens that version's hosts", async () => {
    await renderServices("/services?attention=version_spread&q=OpenSSH");
    const table = screen.getByRole("table", { name: "Several versions" });
    expect(within(table).getAllByRole("button").map((button) => button.textContent)).toEqual([
      "7.4p1 1 host", "9.6p1 3 hosts", "10.2p1 2 hosts",
    ]);
    await click(within(table).getByRole("button", { name: "7.4p1 1 host" }));
    expect(mockUseServiceHosts.mock.calls.at(-1)?.[0]).toMatchObject({
      service: "ssh", product: "OpenSSH", version: "7.4p1",
    });
    expect(screen.getByLabelText("Search services")).toHaveValue("OpenSSH");
  });

  it("pages through more than 20 programs with several versions", async () => {
    mockUseServiceSummary.mockImplementation((params) => summaryResult({ data: {
      ...SUMMARY,
      version_spread_total: 26,
      version_spread: params?.page === 2 ? [{ ...SUMMARY.version_spread![0], product: "Last program" }] : SUMMARY.version_spread,
    } }));
    await renderServices("/services?attention=version_spread&size=25");
    expect(screen.getByText("Page 1 of 2")).toBeVisible();
    await click(screen.getByRole("button", { name: /next/i }));
    expect(screen.getByText("Page 2 of 2")).toBeVisible();
    expect(screen.getByText("Last program")).toBeVisible();
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[0]).toMatchObject({ page: 2, page_size: 25 });
  });

  it("shows skeletons while the list and the summary load", async () => {
    mockUseServices.mockReturnValue(servicesResult({ data: undefined, isLoading: true }));
    mockUseServiceSummary.mockReturnValue(summaryResult({ data: undefined, isLoading: true }));
    const { container } = await renderServices();
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(8);
    expect(screen.queryByText("telnet")).not.toBeInTheDocument();
    expect(screen.queryByText(/open ports on/)).not.toBeInTheDocument();
  });

  it("shows the empty state when nothing is open", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: [], pagination: { total_items: 0, total_pages: 0 } },
      }),
    );
    await renderServices();
    expect(
      screen.getByText("No open services recorded yet. Run a scan to fill the inventory."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/entries/)).not.toBeInTheDocument();
  });

  it("shows the filtered empty state and clears the filters", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({ data: { data: [], pagination: { total_items: 0 } } }),
    );
    await renderServices();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();

    await click(screen.getByRole("button", { name: "Databases 2" }));
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
    expect(screen.queryByRole("list", { name: "Active filters" })).not.toBeInTheDocument();
    await change(screen.getByLabelText("Search services"), {
      target: { value: "mysql" },
    });
    expect(screen.getByText("No services match the current filters.")).toBeInTheDocument();

    await click(screen.getAllByRole("button", { name: "Clear filters" })[0]);
    expect(screen.getByLabelText("Search services")).toHaveValue("");
    expect(lastListParams().attention).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
  });

  it("clears a selected label through All even when the table is empty", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({ data: { data: [], pagination: { total_items: 0 } } }),
    );
    const { router } = await renderServices("/services?attention=database");
    expect(screen.getByText("No services match the current filters.")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
    await click(screen.getByRole("button", { name: "All 7" }));
    expect(urlSearch(router)).toEqual({});
  });

  it("shows error states for the list and the summary", async () => {
    mockUseServices.mockReturnValue(servicesResult({ data: undefined, isError: true }));
    mockUseServiceSummary.mockReturnValue(summaryResult({ data: undefined, isError: true }));
    await renderServices();
    expect(screen.getByText("Failed to load services.")).toBeInTheDocument();
    expect(screen.getByText("Failed to load the service summary.")).toBeInTheDocument();
  });

  it("pages through the list", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: {
          data: GROUPS,
          pagination: { page: 1, page_size: 50, total_items: 120, total_pages: 3 },
        },
      }),
    );
    await renderServices();

    await click(screen.getByRole("button", { name: /next/i }));
    expect(lastListParams().page).toBe(2);

    // Changing a filter returns to the first page.
    await click(screen.getByRole("button", { name: "On one host 4" }));
    expect(lastListParams().page).toBe(1);
  });
});

// ── URL state (#1419, #1420) ──────────────────────────────────────────────────

describe("ServicesPage URL state", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("reads filters, sort and page from the URL", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: GROUPS, pagination: { page: 2, page_size: 50, total_items: 120, total_pages: 3 } },
      }),
    );
    const { router } = await renderServices(
      `/services?q=nginx&service=http&product=nginx&version=1.2&port=8080&protocol=tcp` +
        `&network=${NET_1}&attention=cleartext&sort=last_seen&order=asc&page=2`,
    );
    expect(screen.getByLabelText("Search services")).toHaveValue("nginx");
    expect(screen.getByRole("button", { name: "Remove filter Service: http" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Remove filter Product: nginx" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Remove filter Version: 1.2" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Remove filter Port: 8080" })).toBeVisible();
    expect(screen.getByLabelText("Filter by protocol")).toHaveValue("tcp");
    expect(screen.getByLabelText("Filter by network")).toHaveValue(NET_1);
    expect(screen.getByRole("button", { name: /^Not encrypted/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(lastListParams()).toEqual({
      network_id: NET_1,
      port: 8080,
      protocol: "tcp",
      search: "nginx",
      service: "http",
      product: "nginx",
      version: "1.2",
      attention: "cleartext",
      sort_by: "last_seen",
      sort_order: "asc",
      page: 2,
      page_size: 50,
    });
    expect(urlSearch(router)).toMatchObject({ sort: "last_seen", order: "asc", page: 2 });
  });

  it("falls back to the defaults for invalid values in the URL", async () => {
    await renderServices(
      "/services?protocol=icmp&network=not-an-id&attention=boring&sort=password&order=up&page=0&size=51",
    );
    expect(lastListParams()).toMatchObject({
      network_id: undefined,
      protocol: undefined,
      attention: undefined,
      sort_by: "host_count",
      sort_order: "desc",
      page: 1,
      page_size: 50,
    });
  });

  it("keeps the URL empty for the default view", async () => {
    const { router } = await renderServices();
    expect(urlSearch(router)).toEqual({});
    expect(router.state.location.href).toBe("/services");
  });

  it("pushes an entry for a discrete change and Back undoes it", async () => {
    const { router } = await renderServices();
    const start = router.history.length;
    await click(screen.getByRole("button", { name: /^Not encrypted/ }));
    expect(urlSearch(router)).toEqual({ attention: "cleartext" });
    expect(router.history.length).toBe(start + 1);

    await back(router);
    expect(urlSearch(router)).toEqual({});
    expect(screen.getByRole("button", { name: /^Not encrypted/ })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    expect(lastListParams().attention).toBeUndefined();
  });

  it("writes typed text once with replace, not one entry per keystroke", async () => {
    vi.useFakeTimers();
    const { router } = await renderServices();
    const start = router.history.length;
    const input = screen.getByLabelText("Search services");
    for (const value of ["O", "Op", "Open"]) {
      await change(input, { target: { value } });
    }
    expect(urlSearch(router)).toEqual({});

    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(urlSearch(router)).toEqual({ q: "Open" });
    expect(router.history.length).toBe(start);
  });

  it("returns to page 1 and collapses the row when a filter changes", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: GROUPS, pagination: { page: 2, page_size: 50, total_items: 120, total_pages: 3 } },
      }),
    );
    const { router } = await renderServices("/services?page=2&open=telnet%7C%7C");
    expect(urlSearch(router)).toMatchObject({ page: 2, open: "telnet||" });
    await click(screen.getByRole("button", { name: "Databases 2" }));
    expect(urlSearch(router)).toEqual({ attention: "database" });
  });

  it("puts the sort in the URL, including host count and observation age", async () => {
    const { router } = await renderServices();
    await click(screen.getByRole("columnheader", { name: "Hosts" }));
    // The default sort (host count, descending) flips to ascending.
    expect(urlSearch(router)).toEqual({ sort: "host_count", order: "asc" });
    await click(screen.getByRole("columnheader", { name: "Hosts" }));
    expect(urlSearch(router)).toEqual({});

    await click(screen.getByRole("columnheader", { name: "First seen" }));
    expect(urlSearch(router)).toEqual({ sort: "first_seen", order: "desc" });
    await click(screen.getByRole("columnheader", { name: "Last seen" }));
    expect(urlSearch(router)).toEqual({ sort: "last_seen", order: "desc" });
    expect(lastListParams()).toMatchObject({ sort_by: "last_seen", sort_order: "desc" });
  });

  it("restores the page size from the URL and collapses the row on a size change", async () => {
    mockUseServices.mockImplementation((params) => servicesResult({
      data: { data: GROUPS, pagination: {
        total_items: 45, total_pages: params?.page_size === 25 ? 2 : 1,
      } },
    }));
    const { router } = await renderServices("/services?size=25&page=2&open=telnet%7C%7C");
    expect(lastListParams()).toMatchObject({ page: 2, page_size: 25 });
    const size = screen.getByLabelText("Rows per page");
    await change(size, { target: { value: "100" } });
    expect(lastListParams()).toMatchObject({ page: 1, page_size: 100 });
    expect(urlSearch(router)).toEqual({ size: 100 });
    expect(screen.getByText("Page 1 of 1")).toBeVisible();
    await change(size, { target: { value: "50" } });
    expect(urlSearch(router)).toEqual({});
    await back(router);
    expect(lastListParams()).toMatchObject({ page: 1, page_size: 100 });
  });

  it("puts the page in the URL", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: GROUPS, pagination: { page: 1, page_size: 50, total_items: 120, total_pages: 3 } },
      }),
    );
    const { router } = await renderServices();
    await click(screen.getByRole("button", { name: /next/i }));
    expect(urlSearch(router)).toEqual({ page: 2 });
  });

  it("clamps a page past the end with replace", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: GROUPS, pagination: { page: 9, page_size: 50, total_items: 120, total_pages: 3 } },
      }),
    );
    const { router } = await renderServices("/services?page=9");
    const entries = router.history.length;
    expect(urlSearch(router)).toEqual({ page: 3 });
    expect(router.history.length).toBe(entries);
    await back(router);
    // Back skips the clamped entry: there was only the one.
    expect(urlSearch(router)).toEqual({ page: 3 });
  });

  it("does not bring a removed filter back from text still being typed", async () => {
    vi.useFakeTimers();
    const { router } = await renderServices("/services?q=ssh");
    await change(screen.getByLabelText("Search services"), { target: { value: "ssh2" } });
    await click(screen.getByRole("button", { name: "Remove filter Search: ssh" }));
    expect(screen.getByLabelText("Search services")).toHaveValue("");
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(urlSearch(router)).toEqual({});
  });

  it("drops text still being typed when Back changes that field", async () => {
    vi.useFakeTimers();
    const { router } = await renderServices();
    await act(async () => {
      await router.navigate({ to: "/services", search: { q: "OpenSSH" } });
    });
    expect(urlSearch(router)).toMatchObject({ q: "OpenSSH" });

    await change(screen.getByLabelText("Search services"), { target: { value: "OpenSSH-more" } });
    await back(router);
    expect(screen.getByLabelText("Search services")).toHaveValue("");
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(urlSearch(router)).toEqual({});
    expect(screen.getByLabelText("Search services")).toHaveValue("");
  });

  // ── Expanded row ─────────────────────────────────────────────

  it("keeps the expanded row in the URL, replacing the entry", async () => {
    const { router } = await renderServices();
    const start = router.history.length;
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(urlSearch(router)).toEqual({ open: "telnet||" });
    expect(router.history.length).toBe(start);

    await click(screen.getByRole("button", { name: "Hide hosts running telnet" }));
    expect(urlSearch(router)).toEqual({});
  });

  it("opens the row named in the URL", async () => {
    await renderServices("/services?open=ssh%7COpenSSH%7C9.6p1");
    expect(
      screen.getByRole("table", { name: "Hosts running ssh" }),
    ).toBeInTheDocument();
  });

  it("restores filters and the expanded row when Back returns from a host", async () => {
    const { router } = await renderServices("/services?attention=cleartext&sort=service&order=asc");
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    const hosts = screen.getByRole("table", { name: "Hosts running telnet" });
    await click(within(hosts).getByRole("link", { name: "10.0.0.5" }));
    expect(router.state.location.pathname).toBe("/hosts");
    expect(screen.getByText("Hosts page")).toBeInTheDocument();

    await back(router);
    expect(router.state.location.pathname).toBe("/services");
    expect(urlSearch(router)).toEqual({
      attention: "cleartext",
      sort: "service",
      order: "asc",
      open: "telnet||",
    });
    expect(screen.getByRole("table", { name: "Hosts running telnet" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^Not encrypted/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(lastListParams()).toMatchObject({ attention: "cleartext", sort_by: "service" });
  });

  // ── Chips and explanations ───────────────────────────────────

  it("shows each filter as a chip and removes one at a time", async () => {
    const { router } = await renderServices(
      `/services?service=ssh&port=22&protocol=udp&network=${NET_1}&attention=new`,
    );
    const chips = within(screen.getByRole("list", { name: "Active filters" }));
    expect(chips.getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "Service: ssh",
      "Port: 22",
      "Protocol: UDP",
      "Network: LAN",
    ]);

    await click(chips.getByRole("button", { name: "Remove filter Port: 22" }));
    expect(urlSearch(router)).toEqual({
      service: "ssh",
      protocol: "udp",
      network: NET_1,
      attention: "new",
    });
    expect(screen.queryByRole("button", { name: "Remove filter Port: 22" })).not.toBeInTheDocument();
    expect(lastListParams().port).toBeUndefined();

    await click(screen.getByRole("button", { name: "All 7" }));
    expect(lastListParams().attention).toBeUndefined();
    expect(chips.queryByText("New this week")).not.toBeInTheDocument();
  });

  it("shows no chips without filters", async () => {
    await renderServices();
    expect(screen.queryByRole("list", { name: "Active filters" })).not.toBeInTheDocument();
  });

  it("clears every filter at once, including text not yet committed", async () => {
    vi.useFakeTimers();
    const { router } = await renderServices("/services?service=ssh&attention=new");
    await change(screen.getByLabelText("Search services"), { target: { value: "Open" } });
    await click(screen.getByRole("button", { name: "Clear filters" }));
    expect(urlSearch(router)).toEqual({});
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    // The text that was still being typed does not come back.
    expect(urlSearch(router)).toEqual({});
    expect(screen.getByLabelText("Search services")).toHaveValue("");
  });

  it("explains only the selected label", async () => {
    await renderServices();
    expect(screen.queryByText(/Programs that run in two or more versions/)).not.toBeInTheDocument();
    await click(screen.getByRole("button", { name: "Several versions 1" }));
    expect(screen.getByText(/Programs that run in two or more versions/)).toBeVisible();
    expect(screen.queryByText(/Service names that run on exactly one host/)).not.toBeInTheDocument();
    await click(screen.getByRole("button", { name: "All 7" }));
    expect(screen.queryByText(/Programs that run in two or more versions/)).not.toBeInTheDocument();
  });

  it("links an expanded row to the hosts with its ports open", async () => {
    const { router } = await renderServices();
    await click(screen.getByRole("button", { name: "Show hosts running ssh OpenSSH 9.6p1" }));
    const link = screen.getByRole("link", { name: "View hosts with ports 22, 2222 open" });
    await click(link);

    expect(router.state.location.pathname).toBe("/hosts");
    const filter = (urlSearch(router) as { filter?: string }).filter;
    expect(deserializeFilter(filter)).toEqual({
      op: "OR",
      conditions: [
        { field: "open_port", cmp: "is", value: "22" },
        { field: "open_port", cmp: "is", value: "2222" },
      ],
    });
  });

  it("names a single port in the link", async () => {
    await renderServices();
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.getByRole("link", { name: "View hosts with port 23 open" })).toBeInTheDocument();
    // The limit is stated on the page, not only in a tooltip.
    expect(screen.getByText(/port number only: any product or protocol/)).toBeVisible();
  });

  it("offers no link when the group has no ports", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: {
          data: [{ ...GROUPS[1], ports: [] }],
          pagination: { total_items: 1, total_pages: 1 },
        },
      }),
    );
    await renderServices();
    await click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.queryByRole("link", { name: /View hosts with/ })).not.toBeInTheDocument();
  });

  // ── Export ───────────────────────────────────────────────────

  describe("export", () => {
    const hrefSetter = vi.fn();
    let originalLocation: PropertyDescriptor | undefined;

    beforeEach(() => {
      originalLocation = Object.getOwnPropertyDescriptor(window, "location");
      Object.defineProperty(window, "location", {
        configurable: true,
        value: {
          ...window.location,
          get href() {
            return "http://localhost/";
          },
          set href(url: string) {
            hrefSetter(url);
          },
        },
      });
    });
    afterEach(() => {
      if (originalLocation) Object.defineProperty(window, "location", originalLocation);
      hrefSetter.mockClear();
    });

    it("exports with the filters and the sort of the list", async () => {
      await renderServices(
        `/services?service=ssh&port=22&protocol=tcp&network=${NET_1}&attention=new&sort=last_seen&order=asc&q=open`,
      );
      await click(screen.getByRole("button", { name: "More" }));
      await click(screen.getByRole("menuitem", { name: "Export CSV" }));

      const url = new URL(hrefSetter.mock.calls.at(-1)?.[0] as string, "http://localhost");
      expect(url.pathname).toBe("/api/v1/services/export");
      expect(Object.fromEntries(url.searchParams)).toEqual({
        format: "csv",
        service: "ssh",
        port: "22",
        protocol: "tcp",
        network_id: NET_1,
        attention: "new",
        sort_by: "last_seen",
        sort_order: "asc",
        search: "open",
      });
    });

    it("exports everything, in the default order, without filters", async () => {
      await renderServices();
      await click(screen.getByRole("button", { name: "More" }));
      await click(screen.getByRole("menuitem", { name: "Export CSV" }));
      const url = new URL(hrefSetter.mock.calls.at(-1)?.[0] as string, "http://localhost");
      expect(Object.fromEntries(url.searchParams)).toEqual({
        format: "csv",
        sort_by: "host_count",
        sort_order: "desc",
      });
    });

    it("offers no export while the port filter is invalid", async () => {
      await renderServices("/services?port=abc");
      expect(screen.queryByRole("button", { name: "More" })).not.toBeInTheDocument();
    });
  });
});
