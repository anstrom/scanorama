import { act, screen, fireEvent, waitFor } from "@testing-library/react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderWithRouter } from "../test/utils";
import { deserializeFilter, openPortHostsFilter } from "../lib/filter-expr";
import { PortsPage } from "./ports";

vi.mock("../api/hooks/use-ports", () => ({
  usePorts: vi.fn(),
  usePortCategories: vi.fn(),
  usePortHostCounts: vi.fn(),
}));

import {
  usePorts,
  usePortCategories,
  usePortHostCounts,
} from "../api/hooks/use-ports";

const mockUsePorts = vi.mocked(usePorts);
const mockUsePortCategories = vi.mocked(usePortCategories);
const mockUsePortHostCounts = vi.mocked(usePortHostCounts);

const PORTS = [
  {
    port: 22,
    protocol: "tcp",
    service: "ssh",
    description: "Secure Shell",
    category: "remote",
    os_families: ["linux", "macos"],
    is_standard: true,
  },
  {
    port: 53,
    protocol: "udp",
    service: "dns",
    description: "Domain Name System",
    category: "network",
    os_families: [],
    is_standard: true,
  },
];

function portsResult(overrides: Record<string, unknown> = {}) {
  return {
    data: {
      ports: PORTS,
      total: 1973,
      page: 1,
      page_size: 50,
      total_pages: 4,
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof usePorts>;
}

function setupDefaultMocks() {
  mockUsePorts.mockReturnValue(portsResult());
  mockUsePortCategories.mockReturnValue({
    data: ["camera", "network", "remote", "smart-home"],
  } as unknown as ReturnType<typeof usePortCategories>);
  mockUsePortHostCounts.mockReturnValue({
    data: [{ port: 22, protocol: "tcp", count: 5 }],
  } as unknown as ReturnType<typeof usePortHostCounts>);
}

describe("PortsPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
  });

  it("renders port rows with service, description and host count", async () => {
    await renderWithRouter(<PortsPage />);
    expect(screen.getByText("ssh")).toBeInTheDocument();
    expect(screen.getByText("Secure Shell")).toBeInTheDocument();
    expect(screen.getByText("linux, macos")).toBeInTheDocument();
    expect(screen.getByText("dns")).toBeInTheDocument();
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(screen.getByText("1,973 entries")).toBeInTheDocument();
  });

  it("trims the debounced search and treats whitespace as empty", async () => {
    await renderWithRouter(<PortsPage />);
    const input = screen.getByLabelText("Search ports");
    for (const search of ["ssh", ""]) {
      fireEvent.change(input, { target: { value: `  ${search}  ` } });
      await waitFor(() => expect(mockUsePorts).toHaveBeenLastCalledWith(
        expect.objectContaining({ search }),
      ));
    }
    expect(screen.queryByText("Clear filters")).toBeNull();
  });

  it("keeps the list clear when a pending search would have fired", async () => {
    await renderWithRouter(<PortsPage />);
    vi.useFakeTimers();
    try {
      const input = screen.getByLabelText("Search ports");
      fireEvent.change(input, { target: { value: "ssh" } });
      fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
      fireEvent.click(screen.getByLabelText("Next page"));
      act(() => {
        vi.advanceTimersByTime(500);
      });

      expect(input).toHaveValue("");
      expect(screen.getByText("Page 2 of 4")).toBeVisible();
      expect(mockUsePorts).toHaveBeenLastCalledWith(
        expect.objectContaining({ search: "", page: 2 }),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("sorts supported columns in both directions and returns to page one", async () => {
    await renderWithRouter(<PortsPage />);
    for (const [name, column] of [
      ["Service", "service"], ["Category", "category"], ["Proto", "protocol"], ["Port", "port"],
    ]) {
      const header = screen.getByRole("columnheader", { name });
      fireEvent.click(screen.getByLabelText("Next page"));
      fireEvent.click(header);
      expect(header).toHaveAttribute("aria-sort", "ascending");
      expect(mockUsePorts).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort_by: column, sort_order: "asc", page: 1 }),
      );
      fireEvent.keyDown(header, { key: "Enter" });
      expect(header).toHaveAttribute("aria-sort", "descending");
      expect(mockUsePorts).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort_by: column, sort_order: "desc" }),
      );
    }
    expect(screen.getByText("Description")).not.toHaveAttribute("aria-sort");
  });

  it("keeps acronym casing in category options and badges", async () => {
    mockUsePortCategories.mockReturnValue({
      data: ["iot", "voip"],
    } as ReturnType<typeof usePortCategories>);
    mockUsePorts.mockReturnValue(portsResult({ data: {
      ports: PORTS.map((p, i) => ({ ...p, category: i ? "iot" : "voip" })),
    } }));
    await renderWithRouter(<PortsPage />);
    for (const name of ["IoT", "VoIP"]) expect(screen.getAllByText(name)).toHaveLength(2);
  });

  it("renders all column headers", async () => {
    await renderWithRouter(<PortsPage />);
    for (const name of [
      "Port",
      "Proto",
      "Service",
      "Description",
      "Category",
      "OS Families",
      "In your network",
    ]) {
      expect(screen.getByRole("columnheader", { name })).toBeInTheDocument();
    }
  });

  it("shows skeleton rows while loading", async () => {
    mockUsePorts.mockReturnValue(
      portsResult({ data: undefined, isLoading: true }),
    );
    const { container } = await renderWithRouter(<PortsPage />);
    expect(container.querySelectorAll(".animate-pulse").length).toBeGreaterThan(
      0,
    );
    expect(screen.queryByText("ssh")).not.toBeInTheDocument();
  });

  it("shows the empty state when there are no ports", async () => {
    mockUsePorts.mockReturnValue(
      portsResult({
        data: { ports: null, total: 0, page: 1, page_size: 50, total_pages: 1 },
      }),
    );
    await renderWithRouter(<PortsPage />);
    expect(screen.getByText("No port definitions found.")).toBeInTheDocument();
  });

  it("shows the filtered empty state and clears filters", async () => {
    mockUsePorts.mockReturnValue(
      portsResult({
        data: { ports: [], total: 0, page: 1, page_size: 50, total_pages: 1 },
      }),
    );
    await renderWithRouter(<PortsPage />);
    fireEvent.change(screen.getByLabelText("Filter by protocol"), {
      target: { value: "udp" },
    });
    expect(
      screen.getByText("No ports match the current filters."),
    ).toBeInTheDocument();
    expect(mockUsePorts).toHaveBeenLastCalledWith(
      expect.objectContaining({ protocol: "udp", page: 1 }),
    );

    fireEvent.click(screen.getByRole("button", { name: /clear filters/i }));
    expect(mockUsePorts).toHaveBeenLastCalledWith(
      expect.objectContaining({ protocol: "", category: "", search: "" }),
    );
  });

  it("requests page one at the new size after paging forward", async () => {
    await renderWithRouter(<PortsPage />);
    expect(screen.getByText("Page 1 of 4")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockUsePorts).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 2, page_size: 50 }),
    );
    fireEvent.change(screen.getByLabelText("Rows per page"), { target: { value: "100" } });
    expect(mockUsePorts).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, page_size: 100 }),
    );
  });

  it("hides pagination when there is a single page", async () => {
    mockUsePorts.mockReturnValue(
      portsResult({
        data: { ports: PORTS, total: 2, page: 1, page_size: 50, total_pages: 1 },
      }),
    );
    await renderWithRouter(<PortsPage />);
    expect(
      screen.queryByRole("button", { name: "Next page" }),
    ).not.toBeInTheDocument();
  });

  it("explains what the catalog is used for", async () => {
    await renderWithRouter(<PortsPage />);
    expect(
      screen.getByText(/name services when a banner is not recognized/),
    ).toBeInTheDocument();
    expect(screen.getByText(/OS-typical ports to smart scans/)).toBeInTheDocument();
  });

  it("lists new categories in the filter", async () => {
    await renderWithRouter(<PortsPage />);
    expect(screen.getByRole("option", { name: "Smart-home" })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "Camera" })).toBeInTheDocument();
  });

  it("shows an error state when the catalog fails to load", async () => {
    mockUsePorts.mockReturnValue(
      portsResult({ data: undefined, isError: true }),
    );
    await renderWithRouter(<PortsPage />);
    expect(
      screen.getByText("Failed to load port definitions."),
    ).toBeInTheDocument();
  });

  it("links a non-zero host count to a hosts query for that port", async () => {
    await renderWithRouter(<PortsPage />);
    const href = screen.getByRole("link", { name: "5" }).getAttribute("href") ?? "";
    expect(href).toContain("/hosts");
    const encoded = new URL(href, "http://x").searchParams.get("filter") ?? "";
    expect(deserializeFilter(encoded)).toEqual({
      op: "AND",
      conditions: [{ field: "open_port", cmp: "is", value: "22" }],
    });
  });

  it("does not link a zero host count", async () => {
    await renderWithRouter(<PortsPage />);
    // Only 22/tcp has hosts; 53/udp renders a dash, not a link.
    expect(screen.getAllByRole("link")).toHaveLength(1);
  });

  it("builds a filter that round-trips through the hosts page decoder", () => {
    expect(deserializeFilter(openPortHostsFilter(554))).toEqual({
      op: "AND",
      conditions: [{ field: "open_port", cmp: "is", value: "554" }],
    });
  });
});
