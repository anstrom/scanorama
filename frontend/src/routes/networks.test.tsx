import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { NetworksPage } from "./networks";
import { createUrlState } from "../test/url-state";
import { ToastProvider } from "../components/toast-provider";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { expectHighlighted, refetchable, tabTo } from "../test/utils";

// ── Mock hooks ────────────────────────────────────────────────────────────────

const url = createUrlState();
const mockNavigate = url.navigate;
vi.mock("@tanstack/react-router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-router")>();
  return { ...actual, useNavigate: () => url.useNavigate(), useSearch: () => url.useSearch() };
});

vi.mock("../api/hooks/use-networks", () => ({
  useNetworks: vi.fn(),
  useNetwork: vi.fn(() => ({ data: undefined })),
  // The DNS zones section names zone scopes from it.
  useAllNetworks: () => ({ data: [], isLoading: false }),
  useNetworkExclusions: vi.fn(),
  useEnableNetwork: vi.fn(),
  useDisableNetwork: vi.fn(),
  useRenameNetwork: vi.fn(),
  useUpdateNetwork: vi.fn(),
  useDeleteNetwork: vi.fn(),
  useDeleteExclusion: vi.fn(),
  useStartNetworkDiscovery: vi.fn(),
  useNetworkDiscoveryJobs: vi.fn(),
  useStartNetworkScan: vi.fn(),
}));

vi.mock("../api/hooks/use-discovery", () => ({
  useDiscoveryJobs: vi.fn(),
  useStartDiscovery: vi.fn(),
  useStopDiscovery: vi.fn(),
  useRerunDiscovery: vi.fn(),
}));

vi.mock("../api/hooks/use-schedules", () => ({
  useSchedules: vi.fn(),
  useEnableSchedule: vi.fn(),
  useDisableSchedule: vi.fn(),
  useDeleteSchedule: vi.fn(),
  useRunSchedule: vi.fn(),
}));

const mockScheduleModalProps = vi.fn();
vi.mock("../components/create-schedule-modal", () => ({
  ScheduleFormModal: (props: {
    mode: string;
    initial?: { network_id?: string; settings?: { network_cidr?: string } };
    onClose: () => void;
  }) => {
    mockScheduleModalProps(props);
    return (
      <div role="dialog" aria-label="Schedule Form">
        <button type="button" onClick={props.onClose}>
          Close schedule modal
        </button>
      </div>
    );
  },
}));

vi.mock("../components/create-discovery-modal", () => ({
  CreateDiscoveryModal: ({ onClose }: { onClose: () => void }) => (
    <div role="dialog" aria-label="Create Discovery">
      <button type="button" onClick={onClose}>
        Close create discovery modal
      </button>
    </div>
  ),
}));

vi.mock("../components/scan-network-modal", () => ({
  ScanNetworkModal: ({ onClose }: { onClose: () => void }) => (
    <div role="dialog" aria-label="Scan Network">
      <button type="button" onClick={onClose}>
        Close scan modal
      </button>
    </div>
  ),
}));

vi.mock("../components/edit-network-modal", () => ({
  EditNetworkModal: ({ onClose }: { onClose: () => void }) => (
    <div role="dialog" aria-label="Edit Network">
      <button type="button" onClick={onClose}>
        Close edit modal
      </button>
    </div>
  ),
}));

vi.mock("../components/add-exclusion-modal", () => ({
  AddExclusionModal: ({
    onClose,
  }: {
    networkId?: string;
    onClose: () => void;
    onCreated?: () => void;
  }) => (
    <div role="dialog" aria-label="Add Exclusion">
      <button type="button" onClick={onClose}>
        Close exclusion modal
      </button>
    </div>
  ),
}));

import {
  useNetwork,
  useNetworks,
  useNetworkExclusions,
  useEnableNetwork,
  useDisableNetwork,
  useRenameNetwork,
  useUpdateNetwork,
  useDeleteNetwork,
  useDeleteExclusion,
  useStartNetworkDiscovery,
  useNetworkDiscoveryJobs,
  useStartNetworkScan,
} from "../api/hooks/use-networks";

import {
  useDiscoveryJobs,
  useStartDiscovery,
  useStopDiscovery,
  useRerunDiscovery,
} from "../api/hooks/use-discovery";

import {
  useSchedules,
  useEnableSchedule,
  useDisableSchedule,
  useDeleteSchedule,
  useRunSchedule,
} from "../api/hooks/use-schedules";

