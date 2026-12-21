import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAddressReviews, useDevices } from "../api/hooks/use-devices";
import { useHosts } from "../api/hooks/use-hosts";
import { parseFilterParam } from "../lib/filter-expr";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { renderWithRouter } from "../test/utils";
import { DeviceInventoryPage } from "./device-inventory";

vi.mock("../api/hooks/use-devices", () => ({
  useDevices: vi.fn(),
  useAddressReviews: vi.fn(),
}));
vi.mock("../api/hooks/use-hosts", () => ({ useHosts: vi.fn() }));

const laptop = { id: "d1", name: "Laptop", host_count: 2, mac_count: 3 };
const printer = { id: "d2", name: "Printer", host_count: 0, mac_count: 0 };

function devices(
  data?: NonNullable<ReturnType<typeof useDevices>["data"]>,
  state: "loaded" | "loading" | "error" = "loaded",
) {
  vi.mocked(useDevices).mockReturnValue({
    data,
    isLoading: state === "loading",
    isError: state === "error",
  } as ReturnType<typeof useDevices>);
}

function setupDefaultMocks() {
  devices([laptop, printer]);
  vi.mocked(useAddressReviews).mockReturnValue({
    data: { data: [], pagination: { total_items: 0 } },
  } as unknown as ReturnType<typeof useAddressReviews>);
  vi.mocked(useHosts).mockReturnValue({
    data: { data: [{ id: "one" }], pagination: { total_items: 100 } },
    isLoading: false,
    isError: false,
  } as unknown as ReturnType<typeof useHosts>);
}

