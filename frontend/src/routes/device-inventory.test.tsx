import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useDevices } from "../api/hooks/use-devices";
import { useHosts } from "../api/hooks/use-hosts";
import { parseFilterParam } from "../lib/filter-expr";
import { renderWithRouter } from "../test/utils";
import { DeviceInventoryPage } from "./device-inventory";

vi.mock("../api/hooks/use-devices", () => ({ useDevices: vi.fn() }));
vi.mock("../api/hooks/use-hosts", () => ({ useHosts: vi.fn() }));

const laptop = { id: "d1", name: "Laptop", host_count: 2, mac_count: 3 };
const printer = { id: "d2", name: "Printer", host_count: 0, mac_count: 0 };

function devices(
  data?: (typeof laptop)[],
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
  vi.mocked(useHosts).mockReturnValue({
    data: { data: [{ id: "one" }], pagination: { total_items: 100 } },
    isLoading: false,
    isError: false,
  } as unknown as ReturnType<typeof useHosts>);
}

describe("DeviceInventoryPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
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
    expect(table.getByRole("row", { name: /Laptop/ })).toHaveAccessibleName(
      /2 3$/,
    );
    expect(table.getByRole("row", { name: /Printer/ })).toHaveAccessibleName(
      /0 0$/,
    );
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