// The DNS zones section has its own tests (networks/dns-zones-section.test.tsx).
vi.mock("../api/hooks/use-dns-zones", () => ({
  useDNSZones: () => ({ data: [], isLoading: false, isError: false }),
  useDNSZoneRecords: vi.fn(),
  useCreateDNSZone: vi.fn(),
  useUpdateDNSZone: vi.fn(),
  useDeleteDNSZone: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useSyncDNSZone: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("../api/hooks/use-smart-scan", () => ({
  useSmartScanSuggestions: vi.fn(),
  useTriggerSmartScanBatch: vi.fn(),
}));

vi.mock("../components/smart-scan-preview-modal", () => ({
  BatchSmartScanPreviewModal: () => null,
}));

import {
  useSmartScanSuggestions,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";

const mockUseSmartScanSuggestions = vi.mocked(useSmartScanSuggestions);
const mockUseTriggerSmartScanBatch = vi.mocked(useTriggerSmartScanBatch);

const mockUseNetworks = vi.mocked(useNetworks);
const mockUseNetworkExclusions = vi.mocked(useNetworkExclusions);
const mockUseEnableNetwork = vi.mocked(useEnableNetwork);
const mockUseDisableNetwork = vi.mocked(useDisableNetwork);
const mockUseRenameNetwork = vi.mocked(useRenameNetwork);
const mockUseUpdateNetwork = vi.mocked(useUpdateNetwork);
const mockUseDeleteNetwork = vi.mocked(useDeleteNetwork);
const mockUseDeleteExclusion = vi.mocked(useDeleteExclusion);
const mockUseStartNetworkDiscovery = vi.mocked(useStartNetworkDiscovery);
const mockUseNetworkDiscoveryJobs = vi.mocked(useNetworkDiscoveryJobs);
const mockUseStartNetworkScan = vi.mocked(useStartNetworkScan);
const mockUseDiscoveryJobs = vi.mocked(useDiscoveryJobs);
const mockUseStartDiscovery = vi.mocked(useStartDiscovery);
const mockUseStopDiscovery = vi.mocked(useStopDiscovery);
const mockUseRerunDiscovery = vi.mocked(useRerunDiscovery);
const mockUseSchedules = vi.mocked(useSchedules);
const mockUseEnableSchedule = vi.mocked(useEnableSchedule);
const mockUseDisableSchedule = vi.mocked(useDisableSchedule);
const mockUseDeleteSchedule = vi.mocked(useDeleteSchedule);
const mockUseRunSchedule = vi.mocked(useRunSchedule);

// The networks table's latest query.
function lastNetworkTableQuery() {
  const { calls } = mockUseNetworks.mock;
  return calls[calls.length - 1][0];
}

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockNetworks = [
  {
    id: "net-1",
    name: "Office LAN",
    cidr: "192.168.1.0/24",
    is_active: true,
    host_count: 25,
    active_host_count: 20,
    discovery_method: "ping",
    scan_enabled: true,
    description: "Main office network",
    gateway_ip: "192.168.1.254",
    created_by: "admin",
    created_at: "2024-01-01T00:00:00Z",
    updated_at: "2024-06-01T00:00:00Z",
    last_discovery: new Date(Date.now() - 3_600_000).toISOString(), // 1h ago
    last_scan: undefined,
  },
  {
    id: "net-2",
    name: "DMZ",
    cidr: "10.0.0.0/8",
    is_active: false,
    host_count: 5,
    active_host_count: 2,
    discovery_method: "tcp",
    scan_enabled: false,
    description: undefined,
    created_by: "admin",
    created_at: "2024-02-01T00:00:00Z",
    updated_at: "2024-06-02T00:00:00Z",
    last_discovery: undefined,
    last_scan: undefined,
  },
  {
    id: "net-3",
    name: "Wireless",
    cidr: "172.16.0.0/16",
    is_active: true,
    host_count: undefined,
    active_host_count: undefined,
    discovery_method: "arp",
    scan_enabled: true,
    description: undefined,
    created_by: undefined,
    created_at: "2024-03-01T00:00:00Z",
    updated_at: undefined,
    last_discovery: undefined,
    last_scan: undefined,
  },
];

const mockPagination = {
  page: 1,
  page_size: 25,
  total_items: 3,
  total_pages: 1,
};

const idleMutation = {
  mutateAsync: vi.fn(),
  mutate: vi.fn(),
  isPending: false,
  isSuccess: false,
  isError: false,
};

function makeUseNetworksResult(overrides = {}) {
  return {
    data: {
      data: mockNetworks,
      pagination: mockPagination,
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useNetworks>;
}

function makeUseNetworkExclusionsResult(overrides = {}) {
  return {
    data: [],
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useNetworkExclusions>;
}

function makeUseDiscoveryJobsResult(overrides = {}) {
  return {
    data: {
      data: [],
      pagination: { page: 1, page_size: 10, total_items: 0, total_pages: 0 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useDiscoveryJobs>;
}

function makeUseNetworkDiscoveryJobsResult(overrides = {}) {
  return {
    data: {
      data: [],
      pagination: { page: 1, page_size: 10, total_items: 0, total_pages: 0 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useNetworkDiscoveryJobs>;
}

function makeUseSchedulesResult(overrides = {}) {
  return {
    data: {
      data: [],
      pagination: { page: 1, page_size: 25, total_items: 0, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useSchedules>;
}

beforeEach(() => {
  vi.clearAllMocks();
  url.reset();
  resetAuthForTests();
  markSessionKnown();
  mockUseNetworks.mockReturnValue(makeUseNetworksResult());
  mockUseNetworkExclusions.mockReturnValue(makeUseNetworkExclusionsResult());
  mockUseEnableNetwork.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useEnableNetwork>,
  );
  mockUseDisableNetwork.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDisableNetwork>,
  );
  mockUseRenameNetwork.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useRenameNetwork>,
  );
  mockUseDeleteNetwork.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDeleteNetwork>,
  );
  mockUseUpdateNetwork.mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as unknown as ReturnType<typeof useUpdateNetwork>);
  mockUseDeleteExclusion.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDeleteExclusion>,
  );
  mockUseStartNetworkDiscovery.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useStartNetworkDiscovery>,
  );
  mockUseNetworkDiscoveryJobs.mockReturnValue(
    makeUseNetworkDiscoveryJobsResult(),
  );
  mockUseStartNetworkScan.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useStartNetworkScan>,
  );
  mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult());
  mockUseStartDiscovery.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useStartDiscovery>,
  );
  mockUseStopDiscovery.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useStopDiscovery>,
  );
  mockUseRerunDiscovery.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useRerunDiscovery>,
  );
  mockUseSchedules.mockReturnValue(makeUseSchedulesResult());
  mockUseEnableSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useEnableSchedule>,
  );
  mockUseDisableSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDisableSchedule>,
  );
  mockUseDeleteSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDeleteSchedule>,
  );
  mockUseRunSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useRunSchedule>,
  );
  mockUseSmartScanSuggestions.mockReturnValue({
    data: undefined,
    isLoading: false,
  } as unknown as ReturnType<typeof useSmartScanSuggestions>);
  mockUseTriggerSmartScanBatch.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useTriggerSmartScanBatch>,
  );
});

// ── Filter controls ───────────────────────────────────────────────────────────

describe("NetworksPage — toolbar", () => {
  it("links to the full discovery history", () => {
    render(<NetworksPage />);
    expect(screen.getByRole("link", { name: /view history and compare runs/i }))
      .toHaveAttribute("href", "#/discovery");
  });


  it("renders the name search input", () => {
    render(<NetworksPage />);
    expect(
      screen.getByRole("textbox", { name: /search networks/i }),
    ).toBeInTheDocument();
  });

  it("renders the show inactive checkbox", () => {
    render(<NetworksPage />);
    expect(
      screen.getByRole("checkbox", { name: /show inactive/i }),
    ).toBeInTheDocument();
  });

  it("show inactive checkbox is unchecked by default", () => {
    render(<NetworksPage />);
    const checkbox = screen.getByRole("checkbox", { name: /show inactive/i });
    expect(checkbox).not.toBeChecked();
  });

  it("renders the Add Network button", () => {
    render(<NetworksPage />);
    expect(
      screen.getByRole("button", { name: /add network/i }),
    ).toBeInTheDocument();
  });

  it("passes show_inactive to useNetworks when checkbox is toggled", async () => {
    render(<NetworksPage />);
    const checkbox = screen.getByRole("checkbox", { name: /show inactive/i });
    await userEvent.click(checkbox);
    const lastCall = lastNetworkTableQuery();
    expect(lastCall).toHaveProperty("show_inactive", true);
  });

  it("removes show_inactive from params when checkbox is untoggled", async () => {
    render(<NetworksPage />);
    const checkbox = screen.getByRole("checkbox", { name: /show inactive/i });
    await userEvent.click(checkbox); // check
    await userEvent.click(checkbox); // uncheck
    const lastCall = lastNetworkTableQuery();
    expect(lastCall).not.toHaveProperty("show_inactive");
  });
});

// ── Loading state ─────────────────────────────────────────────────────────────

describe("NetworksPage — loading", () => {
  it("renders 8 skeleton rows when loading", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<NetworksPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThanOrEqual(8);
  });

  it("does not show 'No networks found.' while loading", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({ isLoading: true, data: undefined }),
    );
    render(<NetworksPage />);
    expect(screen.queryByText("No networks found.")).not.toBeInTheDocument();
  });
});

// ── Empty state ───────────────────────────────────────────────────────────────

describe("NetworksPage — empty state", () => {
  it("shows 'No networks found.' when the list is empty", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({
        data: {
          data: [],
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 0,
            total_pages: 0,
          },
        },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("No networks found.")).toBeInTheDocument();
  });
});