describe("DeviceInventoryPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    markSessionKnown();
    setupDefaultMocks();
  });

  it("counts each device once and links its record even with no current IP", async () => {
    await renderWithRouter(<DeviceInventoryPage />);
    expect(
      screen.getByText("Identified devices").parentElement?.nextElementSibling,
    ).toHaveTextContent(/^2$/);
    const table = within(screen.getByRole("table", { name: "Devices" }));
    expect(table.getAllByRole("row")).toHaveLength(3);
    expect(table.getByRole("link", { name: /Laptop/ })).toHaveAttribute(
      "href",
      "/devices/d1",
    );
    expect(table.getByRole("link", { name: /Printer/ })).toHaveAttribute(
      "href",
      "/devices/d2",
    );
    expect(table.getByRole("row", { name: /Printer/ })).toHaveTextContent(
      "No current IP",
    );
  });

  it("distinguishes identical names by any current address or observed MAC", async () => {
    const user = userEvent.setup();
    devices([
      {
        ...printer,
        addresses: [{ address: "192.0.2.1", device_type: "router" }],
      },
      {
        ...laptop,
        name: "Printer",
        addresses: [
          { address: "192.0.2.2" },
          {
            address: "2001:db8::5",
            mac: "aa:bb:cc:11:22:33",
            vendor: "Example",
          },
        ],
      },
    ]);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.getByText("Router")).toBeInTheDocument();
    expect(screen.getByText("Example")).toBeInTheDocument();
    for (const term of ["2001:db8", "AA:BB", "Example"]) {
      const input = screen.getByRole("searchbox");
      await user.clear(input);
      await user.type(input, term);
      expect(screen.getByRole("link", { name: /Printer/ })).toHaveAttribute(
        "href",
        "/devices/d1",
      );
    }
  });

  it("displays and searches device tags, type and OS without an attached IP", async () => {
    const user = userEvent.setup();
    const classified = {
      ...printer,
      manual_device_type: "workstation",
      tags: ["portable"],
      manual_os_family: "Linux",
    };
    devices([classified, laptop]);
    await renderWithRouter(<DeviceInventoryPage />);
    const row = screen.getByRole("row", { name: /Printer/ });
    for (const term of ["Workstation", "portable", "Linux"]) {
      expect(row).toHaveTextContent(term);
      const input = screen.getByRole("searchbox");
      await user.clear(input);
      await user.type(input, term.toUpperCase());
      expect(
        screen.queryByRole("row", { name: /Laptop/ }),
      ).not.toBeInTheDocument();
      expect(screen.getByRole("row", { name: /Printer/ })).toBeInTheDocument();
    }
  });

  it("links a blank device name by ID and keeps an incomplete record as text", async () => {
    devices([
      { ...laptop, name: "  " },
      { ...printer, id: "" },
    ]);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(
      screen.getByRole("link", { name: /Unnamed device/ }),
    ).toHaveAttribute("href", "/devices/d1");
    expect(screen.getByText("Printer").closest("a")).toBeNull();
  });

  it("links to exactly the filter used for the total when all addresses are unassigned", async () => {
    devices([]);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(
      screen.getByText(/checks for named hosts every minute/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Refresh this page to see new devices/),
    ).toBeInTheDocument();
    expect(screen.getByText(/No devices identified yet/)).toBeInTheDocument();
    expect(screen.getByText("0")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: /Unassigned addresses/ });
    expect(link).toHaveTextContent("100");
    const url = new URL(link.getAttribute("href")!, "http://localhost");
    expect(url.pathname).toBe("/hosts");
    const expression = parseFilterParam(
      url.searchParams.get("filter") ?? undefined,
    );
    expect(expression).toEqual({
      op: "AND",
      conditions: [
        { field: "device_assignment", cmp: "is", value: "unassigned" },
      ],
    });
    expect(vi.mocked(useHosts).mock.calls[0]?.[0]).toEqual({
      filter: JSON.stringify(expression),
      page: 1,
      page_size: 1,
    });
  });

  it("searches across pages by name or ID and preserves the inventory totals", async () => {
    const user = userEvent.setup();
    devices([
      ...Array.from({ length: 50 }, (_, i) => ({ ...laptop, id: `id-${i}` })),
      printer,
    ]);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.queryByText("Printer")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Printer")).toBeInTheDocument();
    const input = screen.getByRole("searchbox");
    await user.type(input, "ID-45");
    expect(screen.getByRole("link", { name: /Laptop/ })).toHaveAttribute(
      "href",
      "/devices/id-45",
    );
    await user.clear(input);
    await user.type(input, "print");
    expect(screen.getByText("Printer")).toBeInTheDocument();
    await user.type(input, "x");
    expect(screen.getByText("No matching devices.")).toBeInTheDocument();
    expect(screen.getByText("51")).toBeInTheDocument();
    expect(screen.getByText("100")).toBeInTheDocument();
  });

  it("shows loading placeholders without claiming an empty inventory", async () => {
    devices(undefined, "loading");
    vi.mocked(useHosts).mockReturnValue({ isLoading: true } as ReturnType<
      typeof useHosts
    >);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(document.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.queryByText("0")).not.toBeInTheDocument();
    expect(screen.queryByText(/No devices identified/)).not.toBeInTheDocument();
  });

  it("keeps address lookup available when devices fail", async () => {
    devices(undefined, "error");
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Failed to load devices",
    );
    expect(
      screen.getByRole("link", { name: /Unassigned addresses/ }),
    ).toHaveTextContent("100");
  });

  it("keeps devices available when the address count fails", async () => {
    vi.mocked(useHosts).mockReturnValue({ isError: true } as ReturnType<
      typeof useHosts
    >);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(
      screen.getByRole("link", { name: /Unassigned addresses/ }),
    ).toHaveTextContent("Unavailable");
    expect(screen.getByText("Laptop")).toBeInTheDocument();
  });
});

