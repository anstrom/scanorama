import { screen, fireEvent, within, act } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { renderWithRouter } from "../test/utils";
import { ServicesPage } from "./services";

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
  },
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
    hostname: "nas",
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
    data: { data: [{ id: "net-1", name: "LAN", cidr: "10.0.0.0/24" }] },
  } as unknown as ReturnType<typeof useNetworks>);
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
    await renderWithRouter(<ServicesPage />);
    const table = screen.getByRole("table", { name: "Services" });

    const ssh = within(table).getByRole("button", {
      name: "Show hosts running ssh OpenSSH 9.6p1",
    });
    const row = ssh.closest("tr") as HTMLElement;
    expect(within(row).getByText("OpenSSH")).toBeInTheDocument();
    expect(within(row).getByText("9.6p1")).toBeInTheDocument();
    expect(within(row).getByText("22/tcp, 2222/tcp")).toBeInTheDocument();
    expect(within(row).getByText("3")).toBeInTheDocument();
    expect(within(row).getByText("Version spread")).toBeInTheDocument();

    const telnet = within(table)
      .getByRole("button", { name: "Show hosts running telnet" })
      .closest("tr") as HTMLElement;
    expect(within(telnet).getByText("Cleartext access")).toBeInTheDocument();
    expect(within(telnet).getByText("Single host")).toBeInTheDocument();
    expect(within(telnet).getByText("New in 7 days")).toBeInTheDocument();
    expect(screen.getByText("2 entries")).toBeInTheDocument();
  });

  it("renders the column headers", async () => {
    await renderWithRouter(<ServicesPage />);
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
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByText("Open ports")).toBeInTheDocument();
    expect(screen.getByText("80")).toBeInTheDocument();
    expect(screen.getByText("36")).toBeInTheDocument();
    expect(screen.getByText("15")).toBeInTheDocument();
    expect(screen.getByText("9")).toBeInTheDocument();

    const attention = screen.getByRole("group", { name: "Attention filters" });
    expect(
      within(attention).getByRole("button", { name: "Cleartext access 1" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "Databases 2" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "Single host 4" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "New in 7 days 3" }),
    ).toBeInTheDocument();
    expect(
      within(attention).getByRole("button", { name: "Version spread 5" }),
    ).toBeInTheDocument();
  });

  it("requests the default order and no filters at first", async () => {
    await renderWithRouter(<ServicesPage />);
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

  it("toggles an attention filter", async () => {
    await renderWithRouter(<ServicesPage />);
    const button = screen.getByRole("button", { name: "Cleartext access 1" });

    fireEvent.click(button);
    expect(lastListParams().attention).toBe("cleartext");
    expect(button).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(button);
    expect(lastListParams().attention).toBeUndefined();
    expect(button).toHaveAttribute("aria-pressed", "false");
  });

  it("applies protocol and network to the list and the summary", async () => {
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByRole("option", { name: "LAN (10.0.0.0/24)" })).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Filter by network"), {
      target: { value: "net-1" },
    });
    fireEvent.change(screen.getByLabelText("Filter by protocol"), {
      target: { value: "udp" },
    });

    expect(lastListParams()).toMatchObject({ network_id: "net-1", protocol: "udp" });
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[0]).toEqual({
      network_id: "net-1",
      port: undefined,
      protocol: "udp",
    });
  });

  it("pages through the networks and keeps an off-page selection", async () => {
    mockUseNetworks.mockImplementation(((params: { page?: number }) => ({
      data: {
        data:
          params.page === 2
            ? [{ id: "net-2", name: "DMZ", cidr: "10.9.0.0/24" }]
            : [{ id: "net-1", name: "LAN", cidr: "10.0.0.0/24" }],
        pagination: { total_pages: 2 },
      },
    })) as unknown as typeof useNetworks);
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByText("Networks 1/2")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Earlier networks" })).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Filter by network"), {
      target: { value: "net-1" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Later networks" }));

    expect(screen.getByText("Networks 2/2")).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "DMZ (10.9.0.0/24)" })).toBeInTheDocument();
    // The chosen network is still selected and still filters the list.
    expect(screen.getByLabelText("Filter by network")).toHaveValue("net-1");
    expect(screen.getByRole("option", { name: "LAN (10.0.0.0/24)" })).toBeInTheDocument();
    expect(lastListParams().network_id).toBe("net-1");
  });

  it("shows no network pager for a single page", async () => {
    await renderWithRouter(<ServicesPage />);
    expect(screen.queryByRole("button", { name: "Later networks" })).not.toBeInTheDocument();
  });

  it("debounces the text filters and sends a valid port as a number", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);

    fireEvent.change(screen.getByLabelText("Search services"), {
      target: { value: " nginx " },
    });
    fireEvent.change(screen.getByLabelText("Filter by product"), {
      target: { value: "OpenSSH" },
    });
    fireEvent.change(screen.getByLabelText("Filter by port"), {
      target: { value: "22" },
    });
    expect(lastListParams().search).toBeUndefined();

    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(lastListParams()).toMatchObject({
      search: "nginx",
      product: "OpenSSH",
      port: 22,
    });
  });

  it("marks an invalid port and does not send it", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    const input = screen.getByLabelText("Filter by port");

    fireEvent.change(input, { target: { value: "70000" } });
    await act(async () => {
      vi.advanceTimersByTime(300);
    });

    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(lastListParams().port).toBeUndefined();
  });

  it.each(["0", "65536", "99999", "abc"])(
    "shows an invalid-port state instead of the list for %s",
    async (value) => {
      vi.useFakeTimers();
      await renderWithRouter(<ServicesPage />);
      fireEvent.change(screen.getByLabelText("Filter by port"), {
        target: { value },
      });
      await act(async () => {
        vi.advanceTimersByTime(300);
      });
      expect(screen.getByRole("alert")).toHaveTextContent(/1 to 65535/);
      expect(screen.getByText(/Invalid port filter/)).toBeInTheDocument();
      expect(
        within(screen.getByRole("table", { name: "Services" })).queryByText(
          "OpenSSH",
        ),
      ).not.toBeInTheDocument();
      expect(
        screen.queryByText("No services match the current filters."),
      ).not.toBeInTheDocument();
    },
  );

  it("hides counts, pager, stat cards and version spread while the port is invalid", async () => {
    vi.useFakeTimers();
    mockUseServices.mockReturnValue(
      servicesResult({
        data: {
          data: GROUPS,
          pagination: { page: 1, page_size: 50, total_items: 120, total_pages: 3 },
        },
      }),
    );
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByText("120 entries")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Filter by port"), {
      target: { value: "70000" },
    });
    expect(screen.queryByText("120 entries")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /next/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Version spread" })).not.toBeInTheDocument();
    expect(screen.queryByText("80")).not.toBeInTheDocument();
    // Both queries are disabled while the port is invalid.
    expect(mockUseServices.mock.calls.at(-1)?.[1]).toBe(false);
    expect(mockUseServiceSummary.mock.calls.at(-1)?.[1]).toBe(false);
  });

  it.each(["1", "65535"])("accepts port %s as a valid filter", async (value) => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    fireEvent.change(screen.getByLabelText("Filter by port"), {
      target: { value },
    });
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(lastListParams().port).toBe(Number(value));
  });

  it("replaces a conflicting attention filter and search on a version drill-down", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    fireEvent.click(screen.getByRole("button", { name: /^Single host/ }));
    fireEvent.change(screen.getByLabelText("Search services"), {
      target: { value: "nginx" },
    });
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(lastListParams().attention).toBe("single_host");

    const strip = screen.getByRole("region", { name: "Version spread" });
    fireEvent.click(within(strip).getByRole("button", { name: /7\.4p1/ }));
    await act(async () => {
      vi.advanceTimersByTime(300);
    });

    expect(lastListParams()).toMatchObject({
      version: "7.4p1",
      attention: undefined,
      search: undefined,
    });
    expect(screen.getByRole("status")).toHaveTextContent(
      /Cleared the "Single host" attention filter and search/,
    );
  });

  it("keeps the status region mounted and drops a stale drill-down notice", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByRole("status")).toHaveTextContent("");
    fireEvent.click(screen.getByRole("button", { name: /^Single host/ }));
    const strip = screen.getByRole("region", { name: "Version spread" });
    fireEvent.click(within(strip).getByRole("button", { name: /7\.4p1/ }));
    expect(screen.getByRole("status")).toHaveTextContent(/Cleared the/);

    fireEvent.click(screen.getByRole("button", { name: /^New in 7 days/ }));
    expect(screen.getByRole("status")).toHaveTextContent("");

    fireEvent.click(screen.getByRole("button", { name: /^Single host/ }));
    fireEvent.click(within(strip).getByRole("button", { name: /9\.6p1/ }));
    expect(screen.getByRole("status")).toHaveTextContent(/Cleared the/);
    fireEvent.change(screen.getByLabelText("Search services"), {
      target: { value: "x" },
    });
    expect(screen.getByRole("status")).toHaveTextContent("");
  });

  it("does not clear the version spread attention filter on a drill-down", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    fireEvent.click(screen.getByRole("button", { name: /^Version spread/ }));
    const strip = screen.getByRole("region", { name: "Version spread" });
    fireEvent.click(within(strip).getByRole("button", { name: /7\.4p1/ }));
    await act(async () => {
      vi.advanceTimersByTime(300);
    });
    expect(lastListParams().attention).toBe("version_spread");
    expect(screen.getByRole("status")).toHaveTextContent("");
  });

  it("sorts by a clicked column and flips the order on a second click", async () => {
    await renderWithRouter(<ServicesPage />);

    fireEvent.click(screen.getByRole("columnheader", { name: "Service" }));
    expect(lastListParams()).toMatchObject({ sort_by: "service", sort_order: "asc" });

    fireEvent.click(screen.getByRole("columnheader", { name: "Service" }));
    expect(lastListParams()).toMatchObject({ sort_by: "service", sort_order: "desc" });

    fireEvent.click(screen.getByRole("columnheader", { name: "Last seen" }));
    expect(lastListParams()).toMatchObject({ sort_by: "last_seen", sort_order: "desc" });
  });

  it("expands a row into the hosts running that exact group", async () => {
    await renderWithRouter(<ServicesPage />);
    expect(mockUseServiceHosts).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Show hosts running telnet" }));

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
    expect(within(hosts).getByText("nas")).toBeInTheDocument();
    expect(within(hosts).getByText("22/tcp")).toBeInTheDocument();
    expect(within(hosts).getByText("SSH OpenSSH_9.6p1")).toBeInTheDocument();
    expect(within(hosts).getByText("(down)")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Hide hosts running telnet" }));
    expect(screen.queryByRole("table", { name: "Hosts running telnet" })).not.toBeInTheDocument();
  });

  it("shows loading, error and empty states for the expanded hosts", async () => {
    mockUseServiceHosts.mockReturnValue(hostsResult({ data: undefined, isLoading: true }));
    await renderWithRouter(<ServicesPage />);
    fireEvent.click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.getByLabelText("Loading hosts")).toBeInTheDocument();

    mockUseServiceHosts.mockReturnValue(hostsResult({ data: undefined, isError: true }));
    fireEvent.click(screen.getByRole("button", { name: "Show hosts running ssh OpenSSH 9.6p1" }));
    expect(
      screen.getByText("Failed to load the hosts for this service."),
    ).toBeInTheDocument();

    mockUseServiceHosts.mockReturnValue(
      hostsResult({ data: { data: [], pagination: { total_items: 0 } } }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Show hosts running telnet" }));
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
    await renderWithRouter(<ServicesPage />);
    fireEvent.click(screen.getByRole("button", { name: "Show hosts running telnet" }));
    expect(screen.getByText("Showing the first 2 of 240 ports.")).toBeInTheDocument();
  });

  it("lists the version spread oldest first and filters on a clicked version", async () => {
    vi.useFakeTimers();
    await renderWithRouter(<ServicesPage />);
    const strip = screen.getByRole("region", { name: "Version spread" });
    expect(within(strip).getByText("ssh · 3 versions on 6 hosts")).toBeInTheDocument();
    const chips = within(strip)
      .getAllByRole("button")
      .map((b) => b.textContent);
    expect(chips).toEqual(["7.4p1×1", "9.6p1×3", "10.2p1×2"]);

    fireEvent.click(within(strip).getByRole("button", { name: /7\.4p1/ }));
    await act(async () => {
      vi.advanceTimersByTime(300);
    });

    expect(lastListParams()).toMatchObject({
      service: "ssh",
      product: "OpenSSH",
      version: "7.4p1",
    });
    expect(screen.getByLabelText("Filter by version")).toHaveValue("7.4p1");
  });

  it("hides the version spread when no product has one", async () => {
    mockUseServiceSummary.mockReturnValue(
      summaryResult({ data: { ...SUMMARY, version_spread: [] } }),
    );
    await renderWithRouter(<ServicesPage />);
    expect(screen.queryByRole("region", { name: "Version spread" })).not.toBeInTheDocument();
  });

  it("shows skeletons while the list and the summary load", async () => {
    mockUseServices.mockReturnValue(servicesResult({ data: undefined, isLoading: true }));
    mockUseServiceSummary.mockReturnValue(summaryResult({ data: undefined, isLoading: true }));
    const { container } = await renderWithRouter(<ServicesPage />);
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(8);
    expect(screen.queryByText("telnet")).not.toBeInTheDocument();
    expect(screen.queryByText("Open ports")).not.toBeInTheDocument();
  });

  it("shows the empty state when nothing is open", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({
        data: { data: [], pagination: { total_items: 0, total_pages: 0 } },
      }),
    );
    await renderWithRouter(<ServicesPage />);
    expect(
      screen.getByText("No open services recorded yet. Run a scan to fill the inventory."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/entries/)).not.toBeInTheDocument();
  });

  it("shows the filtered empty state and clears the filters", async () => {
    mockUseServices.mockReturnValue(
      servicesResult({ data: { data: [], pagination: { total_items: 0 } } }),
    );
    await renderWithRouter(<ServicesPage />);
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Databases 2" }));
    fireEvent.change(screen.getByLabelText("Filter by service name"), {
      target: { value: "mysql" },
    });
    expect(screen.getByText("No services match the current filters.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(screen.getByLabelText("Filter by service name")).toHaveValue("");
    expect(lastListParams().attention).toBeUndefined();
    expect(screen.queryByRole("button", { name: "Clear filters" })).not.toBeInTheDocument();
  });

  it("shows error states for the list and the summary", async () => {
    mockUseServices.mockReturnValue(servicesResult({ data: undefined, isError: true }));
    mockUseServiceSummary.mockReturnValue(summaryResult({ data: undefined, isError: true }));
    await renderWithRouter(<ServicesPage />);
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
    await renderWithRouter(<ServicesPage />);
    expect(screen.getByText("120 entries")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /next/i }));
    expect(lastListParams().page).toBe(2);

    // Changing a filter returns to the first page.
    fireEvent.click(screen.getByRole("button", { name: "Single host 4" }));
    expect(lastListParams().page).toBe(1);
  });
});