// ── Table structure ───────────────────────────────────────────────────────────

describe("NetworksPage — table structure", () => {
  it("renders all column headers", () => {
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    expect(
      networksTable.getByRole("columnheader", { name: "Name" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "CIDR" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "Hosts" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "Active" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "Discovery" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "Status" }),
    ).toBeInTheDocument();
    expect(
      networksTable.getByRole("columnheader", { name: "Last Discovery" }),
    ).toBeInTheDocument();
  });

  it("renders one data row per network", () => {
    render(<NetworksPage />);
    // networks table: 1 header row + 3 data rows
    // discovery table: 1 header row + 1 empty-state row (no jobs)
    // total rows >= 4
    const rows = screen.getAllByRole("row");
    expect(rows.length).toBeGreaterThanOrEqual(4);
  });
});

// ── Network data ──────────────────────────────────────────────────────────────

describe("NetworksPage — row data", () => {
  it("renders network names", () => {
    render(<NetworksPage />);
    expect(screen.getByText("Office LAN")).toBeInTheDocument();
    expect(screen.getByText("DMZ")).toBeInTheDocument();
    expect(screen.getByText("Wireless")).toBeInTheDocument();
  });

  it("renders CIDR blocks in monospace", () => {
    render(<NetworksPage />);
    expect(screen.getByText("192.168.1.0/24")).toBeInTheDocument();
    expect(screen.getByText("10.0.0.0/8")).toBeInTheDocument();
    expect(screen.getByText("172.16.0.0/16")).toBeInTheDocument();
  });

  it("renders host counts", () => {
    render(<NetworksPage />);
    expect(screen.getByText("25")).toBeInTheDocument(); // host_count for Office LAN
    expect(screen.getByText("5")).toBeInTheDocument(); // host_count for DMZ
  });

  it("renders active host counts", () => {
    render(<NetworksPage />);
    expect(screen.getByText("20")).toBeInTheDocument(); // active_host_count for Office LAN
    expect(screen.getByText("2")).toBeInTheDocument(); // active_host_count for DMZ
  });

  it("renders discovery method labels", () => {
    render(<NetworksPage />);
    expect(screen.getByText("Ping")).toBeInTheDocument();
    expect(screen.getByText("TCP")).toBeInTheDocument();
    expect(screen.getByText("ARP")).toBeInTheDocument();
  });

  it("renders 'active' badge for active networks", () => {
    render(<NetworksPage />);
    const badges = screen.getAllByText("active");
    expect(badges.length).toBeGreaterThanOrEqual(1);
  });

  it("renders 'inactive' badge for inactive networks", () => {
    render(<NetworksPage />);
    expect(screen.getByText("inactive")).toBeInTheDocument();
  });

  it("shows em-dash for missing host_count", () => {
    render(<NetworksPage />);
    const rows = screen.getAllByRole("row");
    // Wireless (net-3) is the 3rd data row and has no host_count
    const cells = within(rows[3]).getAllByRole("cell");
    // Hosts is index 2
    expect(cells[2]).toHaveTextContent("—");
  });

  it("shows em-dash for missing last_discovery", () => {
    render(<NetworksPage />);
    const rows = screen.getAllByRole("row");
    // DMZ (net-2) is the 2nd data row (index 2), has no last_discovery
    const cells = within(rows[2]).getAllByRole("cell");
    // Last Discovery is index 6
    expect(cells[6]).toHaveTextContent("—");
  });

  it("shows relative time for last_discovery when present", () => {
    render(<NetworksPage />);
    const rows = screen.getAllByRole("row");
    // Office LAN (net-1) is the 1st data row and has a last_discovery
    const cells = within(rows[1]).getAllByRole("cell");
    // Should contain "ago" or "just now"
    expect(cells[6].textContent).toMatch(/ago|just now/i);
  });
});

// ── Sorting ───────────────────────────────────────────────────────────────────

describe("NetworksPage — sorting", () => {
  it("asks the server for the clicked order, from the first page", async () => {
    mockUseNetworks.mockImplementation((params) =>
      makeUseNetworksResult({
        data: {
          data: mockNetworks,
          pagination: { page: params?.page ?? 1, page_size: 25, total_items: 60, total_pages: 3 },
        },
      }),
    );
    render(<NetworksPage />);
    expect(mockUseNetworks).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, sort_by: "cidr", sort_order: "asc" }),
    );

    await userEvent.click(screen.getByRole("button", { name: /next/i }));
    expect(mockUseNetworks).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2 }));

    const table = within(screen.getAllByRole("table")[0]);
    await userEvent.click(table.getByRole("columnheader", { name: "Hosts" }));
    expect(mockUseNetworks).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, sort_by: "host_count", sort_order: "asc" }),
    );
    await userEvent.click(table.getByRole("columnheader", { name: "Hosts" }));
    expect(mockUseNetworks).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, sort_by: "host_count", sort_order: "desc" }),
    );
  });

  it("keeps the order of the server's rows", () => {
    render(<NetworksPage />);
    const rows = within(screen.getAllByRole("table")[0]).getAllByRole("row").slice(1);
    expect(rows.map((row) => within(row).getAllByRole("cell")[0].textContent)).toEqual([
      "Office LAN",
      "DMZ",
      "Wireless",
    ]);
  });
});

// ── Pagination ────────────────────────────────────────────────────────────────

describe("NetworksPage — pagination", () => {
  it("requests the new size from page one and keeps the selector on a single page", async () => {
    mockUseNetworks.mockImplementation((params) => makeUseNetworksResult({
      data: {
        data: mockNetworks,
        pagination: { total_items: 40, total_pages: params?.page_size === 25 ? 2 : 1 },
      },
    }));
    render(<NetworksPage />);
    await userEvent.click(screen.getByLabelText("Next page"));
    expect(mockUseNetworks.mock.lastCall?.[0]).toMatchObject({ page: 2, page_size: 25 });
    await userEvent.selectOptions(screen.getByLabelText("Rows per page"), "100");
    expect(mockUseNetworks.mock.lastCall?.[0]).toMatchObject({ page: 1, page_size: 100 });
    expect(screen.getByLabelText("Rows per page")).toHaveValue("100");
  });

  it("falls back to the last page when the open page is gone", async () => {
    let totalPages = 2;
    mockUseNetworks.mockImplementation((params) => {
      const page = params?.page ?? 1;
      return makeUseNetworksResult({
        data: {
          data: page <= totalPages ? mockNetworks : [],
          pagination: { page, page_size: 25, total_items: totalPages * 25, total_pages: totalPages },
        },
      });
    });
    const { rerender } = render(<NetworksPage />);
    await userEvent.click(screen.getByRole("button", { name: /next/i }));
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();

    // The only row of page 2 was deleted.
    totalPages = 1;
    rerender(<NetworksPage />);
    expect(mockUseNetworks.mock.lastCall?.[0]).toMatchObject({ page: 1 });
    expect(screen.getByText(mockNetworks[0].name)).toBeInTheDocument();
  });

  it("shows pagination when there are multiple pages", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({
        data: {
          data: mockNetworks,
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 60,
            total_pages: 3,
          },
        },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("Page 1 of 3")).toBeInTheDocument();
  });

  it("does not show pagination when there is only one page", () => {
    render(<NetworksPage />);
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });

  it("does not show pagination when the list is empty", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({
        data: {
          data: [],
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 0,
            total_pages: 0,
          },
        },
      }),
    );
    render(<NetworksPage />);
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });
});