describe("IP address prefix review", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
  });

  const v4 = {
    ip_address: "192.0.2.10",
    records: [
      { stored_ip: "192.0.2.10/24", host_id: "h1" },
      { stored_ip: "192.0.2.10/32", host_id: "h2", device_id: "d1" },
    ],
  };
  const v6 = {
    ip_address: "2001:db8::1",
    records: [{ stored_ip: "2001:db8::1/64", host_id: "h3", device_id: "d3" }],
  };
  function reviews(rows: (typeof v4 | typeof v6)[], total = rows.length) {
    return {
      data: {
        data: rows,
        pagination: { total_items: total, total_pages: Math.ceil(total / 5) },
      },
    } as unknown as ReturnType<typeof useAddressReviews>;
  }

  it("leaves the inventory clear when there are no affected addresses", async () => {
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.queryByText(/prefix review/i)).not.toBeInTheDocument();
  });

  it("counts IPs, links each original record and shows current device links", async () => {
    const user = userEvent.setup();
    vi.mocked(useAddressReviews).mockReturnValue(reviews([v4, v6]));
    await renderWithRouter(<DeviceInventoryPage />);
    const panel = within(
      screen.getByRole("region", { name: "IP address prefix review" }),
    );
    const toggle = panel.getByRole("button", {
      name: "2 IP addresses need prefix review",
    });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(panel.queryByRole("link")).not.toBeInTheDocument();
    await user.click(toggle);
    expect(
      panel.getByText(/Discovery and MAC enrichment skip/),
    ).toBeInTheDocument();
    expect(
      panel.getByText("2 current records share this IP"),
    ).toBeInTheDocument();
    expect(
      panel.getByText("One record has a shortened prefix"),
    ).toBeInTheDocument();
    expect(panel.getByText("Unassigned")).toBeInTheDocument();
    for (const record of [...v4.records, ...v6.records]) {
      expect(
        panel.getByRole("link", { name: record.stored_ip }),
      ).toHaveAttribute("href", "/hosts?hostId=" + record.host_id);
    }
    expect(panel.getByRole("link", { name: "Laptop" })).toHaveAttribute(
      "href",
      "/devices/d1",
    );
    expect(panel.getByRole("link", { name: "d3" })).toHaveAttribute(
      "href",
      "/devices/d3",
    );
    await user.click(toggle);
    expect(panel.queryByRole("link")).not.toBeInTheDocument();
  });

  it("keeps unassigned records visible without any devices", async () => {
    const user = userEvent.setup();
    devices([]);
    vi.mocked(useAddressReviews).mockReturnValue(
      reviews([{ ...v4, records: [v4.records[0]] }]),
    );
    await renderWithRouter(<DeviceInventoryPage />);
    await user.click(
      screen.getByRole("button", { name: "1 IP address needs prefix review" }),
    );
    expect(screen.getByText("192.0.2.10/24")).toBeInTheDocument();
  });

  it("hides the notice when all reviews clear on a later page", async () => {
    const user = userEvent.setup();
    vi.mocked(useAddressReviews).mockImplementation((page) =>
      page === 1 ? reviews([v4], 6) : reviews([], 0),
    );
    await renderWithRouter(<DeviceInventoryPage />);
    await user.click(screen.getByRole("button", { name: /6 IP addresses/ }));
    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(
      screen.queryByRole("region", { name: "IP address prefix review" }),
    ).not.toBeInTheDocument();
  });

  it("recovers when the last page clears during review", async () => {
    const user = userEvent.setup();
    vi.mocked(useAddressReviews).mockImplementation((page) =>
      page === 1 ? reviews([v4], 6) : reviews([], 1),
    );
    await renderWithRouter(<DeviceInventoryPage />);
    await user.click(screen.getByRole("button", { name: /6 IP addresses/ }));
    await user.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.queryByText("192.0.2.10/24")).not.toBeInTheDocument();
    await user.click(
      screen.getByRole("button", { name: "Return to first page" }),
    );
    expect(screen.getByText("192.0.2.10/24")).toBeInTheDocument();
  });

  it("keeps the device list usable while checking prefixes", async () => {
    vi.mocked(useAddressReviews).mockReturnValue({
      isLoading: true,
    } as ReturnType<typeof useAddressReviews>);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(document.querySelector(".animate-pulse")).toBeInTheDocument();
    expect(screen.getByText("Laptop")).toBeInTheDocument();
  });

  it("offers retry without hiding the device list", async () => {
    const user = userEvent.setup();
    const refetch = vi.fn();
    vi.mocked(useAddressReviews).mockReturnValue({
      isError: true,
      refetch,
    } as unknown as ReturnType<typeof useAddressReviews>);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.getByRole("alert")).toHaveTextContent(/Could not check/);
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
    expect(screen.getByText("Laptop")).toBeInTheDocument();
  });

  it("tells writers how to identify the first device", async () => {
    devices([]);
    await renderWithRouter(<DeviceInventoryPage />);
    const guidance = screen.getByText(/To create the first device/);
    expect(guidance).toHaveTextContent(
      "choose Identify device on its Overview",
    );
    expect(guidance).toHaveTextContent("MAC ownership does not change");
    const link = within(guidance).getByRole("link", {
      name: "unassigned address",
    });
    const url = new URL(link.getAttribute("href")!, "http://localhost");
    expect(url.pathname).toBe("/hosts");
    expect(
      parseFilterParam(url.searchParams.get("filter") ?? undefined)?.conditions,
    ).toEqual([{ field: "device_assignment", cmp: "is", value: "unassigned" }]);
  });

  it("omits identification guidance for sessions that cannot write hosts", async () => {
    markSignedIn({
      display_name: "Ada",
      auth_method: "oidc",
      role: "readonly",
    });
    devices([]);
    await renderWithRouter(<DeviceInventoryPage />);
    expect(screen.getByText(/No devices identified yet/)).toBeInTheDocument();
    expect(screen.queryByText(/To create the first device/)).toBeNull();
  });
});