// ── Detail panel ──────────────────────────────────────────────────────────────

describe("NetworksPage — detail panel", () => {
  it("opens the detail panel when a row is clicked", async () => {
    render(<NetworksPage />);
    const row = screen.getByText("Office LAN").closest("tr")!;
    await userEvent.click(row);
    expect(
      screen.getByRole("dialog", { name: /network details/i }),
    ).toBeInTheDocument();
  });

  it("shows the network CIDR in the detail panel header", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(within(panel).getByText("192.168.1.0/24")).toBeInTheDocument();
  });

  it("shows the network description in the detail panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(within(panel).getByText("Main office network")).toBeInTheDocument();
  });

  it("shows the network's gateway IP in the detail panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(within(panel).getByText("Gateway IP")).toBeInTheDocument();
    expect(within(panel).getByText("192.168.1.254")).toBeInTheDocument();
  });

  it("closes the detail panel when the close button is clicked", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    const closeBtn = within(panel).getByRole("button", {
      name: /close panel/i,
    });
    await userEvent.click(closeBtn);
    expect(
      screen.queryByRole("dialog", { name: /network details/i }),
    ).not.toBeInTheDocument();
  });

  it("shows Enable button for inactive networks", async () => {
    render(<NetworksPage />);
    // DMZ is inactive
    await userEvent.click(screen.getByText("DMZ").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /enable/i }),
    ).toBeInTheDocument();
  });

  it("shows Disable button for active networks", async () => {
    render(<NetworksPage />);
    // Office LAN is active
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /disable/i }),
    ).toBeInTheDocument();
  });

  it("shows the Edit button in the detail panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /edit/i }),
    ).toBeInTheDocument();
  });

  it("opens EditNetworkModal when Edit is clicked", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /edit/i }));
    expect(
      screen.getByRole("dialog", { name: /edit network/i }),
    ).toBeInTheDocument();
  });

  it("shows Delete link and then confirm prompt on click", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    const deleteBtn = within(panel).getByRole("button", { name: /delete/i });
    await userEvent.click(deleteBtn);
    expect(within(panel).getByText(/delete this network\?/i)).toHaveTextContent(
      "Its schedules will be disabled and pending scans canceled. Scan history will be kept.",
    );
  });
});

// ── Scan network modal ────────────────────────────────────────────────────────

describe("NetworksPage — scan network modal", () => {
  it("shows the 'Scan hosts' button in the detail panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    ).toBeInTheDocument();
  });

  it("opens ScanNetworkModal when 'Scan hosts' is clicked", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    );
    expect(
      screen.getByRole("dialog", { name: /scan network/i }),
    ).toBeInTheDocument();
  });

  it("disables Discover, Scan hosts and Smart Scan for an inactive network", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("DMZ").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    const discover = within(panel).getByRole("button", { name: /^discover$/i });
    expect(discover).toBeDisabled();
    expect(discover).toHaveAttribute(
      "title",
      "Enable this network to run discovery",
    );
    expect(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    ).toBeDisabled();
    expect(
      within(panel).getByRole("button", { name: /smart scan/i }),
    ).toBeDisabled();
  });

  it("disables 'Run new' discovery for an inactive network", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("DMZ").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /^discoveries$/i }),
    );
    expect(
      within(panel).getByRole("button", { name: /run new/i }),
    ).toBeDisabled();
  });

  it("disables 'Run again' on past discoveries for an inactive network", async () => {
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: {
          data: [
            {
              id: "job-1",
              status: "completed",
              networks: ["10.0.0.0/8"],
              method: "tcp",
              created_at: "2024-06-01T00:00:00Z",
            },
          ],
          pagination: { page: 1, page_size: 10, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("DMZ").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /^discoveries$/i }),
    );
    expect(
      within(panel).getByRole("button", { name: /run again/i }),
    ).toBeDisabled();
  });

  it("re-enables the buttons once the open network is enabled", async () => {
    const { rerender } = render(<NetworksPage />);
    await userEvent.click(screen.getByText("DMZ").closest("tr")!);
    expect(
      within(
        screen.getByRole("dialog", { name: /network details/i }),
      ).getByRole("button", { name: /^discover$/i }),
    ).toBeDisabled();

    // Enabling refetches the list; the open panel must follow the new row.
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({
        data: {
          data: mockNetworks.map((n) =>
            n.id === "net-2" ? { ...n, is_active: true, scan_enabled: true } : n,
          ),
          pagination: mockPagination,
        },
      }),
    );
    rerender(<NetworksPage />);

    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /^discover$/i }),
    ).toBeEnabled();
    expect(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    ).toBeEnabled();
  });

  it("allows discovery but not scans when only scanning is disabled", async () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({
        data: {
          data: [{ ...mockNetworks[0], scan_enabled: false }],
          pagination: mockPagination,
        },
      }),
    );
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /^discover$/i }),
    ).toBeEnabled();
    const scan = within(panel).getByRole("button", { name: /scan hosts/i });
    expect(scan).toBeDisabled();
    expect(scan).toHaveAttribute(
      "title",
      "Enable this network and its scanning to scan hosts",
    );
    expect(
      within(panel).getByRole("button", { name: /smart scan/i }),
    ).toBeDisabled();
  });

  it("enables Discover, Scan hosts and Smart Scan for an enabled network", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    expect(
      within(panel).getByRole("button", { name: /^discover$/i }),
    ).toBeEnabled();
    expect(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    ).toBeEnabled();
    expect(
      within(panel).getByRole("button", { name: /smart scan/i }),
    ).toBeEnabled();
  });

  it("closes ScanNetworkModal when its onClose fires", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /scan hosts/i }),
    );
    const modal = screen.getByRole("dialog", { name: /scan network/i });
    await userEvent.click(
      within(modal).getByRole("button", { name: /close scan modal/i }),
    );
    expect(
      screen.queryByRole("dialog", { name: /scan network/i }),
    ).not.toBeInTheDocument();
  });
});

// ── Add network modal ─────────────────────────────────────────────────────────

vi.mock("../components/add-network-modal", () => ({
  AddNetworkModal: ({
    onClose,
  }: {
    onClose: () => void;
    onCreated?: () => void;
  }) => (
    <div role="dialog" aria-label="Add Network">
      <button type="button" onClick={onClose}>
        Close add modal
      </button>
    </div>
  ),
}));

describe("NetworksPage — add network modal", () => {
  it("opens AddNetworkModal when Add network is clicked", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByRole("button", { name: /add network/i }));
    expect(
      screen.getByRole("dialog", { name: /add network/i }),
    ).toBeInTheDocument();
  });

  it("closes AddNetworkModal when its onClose fires", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByRole("button", { name: /add network/i }));
    const modal = screen.getByRole("dialog", { name: /add network/i });
    await userEvent.click(
      within(modal).getByRole("button", { name: /close add modal/i }),
    );
    expect(
      screen.queryByRole("dialog", { name: /add network/i }),
    ).not.toBeInTheDocument();
  });
});

// ── Discovery job detail navigation ───────────────────────────────────────────

const completedJob = {
  id: "job-7",
  status: "completed",
  networks: ["192.168.1.0/24"],
  method: "tcp",
  created_at: "2024-06-01T00:00:00Z",
};
const onePage = { page: 1, page_size: 10, total_items: 1, total_pages: 1 };

describe("NetworksPage — linked network", () => {
  const details = () => screen.queryByRole("dialog", { name: /network details/i });

  it("opens the network in ?network= that the table does not list", () => {
    const id = "40000000-0000-4000-8000-000000000001";
    vi.mocked(useNetwork).mockImplementation(((wanted: string) => ({
      data: wanted === id ? { id, name: "Retired lab", cidr: "192.0.2.0/24" } : undefined,
    })) as unknown as typeof useNetwork);
    render(<NetworksPage />);
    expect(details()).toBeNull();
    act(() => void url.navigate({ to: "/networks", search: { network: id } }));
    expect(details()).toHaveTextContent("Retired lab");
  });

  it("does not carry a delete confirmation over to the next network", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    await userEvent.click(within(details()!).getByRole("button", { name: /delete/i }));
    expect(details()).toHaveTextContent(/delete this network\?/i);
    const other = mockNetworks.find((n) => n.name !== "Office LAN")!;
    act(() => void url.navigate({ to: "/networks", search: { network: other.id } }));
    expect(details()).toHaveTextContent(other.name);
    expect(details()).not.toHaveTextContent(/delete this network\?/i);
  });

  it("writes a clicked network to the URL, and Back closes it", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    expect(url.search).toHaveProperty("network");
    expect(details()).toBeInTheDocument();
    act(() => url.back());
    expect(details()).toBeNull();
  });
});

describe("NetworksPage — discovery job links", () => {
  const toJob7 = { to: "/discovery", search: { job: "job-7" } };

  function withAllNetworksJob() {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: { data: [completedJob], pagination: onePage },
      }),
    );
  }

  async function openNetworkDiscoveriesTab() {
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: { data: [completedJob], pagination: onePage },
      }),
    );
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /^discoveries$/i }),
    );
    // Opening the panel is a navigation too.
    mockNavigate.mockClear();
    return panel;
  }

  function spyOnRerun() {
    const rerun = vi.fn();
    mockUseRerunDiscovery.mockReturnValue({
      ...idleMutation,
      mutate: rerun,
    } as unknown as ReturnType<typeof useRerunDiscovery>);
    return rerun;
  }

  it("opens the job's details when a Discovery Jobs row is clicked", async () => {
    withAllNetworksJob();
    render(<NetworksPage />);
    const table = screen.getByRole("group", { name: "Discovery jobs table" });
    await userEvent.click(within(table).getByText("192.168.1.0/24"));
    expect(mockNavigate).toHaveBeenCalledWith(toJob7);
  });

  it("opens the job's details from the row's Details button with the keyboard", async () => {
    withAllNetworksJob();
    render(<NetworksPage />);
    screen.getByRole("button", { name: "View details for 192.168.1.0/24" }).focus();
    await userEvent.keyboard("{Enter}");
    expect(mockNavigate).toHaveBeenCalledTimes(1);
    expect(mockNavigate).toHaveBeenCalledWith(toJob7);
  });

  it("does not navigate when a row's 'Run again' is used", async () => {
    withAllNetworksJob();
    const rerun = spyOnRerun();
    render(<NetworksPage />);
    const table = screen.getByRole("group", { name: "Discovery jobs table" });
    const row = within(table).getByText("192.168.1.0/24").closest("tr")!;
    await userEvent.click(within(row).getByRole("button", { name: /run again/i }));
    expect(rerun).toHaveBeenCalled();
    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("opens the job's details from a network's Discoveries tab", async () => {
    const panel = await openNetworkDiscoveriesTab();
    await userEvent.click(
      within(panel).getByRole("button", { name: "View details for 192.168.1.0/24" }),
    );
    expect(mockNavigate).toHaveBeenCalledTimes(1);
    expect(mockNavigate).toHaveBeenCalledWith(toJob7);
  });

  it("does not navigate when 'Run again' is used in a network's Discoveries tab", async () => {
    const rerun = spyOnRerun();
    const panel = await openNetworkDiscoveriesTab();
    await userEvent.click(within(panel).getByRole("button", { name: /run again/i }));
    expect(rerun).toHaveBeenCalled();
    expect(mockNavigate).not.toHaveBeenCalled();
  });
});

describe("NetworksPage — discovery job errors", () => {
  const failedJob = {
    ...completedJob,
    status: "failed",
    last_error: "nmap exited with status 1",
  };

  function renderWithToasts() {
    return render(
      <ToastProvider>
        <NetworksPage />
      </ToastProvider>,
    );
  }

  function failingMutation(message: string) {
    return {
      ...idleMutation,
      mutate: vi.fn((_id: string, opts?: { onError?: (e: Error) => void }) =>
        opts?.onError?.(new Error(message)),
      ),
    };
  }

  async function openDiscoveriesTab(networkName: string) {
    await userEvent.click(screen.getByText(networkName).closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /^discoveries$/i }),
    );
    return panel;
  }

  it("shows a failed job's last_error in the Discovery Jobs table", () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: { data: [failedJob], pagination: onePage },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("nmap exited with status 1")).toBeInTheDocument();
  });

  it("labels a discovery the user stopped as stopped in the table and the Discoveries tab", async () => {
    const data = {
      data: [{ ...failedJob, stopped: true, last_error: "stopped by user" }], pagination: onePage,
    };
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data }));
    mockUseNetworkDiscoveryJobs.mockReturnValue(makeUseNetworkDiscoveryJobsResult({ data }));
    render(<NetworksPage />);
    expect(screen.getByText("stopped")).toBeInTheDocument();
    const panel = await openDiscoveriesTab("Office LAN");
    expect(within(panel).getByText("stopped")).toBeInTheDocument();
    expect(screen.queryByText("failed")).not.toBeInTheDocument();
    expect(screen.queryByText("stopped by user")).not.toBeInTheDocument();
  });

  it("shows a failed job's last_error in a network's Discoveries tab", async () => {
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: { data: [failedJob], pagination: onePage },
      }),
    );
    render(<NetworksPage />);
    const panel = await openDiscoveriesTab("Office LAN");
    expect(
      within(panel).getByText("nmap exited with status 1"),
    ).toBeInTheDocument();
  });

  it("marks an unprivileged run in the table and a network's Discoveries tab", async () => {
    const unprivilegedJob = { ...completedJob, unprivileged: true };
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: { data: [unprivilegedJob], pagination: onePage },
      }),
    );
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: { data: [unprivilegedJob], pagination: onePage },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("TCP probes only")).toBeInTheDocument();
    const panel = await openDiscoveriesTab("Office LAN");
    expect(within(panel).getByText("TCP probes only")).toBeInTheDocument();
  });

  it("marks a remote run in the table and a network's Discoveries tab", async () => {
    const remoteJob = { ...completedJob, remote: true };
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: { data: [remoteJob], pagination: onePage },
      }),
    );
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: { data: [remoteJob], pagination: onePage },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("Remote")).toBeInTheDocument();
    const panel = await openDiscoveriesTab("Office LAN");
    expect(within(panel).getByText("Remote")).toBeInTheDocument();
  });

  it("shows the API's message when Start is refused", async () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: [{ ...completedJob, status: "pending" }],
          pagination: onePage,
        },
      }),
    );
    mockUseStartDiscovery.mockReturnValue(
      failingMutation(
        "network 192.168.1.0/24 already has a discovery job running; wait for it to finish or stop it",
      ) as unknown as ReturnType<typeof useStartDiscovery>,
    );
    renderWithToasts();
    await userEvent.click(screen.getByRole("button", { name: /start/i }));
    expect(
      await screen.findByText(
        "network 192.168.1.0/24 already has a discovery job running; wait for it to finish or stop it",
      ),
    ).toBeInTheDocument();
  });

  it("shows the API's message when Stop is refused", async () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: [{ ...completedJob, status: "running" }],
          pagination: onePage,
        },
      }),
    );
    mockUseStopDiscovery.mockReturnValue(
      failingMutation(
        "discovery job has already completed",
      ) as unknown as ReturnType<typeof useStopDiscovery>,
    );
    renderWithToasts();
    await userEvent.click(screen.getByRole("button", { name: /stop/i }));
    expect(
      await screen.findByText("discovery job has already completed"),
    ).toBeInTheDocument();
  });

  it("shows the API's message when 'Run new' discovery is refused", async () => {
    mockUseStartNetworkDiscovery.mockReturnValue(
      failingMutation(
        "network size too large (/8), maximum allowed is /16",
      ) as unknown as ReturnType<typeof useStartNetworkDiscovery>,
    );
    renderWithToasts();
    const panel = await openDiscoveriesTab("Office LAN");
    await userEvent.click(within(panel).getByRole("button", { name: /run new/i }));
    expect(
      await screen.findByText(
        "network size too large (/8), maximum allowed is /16",
      ),
    ).toBeInTheDocument();
  });
});

// ── Role-aware write controls ─────────────────────────────────────────────────

describe("NetworksPage — role-aware write controls", () => {
  const jobs = [
    { ...completedJob, id: "job-p", status: "pending" },
    { ...completedJob, id: "job-r", status: "running" },
    completedJob,
  ];

  function signInAs(role: "operator" | "readonly") {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
  }

  function withJobsAndExclusions() {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: { data: jobs, pagination: onePage },
      }),
    );
    mockUseNetworkDiscoveryJobs.mockReturnValue(
      makeUseNetworkDiscoveryJobsResult({
        data: { data: [completedJob], pagination: onePage },
      }),
    );
    mockUseNetworkExclusions.mockReturnValue(
      makeUseNetworkExclusionsResult({
        data: [{ id: "ex-1", excluded_cidr: "192.168.1.5/32" }],
      }),
    );
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            {
              id: "sched-role-1",
              name: "Nightly Office Scan",
              type: "scan",
              cron_expr: "0 2 * * *",
              enabled: true,
              network_id: "net-1",
              network_name: "Office LAN",
            },
          ],
          pagination: onePage,
        },
      }),
    );
  }

  async function openPanel() {
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    return screen.getByRole("dialog", { name: /network details/i });
  }

  async function openTab(panel: HTMLElement, name: RegExp) {
    await userEvent.click(within(panel).getByRole("button", { name }));
  }

  it("shows a reader no write controls", async () => {
    signInAs("readonly");
    withJobsAndExclusions();
    const panel = await openPanel();

    for (const name of [/add network/i, /new discovery/i, /start/i, /stop/i, /run again/i]) {
      expect(screen.queryAllByRole("button", { name })).toHaveLength(0);
    }
    for (const name of [
      /^disable$/i,
      /^edit$/i,
      /^discover$/i,
      /scan hosts/i,
      /smart scan/i,
      /^delete$/i,
    ]) {
      expect(within(panel).queryByRole("button", { name })).not.toBeInTheDocument();
    }

    await openTab(panel, /^discoveries$/i);
    expect(within(panel).queryByRole("button", { name: /run new/i })).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /run again/i })).not.toBeInTheDocument();

    await openTab(panel, /^schedules$/i);
    expect(within(panel).queryByRole("button", { name: /^add$/i })).not.toBeInTheDocument();
    expect(
      within(panel).queryByRole("button", { name: /run .* now/i }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /create schedule/i })).not.toBeInTheDocument();

    await openTab(panel, /^exclusions$/i);
    expect(within(panel).getByText("192.168.1.5/32")).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /^add$/i })).not.toBeInTheDocument();
    expect(
      within(panel).queryByRole("button", { name: /delete exclusion/i }),
    ).not.toBeInTheDocument();
  });

  it("lets an operator discover and scan but not change networks or exclusions", async () => {
    signInAs("operator");
    withJobsAndExclusions();
    const panel = await openPanel();

    expect(screen.queryByRole("button", { name: /add network/i })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /new discovery/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /start/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /stop/i })).toBeInTheDocument();

    expect(within(panel).getByRole("button", { name: /^discover$/i })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /scan hosts/i })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /smart scan/i })).toBeInTheDocument();
    for (const name of [/^disable$/i, /^edit$/i, /^delete$/i]) {
      expect(within(panel).queryByRole("button", { name })).not.toBeInTheDocument();
    }

    await openTab(panel, /^discoveries$/i);
    expect(within(panel).getByRole("button", { name: /run new/i })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /run again/i })).toBeInTheDocument();

    await openTab(panel, /^schedules$/i);
    expect(within(panel).getByText("Nightly Office Scan")).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /^add$/i })).toBeInTheDocument();
    expect(
      within(panel).getByRole("button", { name: /run nightly office scan now/i }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /create schedule/i })).toBeInTheDocument();

    await openTab(panel, /^exclusions$/i);
    expect(within(panel).queryByRole("button", { name: /^add$/i })).not.toBeInTheDocument();
    expect(
      within(panel).queryByRole("button", { name: /delete exclusion/i }),
    ).not.toBeInTheDocument();
  });
});

describe("NetworksPage — schedules section and network tab", () => {
  const sampleSchedules = [
    {
      id: "sched-net1",
      name: "Office Nightly Scan",
      type: "scan",
      cron_expr: "0 2 * * *",
      enabled: true,
      network_id: "net-1",
      network_name: "Office LAN",
    },
    {
      id: "sched-smart-net1",
      name: "Office Smart Scan",
      type: "smart_scan",
      cron_expr: "0 4 * * *",
      enabled: true,
      network_cidr: "192.168.1.0/24",
    },
    {
      id: "sched-other",
      name: "DMZ Discovery",
      type: "discovery",
      cron_expr: "0 3 * * *",
      enabled: false,
      network_id: "net-2",
      network_name: "DMZ",
    },
    {
      id: "sched-global",
      name: "Fleet Smart Scan",
      type: "smart_scan",
      cron_expr: "0 5 * * *",
      enabled: true,
      network_cidr: "",
    },
  ];

  it("renders the page-level Schedules section with all schedules", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: sampleSchedules,
          pagination: { page: 1, page_size: 25, total_items: 4, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    expect(screen.getByRole("heading", { name: "Schedules" })).toBeInTheDocument();
    expect(screen.getByText("Office Nightly Scan")).toBeInTheDocument();
    expect(screen.getByText("Fleet Smart Scan")).toBeInTheDocument();
  });

  it("shows only schedules scoped to the selected network in its Schedules tab", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: sampleSchedules,
          pagination: { page: 1, page_size: 25, total_items: 4, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });

    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    expect(within(panel).getByText("Office Nightly Scan")).toBeInTheDocument();
    expect(within(panel).getByText("Office Smart Scan")).toBeInTheDocument();
    expect(within(panel).queryByText("DMZ Discovery")).not.toBeInTheDocument();
    expect(within(panel).queryByText("Fleet Smart Scan")).not.toBeInTheDocument();
  });

  it("shows empty state in the Schedules tab when a network has no schedules", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });

    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    expect(
      within(panel).getByText("No schedules configured for this network."),
    ).toBeInTheDocument();
  });

  it("prefills network_id and network_cidr when adding a schedule from the network panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });

    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await userEvent.click(within(panel).getByRole("button", { name: /^add$/i }));

    expect(screen.getByRole("dialog", { name: "Schedule Form" })).toBeInTheDocument();
    expect(mockScheduleModalProps).toHaveBeenCalledWith(
      expect.objectContaining({
        mode: "create",
        initial: {
          network_id: "net-1",
          settings: { network_cidr: "192.168.1.0/24" },
        },
      }),
    );
  });

  it("keeps focus in Network details after deleting a schedule there, so Escape closes it", async () => {
    const user = userEvent.setup();
    const result = (data: typeof sampleSchedules) =>
      makeUseSchedulesResult({
        data: { data, pagination: { page: 1, page_size: 25, total_items: data.length, total_pages: 1 } },
      });
    const list = refetchable(
      result(sampleSchedules),
      result(sampleSchedules.filter((s) => s.name !== "Office Nightly Scan")),
    );
    mockUseSchedules.mockImplementation(list.useList);
    render(<NetworksPage />);
    await user.click(within(screen.getAllByRole("table")[0]!).getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await user.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await user.click(within(panel).getByText("Office Nightly Scan"));
    const drawer = screen.getByRole("dialog", { name: /schedule details/i });
    await user.click(within(drawer).getByRole("button", { name: /^delete$/i }));

    await user.click(within(drawer).getByRole("button", { name: "Yes, delete" }));

    expect(screen.queryByRole("dialog", { name: /schedule details/i })).not.toBeInTheDocument();
    expect(panel).toHaveFocus();
    list.arrive();
    expect(panel).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens ScheduleDetailPanel when clicking a schedule in the network tab", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: sampleSchedules,
          pagination: { page: 1, page_size: 25, total_items: 4, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });

    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await userEvent.click(within(panel).getByText("Office Nightly Scan"));

    expect(screen.getByRole("dialog", { name: "Schedule details" })).toBeInTheDocument();
  });

  it("shows run counts, last duration and last error per schedule in the network tab", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            {
              ...sampleSchedules[0],
              run_count: 8,
              success_count: 6,
              error_count: 2,
              last_duration: 2_500_000_000, // nanoseconds
              last_error: "host unreachable",
            },
            {
              ...sampleSchedules[1],
              run_count: 3,
              success_count: 3,
              error_count: 0,
              last_duration: 120_000_000,
            },
          ],
          pagination: { page: 1, page_size: 25, total_items: 2, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    const failing = within(
      within(panel).getByText("Office Nightly Scan").closest("[role=button]") as HTMLElement,
    );
    expect(failing.getByText("8 runs")).toBeInTheDocument();
    expect(failing.getByText(/2 failed/)).toBeInTheDocument();
    expect(failing.getByText("· last 2.5 s")).toBeInTheDocument();
    expect(
      failing.getByLabelText("Last run failed: host unreachable").closest("span[title]"),
    ).toHaveAttribute(
      "title",
      "Last error: host unreachable",
    );

    const healthy = within(
      within(panel).getByText("Office Smart Scan").closest("[role=button]") as HTMLElement,
    );
    expect(healthy.getByText("3 runs")).toBeInTheDocument();
    expect(healthy.getByText("· last 120 ms")).toBeInTheDocument();
    expect(healthy.queryByLabelText(/last run failed/i)).not.toBeInTheDocument();
  });

  it("shows 'Never run' in the network tab for a schedule without runs", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: sampleSchedules,
          pagination: { page: 1, page_size: 25, total_items: 4, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    expect(within(panel).getAllByText("Never run")).toHaveLength(2);
    expect(within(panel).queryByText(/· last/)).not.toBeInTheDocument();
  });

  it("shows the last error in the detail panel opened from the network tab", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [{ ...sampleSchedules[0], run_count: 1, error_count: 1, last_error: "boom" }],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await userEvent.click(within(panel).getByText("Office Nightly Scan"));

    const details = screen.getByRole("dialog", { name: "Schedule details" });
    expect(within(details).getByRole("alert")).toHaveTextContent("boom");
  });

  it("shows loading skeletons in the Schedules tab while loading", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({ isLoading: true, data: undefined }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });

    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    expect(panel.querySelectorAll(".animate-pulse").length).toBeGreaterThan(0);
  });

  it("shows an error message when loading schedules fails", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({ isError: true, data: undefined }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("Failed to load schedules.")).toBeInTheDocument();

    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    expect(within(panel).getByRole("alert")).toHaveTextContent(
      "Failed to load schedules.",
    );
  });

  it("does not open ScheduleDetailPanel when clicking Run now inside the Schedules tab", async () => {
    const runAsync = vi.fn().mockResolvedValue(undefined);
    mockUseRunSchedule.mockReturnValue({
      ...idleMutation,
      mutateAsync: runAsync,
    } as unknown as ReturnType<typeof useRunSchedule>);
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: sampleSchedules,
          pagination: { page: 1, page_size: 25, total_items: 4, total_pages: 1 },
        },
      }),
    );
    render(<NetworksPage />);
    const networksTable = within(screen.getAllByRole("table")[0]);
    await userEvent.click(networksTable.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /^schedules$/i }));

    await userEvent.click(
      within(panel).getByRole("button", { name: "Run Office Nightly Scan now" }),
    );

    expect(runAsync).toHaveBeenCalledWith("sched-net1");
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
  });
});

describe("NetworksPage — detail panel Escape", () => {
  const panelName = { name: /network details/i };

  it("closes the panel", async () => {
    render(<NetworksPage />);
    await userEvent.click(screen.getByText("Office LAN").closest("tr")!);
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", panelName)).not.toBeInTheDocument();
  });
});

// ── Failed load ───────────────────────────────────────────────────────────────

describe("NetworksPage — failed load", () => {
  it("shows an error instead of the empty message", () => {
    mockUseNetworks.mockReturnValue(
      makeUseNetworksResult({ data: undefined, isError: true }),
    );
    render(<NetworksPage />);
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    expect(screen.queryByText("No networks found.")).not.toBeInTheDocument();
  });

  it("keeps Previous usable when a later page fails", async () => {
    mockUseNetworks.mockImplementation((params) =>
      (params?.page ?? 1) === 1
        ? makeUseNetworksResult({
            data: {
              data: mockNetworks,
              pagination: { page: 1, page_size: 25, total_items: 50, total_pages: 2 },
            },
          })
        : makeUseNetworksResult({ data: undefined, isError: true }),
    );
    render(<NetworksPage />);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(screen.getAllByText("Office LAN")[0]).toBeInTheDocument();
    expect(screen.queryByText("Failed to load networks.")).not.toBeInTheDocument();
  });

  it("keeps the loaded rows when a refetch fails", () => {
    mockUseNetworks.mockReturnValue(makeUseNetworksResult({ isError: true }));
    render(<NetworksPage />);
    expect(screen.getAllByText("Office LAN").length).toBeGreaterThan(0);
    expect(screen.queryByText("Failed to load networks.")).not.toBeInTheDocument();
  });
});

// ── Keyboard ──────────────────────────────────────────────────────────────────

describe("NetworksPage — keyboard", () => {
  const job = { id: "job-7", status: "pending" };
  const schedule = {
    id: "sched-1",
    name: "Office Nightly Scan",
    type: "scan",
    cron_expr: "0 2 * * *",
    enabled: true,
    network_id: "net-1",
    network_name: "Office LAN",
  };
  const onePageOf = (item: object) => ({
    data: [item],
    pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
  });

  function withSchedule() {
    const run = vi.fn().mockResolvedValue(undefined);
    mockUseRunSchedule.mockReturnValue({
      ...idleMutation,
      mutateAsync: run,
    } as unknown as ReturnType<typeof useRunSchedule>);
    mockUseSchedules.mockReturnValue(makeUseSchedulesResult({ data: onePageOf(schedule) }));
    return run;
  }

  async function renderAt(region: string) {
    const user = userEvent.setup();
    render(<NetworksPage />);
    const table = screen.getByRole("group", { name: region });
    await tabTo(user, table);
    await user.keyboard("{ArrowDown}");
    expectHighlighted(table, 0);
    return user;
  }

  it("opens the focused network's details on Enter", async () => {
    const user = await renderAt("Networks table");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(screen.getByRole("dialog", { name: /network details/i })).toHaveTextContent("10.0.0.0/8");
  });

  it.each(["Networks table", "Schedules table"])(
    "drops the highlight when the %s is sorted",
    async (name) => {
      withSchedule();
      const user = await renderAt(name);
      const table = screen.getByRole("group", { name });
      const header = within(table).getByRole("columnheader", { name: /^name/i });
      await tabTo(user, header);
      await user.keyboard("{Enter}");
      await tabTo(user, table);
      await user.keyboard("{Enter}");
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    },
  );

  it("opens the focused schedule's details on Enter", async () => {
    withSchedule();
    const user = await renderAt("Schedules table");
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog", { name: "Schedule details" })).toBeInTheDocument();
  });

  it("leaves Enter on a schedule row's Run now button to the button", async () => {
    const run = withSchedule();
    const user = await renderAt("Schedules table");
    await tabTo(user, screen.getByRole("button", { name: "Run Office Nightly Scan now" }));
    await user.keyboard("{Enter}");
    expect(run).toHaveBeenCalledWith("sched-1");
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
  });

  it("opens the focused discovery job on Enter", async () => {
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: onePageOf(job) }));
    const user = await renderAt("Discovery jobs table");
    await user.keyboard("{Enter}");
    expect(mockNavigate).toHaveBeenCalledWith({ to: "/discovery", search: { job: "job-7" } });
  });

  it("leaves Enter on a discovery row's Start button to the button", async () => {
    const start = vi.fn();
    mockUseStartDiscovery.mockReturnValue({
      ...idleMutation,
      mutate: start,
    } as unknown as ReturnType<typeof useStartDiscovery>);
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: onePageOf(job) }));
    const user = await renderAt("Discovery jobs table");
    await tabTo(user, screen.getByRole("button", { name: /^▶ start$/i }));
    await user.keyboard("{Enter}");
    expect(start).toHaveBeenCalled();
    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("leaves Enter on Run now in a network's Schedules tab to the button", async () => {
    const run = withSchedule();
    const user = userEvent.setup();
    render(<NetworksPage />);
    const table = within(screen.getAllByRole("table")[0]);
    await user.click(table.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await user.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await tabTo(user, within(panel).getByRole("button", { name: "Run Office Nightly Scan now" }));
    await user.keyboard("{Enter}");
    expect(run).toHaveBeenCalledWith("sched-1");
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
  });
});

describe("NetworksPage — schedule drawer", () => {
  it("closes on Escape and returns focus to the schedule that opened it", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [{ id: "sched-1", name: "Office Nightly Scan", type: "scan", enabled: true }],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
        },
      }),
    );
    const user = userEvent.setup();
    render(<NetworksPage />);
    const opener = screen.getByRole("button", { name: "Office Nightly Scan" });
    await tabTo(user, opener);
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog", { name: "Schedule details" })).toHaveFocus();

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });

  it("closes only the schedule drawer over a network drawer on Escape", async () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            {
              id: "sched-1",
              name: "Office Nightly Scan",
              type: "scan",
              enabled: true,
              network_id: "net-1",
            },
          ],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
        },
      }),
    );
    const user = userEvent.setup();
    render(<NetworksPage />);
    const table = within(screen.getAllByRole("table")[0]);
    await user.click(table.getByText("Office LAN").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /network details/i });
    await user.click(within(panel).getByRole("button", { name: /^schedules$/i }));
    await user.click(within(panel).getByText("Office Nightly Scan"));
    expect(screen.getByRole("dialog", { name: "Schedule details" })).toHaveFocus();

    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: /network details/i })).toBeInTheDocument();
  });
});

it("leaves focus on the table after a delete from the drawer", async () => {
  const user = userEvent.setup();
  const list = refetchable(
    makeUseNetworksResult(),
    makeUseNetworksResult({ data: { data: mockNetworks.slice(1), pagination: mockPagination } }),
  );
  mockUseNetworks.mockImplementation(list.useList);
  render(<NetworksPage />);
  await user.click(screen.getByText("Office LAN").closest("tr")!);
  const drawer = screen.getByRole("dialog", { name: /network details/i });
  await user.click(within(drawer).getByRole("button", { name: /delete/i }));

  await user.click(within(drawer).getByRole("button", { name: "Delete" }));

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  list.arrive();
  expect(screen.queryByText("Office LAN")).not.toBeInTheDocument();
  expect(screen.getByRole("group", { name: "Networks table" })).toHaveFocus();
});
