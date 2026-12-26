import { useState, type ReactNode } from "react";
import { useHostScanRefresh } from "../hooks/use-host-scan-refresh";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { HostsPage } from "./hosts";
import { ApiError } from "../api/errors";
import { serializeFilter, type FilterGroup } from "../lib/filter-expr";
import { useGroups } from "../api/hooks/use-groups";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { useHostAlertRules } from "../api/hooks/use-alerts";
import { useUpdateHostTags } from "../api/hooks/use-tags";
import { useKeyboardShortcuts } from "../hooks/use-keyboard-shortcuts";
import { expectHighlighted, refetchable, tabTo } from "../test/utils";

vi.mock("../api/hooks/use-products", () => ({
  useHostProducts: () => ({ data: undefined, isLoading: false, isError: false }),
  useSetHostProduct: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useClearHostProduct: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));

vi.mock("../api/hooks/use-hosts", () => ({
  useHosts: vi.fn(),
  useHost: vi.fn(),
  useHostScans: vi.fn(),
  useUpdateHost: vi.fn(),
  useDeleteHost: vi.fn(),
  useBulkDeleteHosts: vi.fn(),
  useUpdateCustomName: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useRefreshIdentity: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useSetDeviceType: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useReclassifyDeviceType: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useSetHostOS: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useBulkSetDeviceType: vi.fn(),
  useBulkSetHostOS: vi.fn(() => ({
    mutateAsync: vi.fn(),
    isPending: false,
  })),
  useReclassifyAllDeviceTypes: vi.fn(),
}));

vi.mock("../api/hooks/use-dashboard", () => ({
  useStatsSummary: vi.fn(),
}));

vi.mock("./hosts/host-scan-panel", () => ({
  HostScanPanel: ({
    scanId,
    onClose,
    onScanAgain,
  }: {
    scanId: string;
    onClose: () => void;
    onScanAgain?: (targets: string[]) => void;
  }) => (
    <div data-testid="host-scan-panel">
      {scanId}
      <button onClick={onClose}>Close scan panel</button>
      <button onClick={() => onScanAgain?.(["10.0.0.1", "10.0.0.2"])}>
        Rescan targets
      </button>
      <button onClick={() => onScanAgain?.(["10.0.0.2", "192.168.1.1"])}>
        Rescan mixed targets
      </button>
    </div>
  ),
}));

vi.mock("../hooks/use-host-scan-refresh", () => ({
  useHostScanRefresh: vi.fn(),
}));

vi.mock("../api/hooks/use-host-networks", () => ({
  useHostNetworks: vi.fn(() => ({
    data: [],
    isLoading: false,
    isError: false,
    error: null,
    isSuccess: true,
    fetchStatus: "idle",
  })),
}));

vi.mock("../api/hooks/use-host-dhcp-identity", () => ({
  useHostIPHistory: vi.fn(() => ({ data: [], isLoading: false, isError: false })),
  useHostMACConflicts: vi.fn(() => ({ data: [], isLoading: false, isError: false })),
  useResolveHostMACConflict: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useHostDuplicates: vi.fn(() => ({ data: [], isLoading: false, isError: false })),
  useMergeHosts: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDismissHostDuplicate: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../api/hooks/use-devices", () => ({
  useDetachHost: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../api/hooks/use-tags", () => ({
  useTags: vi.fn(() => ({ data: [] })),
  useUpdateHostTags: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../api/hooks/use-groups", () => ({
  useGroups: vi.fn(() => ({ data: [] })),
  useAddHostsToGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../api/hooks/use-smart-scan", () => ({
  useSmartScanStage: vi.fn(() => ({ data: undefined, isLoading: false })),
  useTriggerSmartScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

const mockOnSmartScanConfirm = vi.fn();
const mockOnSmartScanClose = vi.fn();
vi.mock("../components/smart-scan-preview-modal", () => ({
  HostSmartScanPreviewModal: ({
    onConfirm,
    onClose,
  }: {
    hostIp: string;
    stage: unknown;
    isPending: boolean;
    onConfirm: () => void;
    onClose: () => void;
  }) => {
    mockOnSmartScanConfirm.mockImplementation(onConfirm);
    mockOnSmartScanClose.mockImplementation(onClose);
    return (
      <div data-testid="smart-scan-preview-modal">
        <button onClick={onConfirm}>Run Smart Scan</button>
        <button onClick={onClose}>Cancel</button>
      </div>
    );
  },
}));

import {
  useHosts,
  useHost,
  useHostScans,
  useUpdateHost,
  useSetDeviceType,
  useDeleteHost,
  useBulkDeleteHosts,
} from "../api/hooks/use-hosts";

import { useStatsSummary } from "../api/hooks/use-dashboard";
const mockUseStatsSummary = vi.mocked(useStatsSummary);

// The OS filter lists the families the stats summary reports.
function mockOSFamilies(families: { family: string; count: number }[] | undefined) {
  mockUseStatsSummary.mockReturnValue({
    data: families ? { hosts_by_os_family: families } : undefined,
  } as unknown as ReturnType<typeof useStatsSummary>);
}

import { useDetachHost } from "../api/hooks/use-devices";
const mockUseDetachHost = vi.mocked(useDetachHost);

import {
  useSmartScanStage,
  useTriggerSmartScan,
} from "../api/hooks/use-smart-scan";

const mockUseSmartScanStage = vi.mocked(useSmartScanStage);
const mockUseTriggerSmartScan = vi.mocked(useTriggerSmartScan);

const mockUseHosts = vi.mocked(useHosts);
const mockUseSearch = vi.mocked(useSearch);
const urlState = createUrlState();
const mockUseHost = vi.mocked(useHost);
const mockUseHostScans = vi.mocked(useHostScans);
const mockUseUpdateHost = vi.mocked(useUpdateHost);
const mockUseSetDeviceType = vi.mocked(useSetDeviceType);
const mockUseDeleteHost = vi.mocked(useDeleteHost);
const mockUseBulkDeleteHosts = vi.mocked(useBulkDeleteHosts);

const mockToastSuccess = vi.fn();
const mockToastError = vi.fn();
vi.mock("../components/toast-provider", () => ({
  useToast: () => ({
    toast: { success: mockToastSuccess, error: mockToastError },
  }),
}));

vi.mock("../api/hooks/use-alerts", () => ({
  useHostAlertRules: vi.fn(() => ({ data: [], isLoading: false, isError: false })),
  useCreateAlertRule: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteAlertRule: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../components", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../components")>();
  return {
    ...actual,
    RunScanModal: ({
      onClose,
      onSubmitted,
      initialTargets,
      initialTarget,
      targetHostIDs,
    }: {
      targetHostIDs?: Record<string, string>;
      initialTarget?: string;
      onClose: () => void;
      onSubmitted?: (scanId?: string, started?: boolean) => void;
      initialTargets?: string[];
    }) => (
      <div data-testid="run-scan-modal">
        <button
          onClick={() => {
            onSubmitted?.("scan-new", true);
            onClose();
          }}
        >
          Submit scan
        </button>
        <button onClick={() => onSubmitted?.("scan-unstarted", false)}>
          Submit scan that fails to start
        </button>
        {initialTargets && initialTargets.length > 0 && (
          <span data-testid="bulk-scan-targets">
            {initialTargets.join(",")}
          </span>
        )}
        <span data-testid="scan-owners">{JSON.stringify(targetHostIDs)}</span>
        <span data-testid="run-scan-target">{initialTarget}</span>
        <button onClick={onClose}>Close scan modal</button>
      </div>
    ),
    ColumnToggle: () => null,
  };
});

vi.mock("@tanstack/react-router", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("@tanstack/react-router")>();
  return {
    ...actual,
    useSearch: vi.fn(),
    useNavigate: vi.fn(),
    // Only the global shortcuts ask; these tests render the page without a router.
    useRouterState: () => "/hosts",
    Link: ({
      to,
      params,
      search,
      children,
      className,
    }: {
      to: string;
      params?: Record<string, string>;
      search?: Record<string, string | undefined>;
      children: ReactNode;
      className?: string;
    }) => {
      const resolved = params
        ? to.replace(/\$(\w+)/g, (_, k) => params[k] ?? "")
        : to;
      const query = new URLSearchParams(
        Object.entries(search ?? {}).filter(
          (e): e is [string, string] => e[1] != null,
        ),
      ).toString();
      return (
        <a href={`#${resolved}${query ? `?${query}` : ""}`} className={className}>
          {children}
        </a>
      );
    },
  };
});

vi.mock("../components/filter-builder", () => ({
  FilterBuilder: ({
    value,
    onApply,
  }: {
    value: { op: string; conditions: unknown[] } | null;
    onApply: (
      filter: {
        op: "AND";
        conditions: [{ field: string; cmp: string; value: string }];
      } | null,
    ) => void;
  }) => (
    <div data-testid="filter-builder">
      <button
        onClick={() =>
          onApply({
            op: "AND",
            conditions: [{ field: "status", cmp: "is", value: "up" }],
          })
        }
      >
        Apply filter
      </button>
      {value !== null && (
        <button onClick={() => onApply(null)}>Clear filter in builder</button>
      )}
    </div>
  ),
}));

const mockHosts = [
  {
    id: "host-1",
    ip_address: "192.168.1.1",
    hostname: "router.local",
    display_name: "router.local",
    display_name_source: "manual" as const,
    status: "up" as const,
    mac_address: "AA:BB:CC:DD:EE:FF",
    os_family: "Linux",
    os_name: "Linux 5.4",
    device_type: "router" as const,
    device_type_source: "manual" as const,
    open_ports: 3,
    observed_ports: 9,
    ports: [
      {
        port: 22,
        protocol: "tcp",
        state: "open",
        service: "ssh",
        last_seen: new Date().toISOString(),
      },
      {
        port: 80,
        protocol: "tcp",
        state: "open",
        service: "http",
        last_seen: new Date().toISOString(),
      },
      {
        port: 443,
        protocol: "tcp",
        state: "open",
        service: "https",
        last_seen: new Date().toISOString(),
      },
    ],
    last_seen: new Date().toISOString(),
    scan_count: 5,
  },
  {
    id: "host-2",
    ip_address: "192.168.1.2",
    hostname: "server.local",
    display_name: "server.local",
    display_name_source: "manual" as const,
    status: "down" as const,
    mac_address: "11:22:33:44:55:66",
    ports: [
      {
        port: 22,
        protocol: "tcp",
        state: "open",
        service: "ssh",
        last_seen: new Date().toISOString(),
      },
      {
        port: 80,
        protocol: "tcp",
        state: "open",
        service: "http",
        last_seen: new Date().toISOString(),
      },
      {
        port: 443,
        protocol: "tcp",
        state: "open",
        service: "https",
        last_seen: new Date().toISOString(),
      },
      {
        port: 8080,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
      {
        port: 8443,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
      {
        port: 9090,
        protocol: "tcp",
        state: "open",
        last_seen: new Date().toISOString(),
      },
    ],
    last_seen: new Date().toISOString(),
    scan_count: 2,
  },
  {
    id: "host-3",
    ip_address: "10.0.0.1",
    hostname: undefined,
    status: "unknown" as const,
    mac_address: undefined,
    os_family: undefined,
    os_name: undefined,
    open_ports: undefined,
    observed_ports: undefined,
    ports: undefined,
    last_seen: undefined,
    scan_count: undefined,
  },
];

function makeUseHostsResult(overrides = {}) {
  return {
    data: {
      data: mockHosts,
      pagination: { page: 1, page_size: 25, total_items: 3, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useHosts>;
}

const mockFullHost = {
  id: "host-1",
  ip_address: "192.168.1.1",
  hostname: "router.local",
  status: "up" as const,
  mac_address: "AA:BB:CC:DD:EE:FF",
  os_family: "Linux",
  os_name: "Linux 5.4",
  os_version_detail: "5.4",
  os_confidence: 95,
  device_type: "router" as const,
  device_type_source: "inferred" as const,
  device_type_confidence: 80,
  ports: [
    {
      port: 22,
      protocol: "tcp",
      state: "open",
      service: "ssh",
      last_seen: new Date().toISOString(),
    },
    {
      port: 80,
      protocol: "tcp",
      state: "open",
      service: "http",
      last_seen: new Date().toISOString(),
    },
    {
      port: 443,
      protocol: "tcp",
      state: "closed",
      service: "https",
      last_seen: new Date().toISOString(),
    },
  ],
  first_seen: new Date().toISOString(),
  last_seen: new Date().toISOString(),
  scan_count: 5,
};

function makeUseHostResult(overrides = {}) {
  return {
    data: mockFullHost,
    isLoading: false,
    isError: false,
    error: null,
    ...overrides,
  } as unknown as ReturnType<typeof useHost>;
}

function makeUseHostScansResult(overrides = {}) {
  return {
    data: {
      data: [
        {
          id: "scan-1",
          name: "quick-scan",
          scan_type: "connect",
          status: "completed",
          targets: ["192.168.1.1"],
          started_at: new Date().toISOString(),
          created_at: new Date().toISOString(),
        },
      ],
      pagination: { page: 1, page_size: 5, total_items: 1, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useHostScans>;
}

function makeMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue({}),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useUpdateHost>;
}

function makeDeleteMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useDeleteHost>;
}

function makeBulkDeleteMutationResult(overrides = {}) {
  return {
    mutateAsync: vi.fn().mockResolvedValue({ deleted: 0 }),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useBulkDeleteHosts>;
}

beforeEach(async () => {
  vi.clearAllMocks();
  resetAuthForTests();
  markSessionKnown();
  urlState.reset();
  mockUseSearch.mockReset();
  mockUseSearch.mockImplementation(urlState.useSearch as never);
  vi.mocked(useNavigate).mockReturnValue(urlState.navigate as never);
  mockUseHosts.mockReturnValue(makeUseHostsResult());
  mockOSFamilies([
    { family: "Linux", count: 2 },
    { family: "Embedded", count: 1 },
  ]);
  mockUseHost.mockReturnValue(makeUseHostResult());
  mockUseHostScans.mockReturnValue(makeUseHostScansResult());
  mockUseUpdateHost.mockReturnValue(makeMutationResult());
  mockUseSetDeviceType.mockReturnValue(
    makeMutationResult() as unknown as ReturnType<typeof useSetDeviceType>,
  );
  vi.mocked(useUpdateHostTags).mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useUpdateHostTags>);
  mockUseDeleteHost.mockReturnValue(makeDeleteMutationResult());
  mockUseBulkDeleteHosts.mockReturnValue(makeBulkDeleteMutationResult());
  mockUseDetachHost.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useDetachHost>);

  const { useHostNetworks } = await import("../api/hooks/use-host-networks");
  vi.mocked(useHostNetworks).mockReturnValue({
    data: [],
    isLoading: false,
    isError: false,
    error: null,
    isSuccess: true,
    fetchStatus: "idle",
  } as unknown as ReturnType<typeof useHostNetworks>);
});

describe("HostsPage", () => {
  // ── Filter controls ──────────────────────────────────────────
  it("truncates the hostname while retaining its full tooltip", () => {
    const hostname = "long-hostname-".repeat(5) + ".example.com";
    const result = makeUseHostsResult();
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { ...result.data!, data: [{ ...mockHosts[0]!, hostname, display_name: hostname }] },
    }));
    render(<HostsPage />);
    const name = screen.getByText(hostname);
    expect(name).toHaveAttribute("title", hostname);
    expect(name.parentElement).toHaveClass("max-w-64", "[&>button:first-child]:truncate");
  });

  it("renders the search input", () => {
    render(<HostsPage />);
    expect(
      screen.getByRole("textbox", { name: /search hosts/i }),
    ).toBeInTheDocument();
  });

  it("renders the status filter select", () => {
    render(<HostsPage />);
    expect(
      screen.getByRole("combobox", { name: /filter by status/i }),
    ).toBeInTheDocument();
  });

  it("status select has all expected options", () => {
    render(<HostsPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    const options = within(select).getAllByRole("option");
    const values = options.map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual(["all", "up", "down", "unknown", "gone"]);
  });

  // #1375: hosts a discovery no longer finds are gone.
  it("filters hosts by the gone status", async () => {
    render(<HostsPage />);
    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: /filter by status/i }),
      "gone",
    );
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ status: "gone" }),
    );
  });

  // ── Loading state ────────────────────────────────────────────
  it("renders 8 skeleton rows when loading", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<HostsPage />);
    // Each skeleton row has multiple Skeleton cells (animate-pulse divs)
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThanOrEqual(8);
  });

  it("does not show empty message while loading", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({ isLoading: true, data: undefined }),
    );
    render(<HostsPage />);
    expect(screen.queryByText("No hosts found.")).not.toBeInTheDocument();
  });

  // ── Empty state ──────────────────────────────────────────────
  it("shows 'No hosts found.' when the host list is empty", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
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
    render(<HostsPage />);
    expect(screen.getByText("No hosts found.")).toBeInTheDocument();
  });

  // ── Table structure ───────────────────────────────────────────
  it("renders all column headers", () => {
    render(<HostsPage />);
    expect(
      screen.getByRole("columnheader", { name: "IP Address" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Name" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Status" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "MAC Address" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Open Ports" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Last Seen" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Scans" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "OS" }),
    ).toBeInTheDocument();
  });

  it("renders a row for each host", () => {
    render(<HostsPage />);
    // 1 header row + 3 data rows
    const rows = screen.getAllByRole("row");
    expect(rows).toHaveLength(4);
  });

  // ── Host data ─────────────────────────────────────────────────
  it("renders IP addresses in monospace font", () => {
    render(<HostsPage />);
    expect(screen.getByText("192.168.1.1")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.2")).toBeInTheDocument();
    expect(screen.getByText("10.0.0.1")).toBeInTheDocument();
  });

  it("renders hostnames when present", () => {
    render(<HostsPage />);
    expect(screen.getByText("router.local")).toBeInTheDocument();
    expect(screen.getByText("server.local")).toBeInTheDocument();
  });

  it("renders StatusBadge for each host", () => {
    render(<HostsPage />);
    expect(screen.getByText("up")).toBeInTheDocument();
    expect(screen.getByText("down")).toBeInTheDocument();
    expect(screen.getByText("unknown")).toBeInTheDocument();
  });

  it("renders MAC addresses when present", () => {
    render(<HostsPage />);
    expect(screen.getByText("AA:BB:CC:DD:EE:FF")).toBeInTheDocument();
    expect(screen.getByText("11:22:33:44:55:66")).toBeInTheDocument();
  });

  it("renders scan counts when present", () => {
    render(<HostsPage />);
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
  });

  // ── Open port count ───────────────────────────────────────────

  function columnIndex(name: string) {
    return screen.getAllByRole("columnheader").indexOf(
      screen.getByRole("columnheader", { name }),
    );
  }

  it("shows open port count when open_ports is set", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");

    const cells = within(rows[1]).getAllByRole("cell");
    expect(cells[columnIndex("Open Ports")]).toHaveTextContent("3");
  });

  it("shows 0 when a host has observed ports but none open", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: [{ ...mockHosts[0], open_ports: 0, observed_ports: 4 }],
          pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<HostsPage />);
    const cells = within(screen.getAllByRole("row")[1]).getAllByRole("cell");
    expect(cells[columnIndex("Open Ports")]).toHaveTextContent("0");
  });

  it("shows em-dash for open ports when open_ports is missing", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    // host-3 has no open_ports
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Open Ports")]).toHaveTextContent("—");
  });

  // ── OS column ─────────────────────────────────────────────────
  // Column order: checkbox=0, IP=1, Hostname=2, Status=3, Type=4, Confidence=5,
  //               OS=6, MAC=7, Vendor=8, Open Ports=9, Last Seen=10, Scans=11, action=12

  it("renders os_family when present", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    // host-1 has os_family "Linux"
    expect(within(rows[1]).getByText("Linux")).toBeInTheDocument();
  });

  it("shows em-dash for missing os_family", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("OS")]).toHaveTextContent("—");
  });

  it("marks a manual OS in the OS column", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: [{ ...mockHosts[0], os_family: "iOS", os_source: "manual" }],
          pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<HostsPage />);
    const cells = within(screen.getAllByRole("row")[1]).getAllByRole("cell");
    expect(cells[columnIndex("OS")]).toHaveTextContent("iOS");
    expect(within(cells[columnIndex("OS")]).getByLabelText("set manually")).toBeInTheDocument();
  });

  it("marks a confirmed OS as confirmed, not manual, in the OS column", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: [{ ...mockHosts[0], os_family: "Linux", os_source: "confirmed" }],
          pagination: { page: 1, page_size: 50, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<HostsPage />);
    const cell = within(screen.getAllByRole("row")[1]).getAllByRole("cell")[columnIndex("OS")];
    expect(within(cell).getByRole("img", { name: "confirmed" })).toBeInTheDocument();
    expect(within(cell).queryByLabelText("set manually")).not.toBeInTheDocument();
  });

  // ── Device type column ────────────────────────────────────────

  it("renders the device type label in the Type column", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    // host-1 is a manually set router
    expect(cells[4]).toHaveTextContent("Router");
    expect(cells[4]).toHaveTextContent("manual");
  });

  it("labels hosts without a device type as Unknown", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[4]).toHaveTextContent("Unknown");
  });

  // ── Confidence column and classification filter ───────────────

  it("shows inferred confidence, flags low confidence and marks manual types", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: [
            { ...mockHosts[0], id: "a", device_type_source: "inferred", device_type_confidence: 85 },
            { ...mockHosts[0], id: "b", device_type_source: "inferred", device_type_confidence: 45 },
            { ...mockHosts[0], id: "c", device_type_source: "manual" },
            { ...mockHosts[0], id: "d", device_type_source: undefined, device_type: undefined },
            { ...mockHosts[0], id: "e", device_type_source: "inferred", device_type_confidence: 0 },
          ],
          pagination: { page: 1, page_size: 50, total_items: 5, total_pages: 1 },
        },
      }),
    );
    render(<HostsPage />);
    const confidence = (row: number) =>
      within(screen.getAllByRole("row")[row]).getAllByRole("cell")[5];
    expect(confidence(1)).toHaveTextContent("85%");
    expect(confidence(2)).toHaveTextContent("45%");
    expect(within(confidence(2)).getByText("45%")).toHaveClass("text-warning");
    expect(confidence(3)).toHaveTextContent("manual");
    expect(confidence(4)).toHaveTextContent("—");
    expect(confidence(5)).toHaveTextContent("0%");
  });

  it("shows average response time, without a slow badge above 100 ms", () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: {
        data: [0, 100, 101, undefined].map((ms, i) => ({
          ...mockHosts[0], id: String(i), response_time_avg_ms: ms,
        })),
        pagination: { page: 1, page_size: 50, total_items: 4, total_pages: 1 },
      },
    }));
    render(<HostsPage />);
    const index = columnIndex("Avg RTT");
    const speeds = screen.getAllByRole("row").slice(1).map(
      (row) => within(row).getAllByRole("cell")[index].textContent,
    );
    expect(speeds).toEqual(["0 ms", "100 ms", "101 ms", "—"]);
  });

  it("hides Time/port by default, omits raw Scan time, and keeps automatic tags visible", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { data: [{...mockHosts[0], scan_duration_ms: 12000, scan_port_count: 100,
        automatic_tags: ["slow-scan"], tags: ["printer"]}, mockHosts[1]] },
    }));
    render(<HostsPage />);
    expect(screen.queryByRole("columnheader", { name: "Scan time" })).not.toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: "Time/port" })).not.toBeInTheDocument();
    expect(screen.queryByText("12.0 s")).not.toBeInTheDocument();
    expect(screen.getByRole("button", {name: "slow-scan"})).toBeInTheDocument();
    expect(screen.getByRole("button", {name: "printer"})).toBeInTheDocument();

    // Enabling Time/port via Columns reveals the rate with its scan context tooltip and sorting.
    await userEvent.click(screen.getByRole("button", { name: /toggle columns/i }));
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: "Time/port" }));
    const rate = screen.getByText("120 ms/port");
    expect(rate).toBeInTheDocument();
    expect(rate).toHaveAttribute("title", "12.0 s across 100 ports");

    await userEvent.click(screen.getByRole("columnheader", { name: "Time/port" }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: "scan_ms_per_port", sort_order: "desc" }),
    );
  });

  it("shows Time/port initially when URL is sorted by scan_ms_per_port", () => {
    urlState.reset({ sort: "scan_ms_per_port", order: "desc" });
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { data: [{ ...mockHosts[0], scan_duration_ms: 12000, scan_port_count: 100 }] },
    }));
    render(<HostsPage />);
    expect(screen.getByRole("columnheader", { name: "Time/port" })).toBeInTheDocument();
    expect(screen.getByText("120 ms/port")).toBeInTheDocument();
  });

  it("sorts Avg RTT slowest first, then fastest first", async () => {
    render(<HostsPage />);
    for (const order of ["desc", "asc"]) {
      await userEvent.click(screen.getByRole("columnheader", { name: "Avg RTT" }));
      expect(mockUseHosts).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort_by: "response_time_avg_ms", sort_order: order }),
      );
    }
  });

  it("sorts by confidence", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: "Confidence" }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: "device_type_confidence" }),
    );
  });

  it.each([
    ["low", { max_confidence: 59 }],
    ["confirmed", { device_type_source: "confirmed" }],
    ["manual", { device_type_source: "manual" }],
    ["unclassified", { device_type_source: "unclassified" }],
  ])("passes the %s classification filter to useHosts", async (value, params) => {
    render(<HostsPage />);
    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: /filter by classification/i }),
      value,
    );
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ ...params, page: 1 }));
  });

  it("passes the device type filter to useHosts", async () => {
    render(<HostsPage />);
    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: /filter by device type/i }),
      "printer",
    );
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ device_type: "printer", page: 1 }),
    );
  });

  // ── Em-dash for missing fields ────────────────────────────────

  it("shows em-dash for missing hostname", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    // Hostname is index 2
    expect(cells[2]).toHaveTextContent("—");
  });

  it("shows em-dash for missing MAC address", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("MAC Address")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing open ports", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Open Ports")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing last_seen", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Last Seen")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing scan_count", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Scans")]).toHaveTextContent("—");
  });

  // ── Sort interaction ──────────────────────────────────────────

  it("calls useHosts with default sort (last_seen desc)", () => {
    render(<HostsPage />);
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "last_seen", sort_order: "desc" }),
    );
  });

  it("calls useHosts with updated sort_by when a sortable header is clicked", async () => {
    render(<HostsPage />);
    const ipHeader = screen.getByRole("columnheader", { name: "IP Address" });
    await userEvent.click(ipHeader);
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "ip_address", sort_order: "desc" }),
    );
  });

  it("toggles sort_order when the active sort column is clicked again", async () => {
    render(<HostsPage />);
    const ipHeader = screen.getByRole("columnheader", { name: "IP Address" });
    await userEvent.click(ipHeader);
    await userEvent.click(ipHeader);
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "ip_address", sort_order: "asc" }),
    );
  });

  it("sorts by the display name when the Name header is clicked", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: "Name" }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: "display_name", sort_order: "desc" }),
    );
  });

  it("calls useHosts with sort_by open_ports when Open Ports header is clicked", async () => {
    render(<HostsPage />);
    await userEvent.click(
      screen.getByRole("columnheader", { name: "Open Ports" }),
    );
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "open_ports", sort_order: "desc" }),
    );
  });

  it("calls useHosts with sort_by scan_count when Scans header is clicked", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: "Scans" }));
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "scan_count", sort_order: "desc" }),
    );
  });

  // ── OS filter interaction ─────────────────────────────────────

  it("renders the OS filter select", () => {
    render(<HostsPage />);
    expect(
      screen.getByRole("combobox", { name: /filter by os/i }),
    ).toBeInTheDocument();
  });

  it("lists the OS families hosts have, then Unknown", () => {
    mockOSFamilies([
      { family: "Linux", count: 24 },
      { family: "Embedded", count: 20 },
      { family: "iOS", count: 1 },
    ]);
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    const values = within(osSelect)
      .getAllByRole("option")
      .map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual(["", "Linux", "Embedded", "iOS", "Unknown"]);
  });

  it("offers every normalized family when the stats summary is unavailable", () => {
    mockOSFamilies(undefined);
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    const values = within(osSelect)
      .getAllByRole("option")
      .map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual([
      "", "Linux", "Windows", "macOS", "iOS", "Android", "BSD", "Embedded", "Other", "Unknown",
    ]);
  });

  it("passes os=Unknown when Unknown is selected", async () => {
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    await userEvent.selectOptions(osSelect, "Unknown");
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ os: "Unknown" }),
    );
  });

  it("passes os=Embedded when Embedded is selected", async () => {
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    await userEvent.selectOptions(osSelect, "Embedded");
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ os: "Embedded" }),
    );
  });

  it("calls useHosts with os filter when an OS family is selected", async () => {
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    await userEvent.selectOptions(osSelect, "Linux");
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ os: "Linux" }),
    );
  });

  it("does not pass os param when 'All OS' is selected", async () => {
    render(<HostsPage />);
    const osSelect = screen.getByRole("combobox", { name: /filter by os/i });
    await userEvent.selectOptions(osSelect, "Linux");
    await userEvent.selectOptions(osSelect, "");
    const lastCall =
      mockUseHosts.mock.calls[mockUseHosts.mock.calls.length - 1][0];
    expect(lastCall).not.toHaveProperty("os");
  });

  // ── Status filter interaction ─────────────────────────────────
  it("calls useHosts with the selected status filter", async () => {
    render(<HostsPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await userEvent.selectOptions(select, "up");
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ status: "up" }),
    );
  });

  it("calls useHosts without status when 'all' is selected", async () => {
    render(<HostsPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await userEvent.selectOptions(select, "up");
    await userEvent.selectOptions(select, "all");
    // Most recent call should not have a status key
    const lastCall =
      mockUseHosts.mock.calls[mockUseHosts.mock.calls.length - 1][0];
    expect(lastCall).not.toHaveProperty("status");
  });

  // ── Pagination bar ────────────────────────────────────────────
  it("shows pagination when there are multiple pages", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: mockHosts,
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 50,
            total_pages: 2,
          },
        },
      }),
    );
    render(<HostsPage />);
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
  });

  it("does not show pagination when the list is empty", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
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
    render(<HostsPage />);
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });

  // ── Scan modal ────────────────────────────────────────────────

  it("opens the scan modal when 'New scan' is clicked", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /new scan/i }));
    expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
  });

  it("closes the scan modal when it calls onClose", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /new scan/i }));
    await userEvent.click(
      screen.getByRole("button", { name: /close scan modal/i }),
    );
    expect(screen.queryByTestId("run-scan-modal")).not.toBeInTheDocument();
  });

  it("opens the scan modal pre-filled when the per-row Scan button is clicked", async () => {
    render(<HostsPage />);
    const scanButton = screen.getByRole("button", {
      name: /scan 192\.168\.1\.1/i,
    });
    await userEvent.click(scanButton);
    expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
  });

  it("does not open the detail panel when the per-row Scan button is clicked", async () => {
    render(<HostsPage />);
    const scanButton = screen.getByRole("button", {
      name: /scan 192\.168\.1\.1/i,
    });
    await userEvent.click(scanButton);
    expect(
      screen.queryByRole("dialog", { name: /host details/i }),
    ).not.toBeInTheDocument();
  });

  // ── Pagination controls ───────────────────────────────────────

  it("advances to the next page when Next is clicked", async () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: mockHosts,
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 50,
            total_pages: 2,
          },
        },
      }),
    );
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /next/i }));
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ page: 2 }),
    );
  });

  it("goes back to the previous page when Prev is clicked", async () => {
    // Start the mock on page 2 so Prev is enabled
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: mockHosts,
          pagination: {
            page: 2,
            page_size: 25,
            total_items: 50,
            total_pages: 2,
          },
        },
      }),
    );
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /next/i }));
    await userEvent.click(screen.getByRole("button", { name: /prev/i }));
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ page: 1 }),
    );
  });

  // ── HostDetailPanel ───────────────────────────────────────────

  describe("HostDetailPanel", () => {
    async function openPanel() {
      render(<HostsPage />);
      const rows = screen.getAllByRole("row");
      await userEvent.click(rows[1]); // host-1
      return screen.getByRole("dialog", { name: /host details/i });
    }

    it("opens when a table row is clicked", async () => {
      const panel = await openPanel();
      expect(panel).toBeInTheDocument();
    });

    it("leaves the global shortcuts working, as it does the page", async () => {
      function WithShortcuts() {
        const { showHelp } = useKeyboardShortcuts();
        return (
          <>
            {showHelp && <p>help overlay</p>}
            <HostsPage />
          </>
        );
      }
      const search = vi.fn();
      document.addEventListener("search-requested", search);
      render(<WithShortcuts />);
      await userEvent.click(screen.getAllByRole("row")[1]);
      expect(screen.getByRole("dialog", { name: /host details/i })).toHaveFocus();

      await userEvent.keyboard("{Control>}k{/Control}gs?");
      document.removeEventListener("search-requested", search);

      expect(search).toHaveBeenCalledTimes(1);
      expect(urlState.navigate).toHaveBeenCalledWith({ to: "/scans" });
      expect(screen.getByText("help overlay")).toBeInTheDocument();
    });

    it("keeps a tag the server refuses in the input and shows its reason", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(
        new ApiError(400, {
          error: "Bad Request",
          message: "tag 1 exceeds maximum length of 50 characters",
        }),
      );
      vi.mocked(useUpdateHostTags).mockReturnValue({
        mutateAsync,
        isPending: false,
      } as unknown as ReturnType<typeof useUpdateHostTags>);
      mockUseHost.mockReturnValue(
        makeUseHostResult({ data: { ...mockFullHost, tags: [] } }),
      );
      const panel = await openPanel();
      const input = within(panel).getByPlaceholderText("Add tag…");
      await userEvent.type(input, "refused{Enter}");

      expect(mutateAsync).toHaveBeenCalledWith(["refused"]);
      expect(await within(panel).findByRole("alert")).toHaveTextContent(
        "tag 1 exceeds maximum length of 50 characters",
      );
      expect(input).toHaveValue("refused");
      // The toast outlives the panel, so it carries the reason as well.
      expect(mockToastError).toHaveBeenCalledWith(
        "Failed to update tags: tag 1 exceeds maximum length of 50 characters",
      );
      expect(within(panel).queryByLabelText('Remove tag "refused"')).not.toBeInTheDocument();
    });

    it("shows an error instead of an empty scan history when it fails to load", async () => {
      mockUseHostScans.mockReturnValue(
        makeUseHostScansResult({ data: undefined, isError: true }),
      );
      const panel = await openPanel();
      expect(within(panel).getByText("Failed to load scan history.")).toBeInTheDocument();
      expect(within(panel).queryByText("No scan history for this host.")).not.toBeInTheDocument();
    });

    it("keeps Prev usable when a later scan history page fails", async () => {
      mockUseHostScans.mockImplementation((_id, params) =>
        (params?.page ?? 1) === 1
          ? makeUseHostScansResult({
              data: {
                data: [{ id: "scan-1", name: "quick-scan", status: "completed" }],
                pagination: { page: 1, page_size: 5, total_items: 10, total_pages: 2 },
              },
            })
          : makeUseHostScansResult({ data: undefined, isError: true }),
      );
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: /next →/i }));
      expect(within(panel).getByText("Failed to load scan history.")).toBeInTheDocument();
      expect(within(panel).getByRole("button", { name: /next →/i })).toBeDisabled();

      await userEvent.click(within(panel).getByRole("button", { name: /← prev/i }));
      expect(within(panel).getByText("quick-scan")).toBeInTheDocument();
    });

    it("returns to the last scan history page when the history shrinks", async () => {
      let totalPages = 2;
      mockUseHostScans.mockImplementation((_id, params) => {
        const page = params?.page ?? 1;
        return makeUseHostScansResult({
          data: {
            data: page <= totalPages ? [{ id: "scan-1", name: "quick-scan", status: "completed" }] : [],
            pagination: { page, page_size: 5, total_items: totalPages * 5, total_pages: totalPages },
          },
        });
      });
      const { rerender } = render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]);
      const panel = screen.getByRole("dialog", { name: /host details/i });
      await userEvent.click(within(panel).getByRole("button", { name: /next →/i }));
      expect(within(panel).getByText("2 / 2")).toBeInTheDocument();

      totalPages = 1;
      rerender(<HostsPage />);
      expect(within(panel).getByText("quick-scan")).toBeInTheDocument();
    });

    it("shows the advertised mDNS model in Identity", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({ data: { ...mockFullHost, mdns_model: "MacBookPro18,3" } }),
      );
      const panel = await openPanel();
      const identity = within(panel).getByRole("heading", { name: /Identity/ }).closest("section")!;
      expect(within(identity).getByText("Model")).toBeInTheDocument();
      expect(within(identity).getByText("MacBookPro18,3")).toBeInTheDocument();
    });

    describe("DNS zone identity", () => {
      const zoneHost = {
        ...mockFullHost,
        display_name: "k8s-node-1.lab.local",
        display_name_source: "dns_zone" as const,
        name_candidates: [
          { name: "*.apps.lab.local", source: "dns_zone" as const, usable: false,
            not_usable_reason: "wildcard DNS record" },
          { name: "k8s-node-1.lab.local", source: "dns_zone" as const, usable: true },
          { name: "grafana.lab.local", source: "dns_zone" as const, usable: true },
          { name: "router.local", source: "ptr" as const, usable: true },
        ],
        dns_zone_records: [
          { id: "r2", zone_id: "z1", fqdn: "grafana.lab.local", record_type: "CNAME",
            value: "k8s-node-1.lab.local", zone_name: "lab.local", zone_label: "Lab" },
          { id: "r1", zone_id: "z1", fqdn: "k8s-node-1.lab.local", record_type: "A",
            value: "192.168.1.1", zone_name: "lab.local", zone_label: "Lab" },
          { id: "r3", zone_id: "z1", fqdn: "*.apps.lab.local", record_type: "A",
            value: "192.168.1.1", zone_name: "lab.local", zone_label: "lab.local" },
        ],
      };

      beforeEach(() => {
        mockUseHost.mockReturnValue(makeUseHostResult({ data: zoneHost }));
      });

      it("labels a display name chosen from a DNS zone", async () => {
        const panel = await openPanel();
        const identity = within(panel).getByRole("heading", { name: /Identity/ });
        expect(identity).toHaveTextContent("(DNS Zone)");
      });

      it("lists the host's zone names, address records before aliases", async () => {
        const panel = await openPanel();
        const list = within(panel).getByRole("list", { name: "DNS zone names" });
        const items = within(list).getAllByRole("listitem");
        expect(items.map((li) => li.textContent)).toEqual([
          "A*.apps.lab.local(wildcard)· lab.local",
          "Ak8s-node-1.lab.local· Lab (lab.local)",
          "CNAMEgrafana.lab.local→alias ofk8s-node-1.lab.local· Lab (lab.local)",
        ]);
      });

      it("shows dns_zone candidates and the zone names in the Identity tab", async () => {
        const panel = await openPanel();
        await userEvent.click(within(panel).getByRole("button", { name: "identity" }));

        const nameSources = within(panel).getByRole("table");
        const zoneBadges = within(nameSources).getAllByText("DNS Zone");
        expect(zoneBadges).toHaveLength(3);
        const wildcardRow = within(nameSources).getByText("*.apps.lab.local").closest("tr")!;
        expect(within(wildcardRow).getByText("wildcard DNS record")).toBeInTheDocument();
        const winner = within(nameSources).getByText("k8s-node-1.lab.local").closest("tr")!;
        expect(within(winner).getByText("selected")).toBeInTheDocument();
        expect(within(nameSources).getByText("PTR")).toBeInTheDocument();

        const lists = within(panel).getAllByRole("list", { name: "DNS zone names" });
        expect(lists.length).toBeGreaterThan(0);
        expect(within(lists[lists.length - 1]).getByText("grafana.lab.local")).toBeInTheDocument();
      });

      it("omits the zone names without zone records", async () => {
        mockUseHost.mockReturnValue(makeUseHostResult({ data: mockFullHost }));
        const panel = await openPanel();
        expect(within(panel).queryByRole("list", { name: "DNS zone names" })).toBeNull();
        expect(within(panel).queryByText("DNS names")).toBeNull();
      });
    });

    it("omits the model row when no mDNS model was reported", async () => {
      const panel = await openPanel();
      expect(within(panel).queryByText("Model")).not.toBeInTheDocument();
    });

    it("shows the host IP address in the panel header", async () => {
      const panel = await openPanel();
      // The IP appears in multiple places inside the panel (header, Identity row,
      // scan-history targets); getAllByText avoids the "multiple elements" error.
      expect(within(panel).getAllByText("192.168.1.1").length).toBeGreaterThan(
        0,
      );
    });

    it("closes on Escape", async () => {
      await openPanel();
      await userEvent.keyboard("{Escape}");
      expect(screen.queryByRole("dialog", { name: /host details/i })).not.toBeInTheDocument();
    });

    it("closes when the close button is clicked", async () => {
      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /close panel/i }),
      );
      expect(
        screen.queryByRole("dialog", { name: /host details/i }),
      ).not.toBeInTheDocument();
    });

    it("closes when the backdrop is clicked", async () => {
      render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]);
      // Target the backdrop div specifically (SVG icons also carry aria-hidden)
      const backdrop = document.querySelector(
        "div[aria-hidden='true']",
      ) as Element;
      await userEvent.click(backdrop);
      expect(
        screen.queryByRole("dialog", { name: /host details/i }),
      ).not.toBeInTheDocument();
    });

    it("shows the inferred device type with its confidence", async () => {
      const panel = await openPanel();
      expect(
        within(panel).getByRole("heading", { name: "Device type" }),
      ).toBeInTheDocument();
      expect(
        within(panel).getByText("Detected automatically (80% confidence)"),
      ).toBeInTheDocument();
      // Inferred, so the editor sits on "Automatic".
      expect(
        within(panel).getByRole("combobox", { name: /device type/i }),
      ).toHaveValue("");
    });

    it("sets a manual device type from the editor", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseSetDeviceType.mockReturnValue(
        makeMutationResult({ mutateAsync }) as unknown as ReturnType<
          typeof useSetDeviceType
        >,
      );
      const panel = await openPanel();
      await userEvent.selectOptions(
        within(panel).getByRole("combobox", { name: /device type/i }),
        "printer",
      );
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: "host-1",
        deviceType: "printer",
      });
    });

    it("clears a manual device type when Automatic is chosen", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseSetDeviceType.mockReturnValue(
        makeMutationResult({ mutateAsync }) as unknown as ReturnType<
          typeof useSetDeviceType
        >,
      );
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, device_type_source: "manual" },
        }),
      );
      const panel = await openPanel();
      const select = within(panel).getByRole("combobox", { name: /device type/i });
      expect(select).toHaveValue("router");
      await userEvent.selectOptions(select, "");
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: "host-1",
        deviceType: null,
      });
    });

    it("displays OS family and name from the full host response", async () => {
      const panel = await openPanel();
      expect(within(panel).getByText("Linux")).toBeInTheDocument();
      expect(within(panel).getByText("Linux 5.4")).toBeInTheDocument();
    });

    it("renders 'Member of' section when host belongs to networks", async () => {
      const { useHostNetworks } = await import(
        "../api/hooks/use-host-networks"
      );
      vi.mocked(useHostNetworks).mockReturnValue({
        data: [{ id: "a", name: "dmz", cidr: "10.0.0.0/24" }],
        isLoading: false,
        isError: false,
        error: null,
        isSuccess: true,
        fetchStatus: "idle",
      } as unknown as ReturnType<typeof useHostNetworks>);

      const panel = await openPanel();
      expect(within(panel).getByTestId("host-networks")).toBeInTheDocument();
      expect(within(panel).getByText("10.0.0.0/24")).toBeInTheDocument();
      expect(within(panel).getByText("dmz")).toBeInTheDocument();
    });

    it("hides 'Member of' section when host has no network memberships", async () => {
      const panel = await openPanel();
      expect(
        within(panel).queryByTestId("host-networks"),
      ).not.toBeInTheDocument();
    });

    it("offers to set the OS when none is known", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            os_family: undefined,
            os_name: undefined,
            os_version_detail: undefined,
          } as unknown as typeof mockFullHost,
        }),
      );
      const panel = await openPanel();
      expect(within(panel).getByText("Operating system")).toBeInTheDocument();
      expect(within(panel).getByRole("button", { name: /set os/i })).toBeInTheDocument();
    });

    it("marks a manual OS and shows nmap's guess beside it", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            os_family: "iOS",
            os_name: "Apple tvOS",
            os_source: "manual",
            os_detected: { family: "Embedded", name: "Microsoft Xbox 360 Dashboard" },
          } as unknown as typeof mockFullHost,
        }),
      );
      const panel = await openPanel();
      expect(within(panel).getByText("set manually")).toBeInTheDocument();
      expect(
        within(panel).getByText("nmap guessed: Microsoft Xbox 360 Dashboard (Embedded)"),
      ).toBeInTheDocument();
      expect(within(panel).getByRole("button", { name: "Automatic" })).toBeInTheDocument();
    });

    it("shows open ports from the full host response", async () => {
      const panel = await openPanel();
      // port 22 is open
      expect(within(panel).getByText("22")).toBeInTheDocument();
      expect(within(panel).getByText("ssh")).toBeInTheDocument();
    });

    it("shows closed ports in the closed/filtered section", async () => {
      const panel = await openPanel();
      // port 443 has state: "closed"
      expect(
        within(panel).getByText(/closed \/ filtered/i),
      ).toBeInTheDocument();
      expect(within(panel).getByText("443")).toBeInTheDocument();
    });

    it("marks a MAC read from the router's ARP table", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, mac_source: "arp_router" },
      }));
      const panel = within(await openPanel());
      expect(panel.getByText("(router ARP)")).toBeInTheDocument();
    });

    it("shows no source hint for a MAC seen locally", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, mac_source: "arp" },
      }));
      const panel = within(await openPanel());
      expect(panel.queryByText("(router ARP)")).not.toBeInTheDocument();
    });

    it("keeps host measurements separate from total scan duration", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, scan_duration_ms: 12000, scan_port_count: 100, automatic_tags: ["slow-scan"] },
      }));
      mockUseHostScans.mockReturnValue(makeUseHostScansResult({
        data: { data: [{ id: "s1", duration_ms: 55000, host_duration_ms: 9000, host_port_count: 300 }] },
      }));
      const panel = within(await openPanel());
      expect(panel.getByText("12.0 s · 120 ms/port")).toBeInTheDocument();
      expect(panel.getByText("Host time 9.0 s · 30 ms/port")).toBeInTheDocument();
      expect(panel.getByText("slow-scan")).toBeInTheDocument();
    });
    it("shows scan history entries", async () => {
      const panel = await openPanel();
      // The scan history renders the scan's status badge ("completed") which is
      // unique in the panel — the host's own status badge shows "up".
      expect(within(panel).getByText("completed")).toBeInTheDocument();
    });

    it("links scan comparisons to the host whose history is open", async () => {
      mockUseHostScans.mockReturnValue(makeUseHostScansResult({
        data: { data: [{ id: "baseline", name: "Baseline" }, { id: "current", name: "Current" }] },
      }));
      const panel = within(await openPanel());
      await userEvent.click(panel.getByRole("checkbox", { name: "Select scan Baseline" }));
      await userEvent.click(panel.getByRole("checkbox", { name: "Select scan Current" }));
      expect(panel.getByRole("link", { name: /compare/i })).toHaveAttribute(
        "href", `#/scans/diff?a=baseline&b=current&host_id=${mockFullHost.id}`,
      );
    });

    it("shows a long scan target list compactly in the scan history", async () => {
      const targets = Array.from({ length: 12 }, (_, i) => `10.0.1.${i + 1}`);
      mockUseHostScans.mockReturnValue({
        data: {
          data: [
            {
              id: "scan-many",
              name: "Network scan: Lab (10.0.0.0/23, 12 active hosts)",
              scan_type: "connect",
              status: "completed",
              targets,
              started_at: new Date().toISOString(),
              created_at: new Date().toISOString(),
            },
          ],
          pagination: { page: 1, page_size: 5, total_items: 1, total_pages: 1 },
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useHostScans>);

      const panel = await openPanel();
      const cell = within(panel).getByText("10.0.1.1, 10.0.1.2 +10 more");
      expect(cell).toHaveAttribute("title", targets.join(", "));
    });

    it("keeps the panel refreshing while one of its scans is pending", async () => {
      mockUseHostScans.mockReturnValue({
        data: {
          data: [
            {
              id: "scan-pending",
              name: "Host scan",
              scan_type: "connect",
              status: "running",
              targets: ["192.168.1.1"],
              created_at: new Date().toISOString(),
            },
          ],
          pagination: { page: 1, page_size: 5, total_items: 1, total_pages: 1 },
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useHostScans>);

      await openPanel();
      expect(vi.mocked(useHostScanRefresh)).toHaveBeenLastCalledWith(
        expect.any(String),
        true,
      );
    });

    it("keeps following a pending scan while an older history page is shown", async () => {
      const page = (n: number, status: string) =>
        ({
          data: {
            data: [
              {
                id: `scan-${n}`,
                name: `Scan on page ${n}`,
                scan_type: "connect",
                status,
                targets: ["192.168.1.1"],
                created_at: new Date().toISOString(),
              },
            ],
            pagination: { page: n, page_size: 5, total_items: 6, total_pages: 2 },
          },
          isLoading: false,
        }) as unknown as ReturnType<typeof useHostScans>;
      mockUseHostScans.mockImplementation((_id, params) =>
        params?.page === 2 ? page(2, "completed") : page(1, "running"),
      );

      await openPanel();
      await userEvent.click(screen.getByRole("button", { name: "Next →" }));

      expect(mockUseHostScans).toHaveBeenCalledWith(
        expect.any(String),
        expect.objectContaining({ page: 2 }),
      );
      expect(vi.mocked(useHostScanRefresh)).toHaveBeenLastCalledWith(expect.any(String), true);
    });

    it("does not poll when none of the host's scans is pending", async () => {
      await openPanel();
      const calls = vi.mocked(useHostScanRefresh).mock.calls;
      expect(calls.length).toBeGreaterThan(0);
      expect(calls[calls.length - 1][1]).toBe(false);
    });

    it("tells scans of one host apart by name, type, ports and age", async () => {
      const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
      mockUseHostScans.mockReturnValue({
        data: {
          data: [
            {
              id: "11111111-1111-4111-8111-111111111111",
              name: "smart-scan: os_detection",
              scan_type: "syn",
              ports_scanned: "22,80",
              status: "completed",
              progress: 100,
              targets: ["192.168.1.1"],
              started_at: ago(2 * 24 * 3600 * 1000),
              completed_at: ago(2 * 24 * 3600 * 1000 - 60000),
              created_at: ago(2 * 24 * 3600 * 1000),
            },
            {
              id: "22222222-2222-4222-8222-222222222222",
              name: "smart-scan: ports",
              scan_type: "connect",
              ports_scanned: "1-1024",
              status: "completed",
              progress: 100,
              targets: ["192.168.1.1"],
              started_at: ago(3600 * 1000),
              created_at: ago(3600 * 1000),
            },
          ],
          pagination: { page: 1, page_size: 5, total_items: 2, total_pages: 1 },
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useHostScans>);

      const panel = await openPanel();
      const osScan = within(panel).getByRole("link", {
        name: "smart-scan: os_detection",
      });
      const portScan = within(panel).getByRole("link", {
        name: "smart-scan: ports",
      });
      expect(osScan).toHaveAttribute(
        "href",
        "#/scans?scan=11111111-1111-4111-8111-111111111111",
      );
      expect(portScan).toHaveAttribute(
        "href",
        "#/scans?scan=22222222-2222-4222-8222-222222222222",
      );
      expect(within(panel).getByText(/syn · 22,80/)).toBeInTheDocument();
      expect(within(panel).getByText(/connect · 1-1024/)).toBeInTheDocument();
      expect(within(panel).getByText(/2d ago/)).toBeInTheDocument();
      expect(within(panel).getByText(/1h ago/)).toBeInTheDocument();
    });

    it("advances to the next scan history page when Next is clicked", async () => {
      mockUseHostScans.mockReturnValue({
        data: {
          data: [
            {
              id: "scan-1",
              name: "scan-one",
              scan_type: "connect",
              status: "completed",
              targets: ["192.168.1.1"],
              started_at: new Date().toISOString(),
              created_at: new Date().toISOString(),
            },
          ],
          pagination: {
            page: 1,
            page_size: 5,
            total_items: 10,
            total_pages: 2,
          },
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useHostScans>);

      const panel = await openPanel();
      const nextBtn = within(panel).getByRole("button", { name: "Next →" });
      await userEvent.click(nextBtn);

      expect(mockUseHostScans).toHaveBeenCalledWith(
        "host-1",
        expect.objectContaining({ page: 2 }),
      );
    });

    it("hides scan history pagination when there is only one page", async () => {
      // Default makeUseHostScansResult returns total_pages: 1
      const panel = await openPanel();
      // Pagination buttons should not be rendered
      expect(
        within(panel).queryByRole("button", { name: /← prev/i }),
      ).not.toBeInTheDocument();
    });

    // ── Inline hostname editing ───────────────────────────────────

    function getHostnameRow(panel: HTMLElement) {
      // Find the "Hostname" label span, then scope to its parent div row
      const label = within(panel).getByText("Hostname");
      return label.closest("div") as HTMLElement;
    }

    it("shows an edit button for the hostname field", async () => {
      const panel = await openPanel();
      expect(
        within(getHostnameRow(panel)).getByRole("button", { name: /^edit$/i }),
      ).toBeInTheDocument();
    });

    it("opens the hostname input when the edit button is clicked", async () => {
      const panel = await openPanel();
      await userEvent.click(
        within(getHostnameRow(panel)).getByRole("button", { name: /^edit$/i }),
      );
      expect(within(getHostnameRow(panel)).getByRole("textbox")).toBeInTheDocument();
    });

    it("calls updateHost with the new hostname when saved", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel();
      const hostnameRow = getHostnameRow(panel);
      await userEvent.click(
        within(hostnameRow).getByRole("button", { name: /^edit$/i }),
      );
      const input = within(hostnameRow).getByRole("textbox");
      await userEvent.clear(input);
      await userEvent.type(input, "new-hostname");
      await userEvent.keyboard("{Enter}");

      expect(mutateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({ hostname: "new-hostname" }),
        }),
      );
    });

    it("closes the hostname input without saving when cancelled", async () => {
      const mutateAsync = vi.fn();
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel();
      const hostnameRow = getHostnameRow(panel);
      await userEvent.click(
        within(hostnameRow).getByRole("button", { name: /^edit$/i }),
      );
      await userEvent.click(
        within(panel).getByRole("button", { name: /^cancel$/i }),
      );

      expect(mutateAsync).not.toHaveBeenCalled();
      expect(within(hostnameRow).queryByRole("textbox")).not.toBeInTheDocument();
    });

    // ── Delete flow ───────────────────────────────────────────────

    it("shows a delete button in the panel footer", async () => {
      const panel = await openPanel();
      // The initial delete trigger says "Delete host"
      expect(
        within(panel).getByRole("button", { name: /delete host/i }),
      ).toBeInTheDocument();
    });

    it("shows a confirmation prompt when delete is clicked", async () => {
      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /delete host/i }),
      );
      expect(
        within(panel).getByText(/permanently delete/i),
      ).toBeInTheDocument();
    });

    it("cancels delete when Cancel is clicked", async () => {
      const mutateAsync = vi.fn();
      mockUseDeleteHost.mockReturnValue(
        makeDeleteMutationResult({ mutateAsync }),
      );

      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /delete host/i }),
      );
      await userEvent.click(
        within(panel).getByRole("button", { name: /cancel/i }),
      );

      expect(mutateAsync).not.toHaveBeenCalled();
      expect(
        within(panel).queryByText(/permanently delete/i),
      ).not.toBeInTheDocument();
    });

    it("calls deleteHost and closes the panel on confirmation", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseDeleteHost.mockReturnValue(
        makeDeleteMutationResult({ mutateAsync }),
      );

      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /delete host/i }),
      );
      // The confirm button is a danger-variant Button labelled "Confirm"
      await userEvent.click(
        within(panel).getByRole("button", { name: "Confirm" }),
      );

      expect(mutateAsync).toHaveBeenCalledWith("host-1");
    });

    it("leaves focus on the table after deleting the host", async () => {
      const list = refetchable(
        makeUseHostsResult(),
        makeUseHostsResult({
          data: {
            data: mockHosts.slice(1),
            pagination: { page: 1, page_size: 25, total_items: 2, total_pages: 1 },
          },
        }),
      );
      mockUseHosts.mockImplementation(list.useList);
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: /delete host/i }));

      await userEvent.click(within(panel).getByRole("button", { name: "Confirm" }));

      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      list.arrive();
      expect(screen.getByRole("group", { name: "Hosts table" })).toHaveFocus();
    });

    // ── Scan this host button ─────────────────────────────────────

    it("opens the scan modal when 'Scan' is clicked", async () => {
      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /^scan$/i }),
      );
      expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
    });

    // ── Smart Scan button ──────────────────────────────────────────

    it("renders a Smart Scan button in the panel footer", async () => {
      await openPanel();
      expect(
        screen.getByRole("button", { name: /smart scan/i }),
      ).toBeInTheDocument();
    });

    it("opens the preview modal when Smart Scan is clicked and stage data is available", async () => {
      mockUseSmartScanStage.mockReturnValue({
        data: {
          stage: "os_detection",
          scan_type: "syn",
          ports: "22,80,443",
          os_detection: true,
          reason: "no OS information",
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useSmartScanStage>);

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      expect(screen.getByTestId("smart-scan-preview-modal")).toBeInTheDocument();
    });

    it("disables the Smart Scan button when a scan is already pending", async () => {
      mockUseHostScans.mockReturnValue({
        data: {
          data: [{ id: "s1", status: "pending" }],
          total: 1,
          page: 1,
          page_size: 5,
          total_pages: 1,
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useHostScans>);

      await openPanel();
      const btn = screen.getByRole("button", { name: /smart scan/i });
      expect(btn).toBeDisabled();
    });

    it("calls triggerSmartScan when the preview modal confirm button is clicked", async () => {
      const mockTrigger = vi.fn().mockResolvedValue({ queued: true, scan_id: "scan-123" });
      mockUseTriggerSmartScan.mockReturnValue({
        mutateAsync: mockTrigger,
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);
      mockUseSmartScanStage.mockReturnValue({
        data: { stage: "port_expansion", scan_type: "connect", ports: "1-1024", reason: "no ports" },
        isLoading: false,
      } as unknown as ReturnType<typeof useSmartScanStage>);

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /run smart scan/i }),
      );
      expect(mockTrigger).toHaveBeenCalledWith("host-1");
    });

    it("opens the queued smart scan beside the host panel", async () => {
      mockUseTriggerSmartScan.mockReturnValue({
        mutateAsync: vi
          .fn()
          .mockResolvedValue({ queued: true, scan_id: "scan-123" }),
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);
      mockUseSmartScanStage.mockReturnValue({
        data: {
          stage: "port_expansion",
          scan_type: "connect",
          ports: "1-1024",
          reason: "no ports",
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useSmartScanStage>);

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /run smart scan/i }),
      );

      expect(await screen.findByTestId("host-scan-panel")).toHaveTextContent(
        "scan-123",
      );
      // The host panel stays open next to it.
      expect(
        screen.getByRole("dialog", { name: /host details/i }),
      ).toBeInTheDocument();
    });

    it("opens the run-scan dialog prefilled when the scan panel offers a rescan", async () => {
      mockUseTriggerSmartScan.mockReturnValue({
        mutateAsync: vi
          .fn()
          .mockResolvedValue({ queued: true, scan_id: "scan-123" }),
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);
      mockUseSmartScanStage.mockReturnValue({
        data: {
          stage: "port_expansion",
          scan_type: "connect",
          ports: "1-1024",
          reason: "no ports",
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useSmartScanStage>);

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /run smart scan/i }),
      );
      await userEvent.click(
        await screen.findByRole("button", { name: "Rescan targets" }),
      );

      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(
        "10.0.0.1, 10.0.0.2",
      );
    });

    it("opens no scan panel when the smart scan was not needed", async () => {
      mockUseTriggerSmartScan.mockReturnValue({
        mutateAsync: vi.fn().mockResolvedValue({ queued: false }),
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);
      mockUseSmartScanStage.mockReturnValue({
        data: {
          stage: "port_expansion",
          scan_type: "connect",
          ports: "1-1024",
          reason: "no ports",
        },
        isLoading: false,
      } as unknown as ReturnType<typeof useSmartScanStage>);

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /run smart scan/i }),
      );

      expect(screen.queryByTestId("host-scan-panel")).not.toBeInTheDocument();
    });

    it("keeps the selected host on mixed rescans and drops it when its address is replaced", async () => {
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: /^scan$/i }));
      const click = (name: string) => userEvent.click(screen.getByRole("button", { name }));
      await click("Submit scan");
      await click("Rescan mixed targets");
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent("10.0.0.2, 192.168.1.1");
      expect(screen.getByTestId("scan-owners")).toHaveTextContent('{"192.168.1.1":"host-1"}');
      await click("Submit scan");
      await click("Rescan targets");
      expect(screen.getByTestId("scan-owners")).toBeEmptyDOMElement();
    });

    it("drops the docked scan when the host panel closes, so reopening shows none", async () => {
      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /^scan$/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /^submit scan$/i }),
      );
      expect(screen.getByTestId("host-scan-panel")).toBeInTheDocument();

      await userEvent.click(
        within(screen.getByRole("dialog", { name: /host details/i })).getByRole(
          "button",
          { name: /close/i },
        ),
      );
      await userEvent.click(screen.getAllByRole("row")[1]);
      expect(screen.getByRole("dialog", { name: /host details/i })).toBeInTheDocument();
      expect(screen.queryByTestId("host-scan-panel")).not.toBeInTheDocument();
    });

    it("does not dock a scan that was created but could not be started", async () => {
      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /^scan$/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /fails to start/i }),
      );
      expect(screen.queryByTestId("host-scan-panel")).not.toBeInTheDocument();
    });

    it("opens a scan started from the host panel beside it, until closed", async () => {
      const panel = await openPanel();
      await userEvent.click(
        within(panel).getByRole("button", { name: /^scan$/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /^submit scan$/i }),
      );

      expect(screen.getByTestId("host-scan-panel")).toHaveTextContent(
        "scan-new",
      );
      // The host panel stays open while the scan runs.
      expect(
        screen.getByRole("dialog", { name: /host details/i }),
      ).toBeInTheDocument();
      await userEvent.click(
        screen.getByRole("button", { name: /close scan panel/i }),
      );
      expect(screen.queryByTestId("host-scan-panel")).not.toBeInTheDocument();
    });

    // ── Device card ────────────────────────────────────────────────

    it("hides the device section when host has no device_id", async () => {
      // mockFullHost has no device_id by default
      const panel = await openPanel();
      expect(within(panel).queryByTestId("device-section")).not.toBeInTheDocument();
    });

    it("shows IP vacated badge and hides scan buttons when ip_vacated is true", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            status: "gone",
            ip_vacated: true,
          } as unknown as typeof mockFullHost,
        }),
      );
      const panel = await openPanel();
      expect(within(panel).getByText("IP vacated")).toBeInTheDocument();
      expect(within(panel).queryByRole("button", { name: /^scan$/i })).not.toBeInTheDocument();
    });

    it("shows device name as a link when host has device_id", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            device_id: "device-uuid-1",
            device_name: "Office Router",
          } as typeof mockFullHost,
        }),
      );

      const panel = await openPanel();
      const deviceSection = within(panel).getByTestId("device-section");
      const link = within(deviceSection).getByRole("link", { name: "Office Router" });
      expect(link).toBeInTheDocument();
      expect(link).toHaveAttribute("href", "#/devices/device-uuid-1");
    });

    it("shows a Detach button when host has device_id", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            device_id: "device-uuid-1",
            device_name: "Office Router",
          } as typeof mockFullHost,
        }),
      );

      const panel = await openPanel();
      const deviceSection = within(panel).getByTestId("device-section");
      expect(
        within(deviceSection).getByRole("button", { name: /detach/i }),
      ).toBeInTheDocument();
    });

    it("calls detachHost and shows success toast when Detach is clicked", async () => {
      const detachMutateAsync = vi.fn().mockResolvedValue(undefined);
      mockUseDetachHost.mockReturnValue({
        mutateAsync: detachMutateAsync,
        isPending: false,
      } as unknown as ReturnType<typeof useDetachHost>);
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            device_id: "device-uuid-1",
            device_name: "Office Router",
          } as typeof mockFullHost,
        }),
      );

      const panel = await openPanel();
      const deviceSection = within(panel).getByTestId("device-section");
      await userEvent.click(
        within(deviceSection).getByRole("button", { name: /detach/i }),
      );

      expect(detachMutateAsync).toHaveBeenCalledWith({
        deviceId: "device-uuid-1",
        hostId: "host-1",
      });
      expect(mockToastSuccess).toHaveBeenCalledWith("Host detached from device.");
    });

    it("shows error toast when detach fails", async () => {
      const detachMutateAsync = vi
        .fn()
        .mockRejectedValue(new Error("Network error"));
      mockUseDetachHost.mockReturnValue({
        mutateAsync: detachMutateAsync,
        isPending: false,
      } as unknown as ReturnType<typeof useDetachHost>);
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: {
            ...mockFullHost,
            device_id: "device-uuid-1",
            device_name: "Office Router",
          } as typeof mockFullHost,
        }),
      );

      const panel = await openPanel();
      const deviceSection = within(panel).getByTestId("device-section");
      await userEvent.click(
        within(deviceSection).getByRole("button", { name: /detach/i }),
      );

      expect(mockToastError).toHaveBeenCalledWith("Network error");
    });

    it.each([true, false])("toggles the VIP flag from %s without changing other fields", async (isVIP) => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, is_vip: isVIP, vip_reason: "MetalLB" },
      }));
      const panel = within(await openPanel());
      const checkbox = panel.getByLabelText("Floating VIP / cluster address");
      if (isVIP) {
        expect(checkbox).toBeChecked();
        expect(panel.getByText("VIP")).toBeInTheDocument();
        expect(panel.getByText("MetalLB")).toBeInTheDocument();
      } else {
        expect(checkbox).not.toBeChecked();
        expect(panel.queryByText("VIP")).not.toBeInTheDocument();
      }
      expect(panel.queryByText("Possible floating VIP")).not.toBeInTheDocument();
      await userEvent.click(checkbox);
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { is_vip: !isVIP },
      });
    });

    it("shows a VIP hint and waits for the editor to mark the host", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, vip_hint: "Virtual MAC prefix (VRRP/CARP)" },
      }));
      const panel = within(await openPanel());
      expect(panel.getByText("Possible floating VIP")).toBeInTheDocument();
      expect(panel.getByText(/Virtual MAC prefix/)).toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
      await userEvent.click(panel.getByRole("button", { name: "Mark as VIP" }));
      expect(mutateAsync).toHaveBeenCalledWith({ hostId: mockFullHost.id, body: { is_vip: true } });
    });

    it("keeps the VIP flag unchanged on failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("unavailable"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = within(await openPanel());
      const checkbox = panel.getByLabelText("Floating VIP / cluster address");
      await userEvent.click(checkbox);
      expect(checkbox).not.toBeChecked();
      expect(mockToastError).toHaveBeenCalledWith("Failed to update the VIP flag.");
    });

    it.each([true, false])("changes only scheduled exclusion from %s", async (excluded) => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, exclude_scheduled_scans: excluded },
      }));
      const panel = await openPanel();
      const checkbox = within(panel).getByLabelText("Exclude from scheduled scans");
      if (excluded) expect(checkbox).toBeChecked();
      else expect(checkbox).not.toBeChecked();
      await userEvent.click(checkbox);
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { exclude_scheduled_scans: !excluded },
      });
    });

    it("keeps the existing scheduled exclusion on update failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("unavailable"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = await openPanel();
      const checkbox = within(panel).getByLabelText("Exclude from scheduled scans");
      await userEvent.click(checkbox);
      expect(checkbox).not.toBeChecked();
      expect(mockToastError).toHaveBeenCalledWith("Failed to update scheduled scan exclusion.");
    });

    // ── Notes section ─────────────────────────────────────────────

    it("shows the Notes section in the detail panel", async () => {
      const panel = await openPanel();
      expect(within(panel).getByTestId("notes-section")).toBeInTheDocument();
    });

    it("shows 'No notes.' placeholder when notes are absent", async () => {
      const panel = await openPanel();
      expect(within(panel).getByText("No notes.")).toBeInTheDocument();
    });

    it("shows notes text when host has notes", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, notes: "This is a test server." },
        }),
      );
      const panel = await openPanel();
      expect(within(panel).getByText("This is a test server.")).toBeInTheDocument();
    });

    it("does not show the legacy description field as notes", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, description: "Legacy description." },
        }),
      );
      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      expect(within(notesSection).getByText("No notes.")).toBeInTheDocument();
      expect(within(notesSection).queryByText("Legacy description.")).not.toBeInTheDocument();
    });

    it("enters edit mode for notes when the edit button is clicked", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, notes: "Initial notes." },
        }),
      );
      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      expect(within(notesSection).getByRole("textbox")).toBeInTheDocument();
    });

    it("saves notes via updateHost when Ctrl+Enter is pressed", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, notes: "Old notes." },
        }),
      );

      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      const textarea = within(notesSection).getByRole("textbox");
      await userEvent.clear(textarea);
      await userEvent.type(textarea, "New notes.");
      await userEvent.keyboard("{Control>}{Enter}{/Control}");

      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { notes: "New notes." },
      });
      expect(mockToastSuccess).toHaveBeenCalledWith("Notes updated.");
    });

    it("clears notes by sending an empty string", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, notes: "Old notes." },
        }),
      );

      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      await userEvent.clear(within(notesSection).getByRole("textbox"));
      await userEvent.keyboard("{Control>}{Enter}{/Control}");

      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { notes: "" },
      });
    });

    it("keeps the editor open and shows the error when saving notes fails", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("notes too long (max 10000 characters)"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      await userEvent.type(within(notesSection).getByRole("textbox"), "Too long.");
      await userEvent.keyboard("{Control>}{Enter}{/Control}");

      expect(
        await within(notesSection).findByText("notes too long (max 10000 characters)"),
      ).toBeInTheDocument();
      expect(within(notesSection).getByRole("textbox")).toBeInTheDocument();
      expect(mockToastSuccess).not.toHaveBeenCalledWith("Notes updated.");
    });

    it("saves notes and still acts on the click that left the field", async () => {
      const mutateAsync = vi.fn(() => new Promise<never>(() => {}));
      // Each caller gets its own pending state, as with the real hook.
      mockUseUpdateHost.mockImplementation(() => {
        const [isPending, setPending] = useState(false);
        return makeMutationResult({
          isPending,
          mutateAsync: (...args: Parameters<typeof mutateAsync>) => {
            setPending(true);
            return mutateAsync(...args);
          },
        });
      });

      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      await userEvent.click(within(notesSection).getAllByRole("button", { name: /edit/i })[0]);
      await userEvent.type(within(notesSection).getByRole("textbox"), "rack 4");
      await userEvent.click(within(panel).getByLabelText("Exclude from scheduled scans"));

      expect(mutateAsync.mock.calls).toEqual([
        [{ hostId: mockFullHost.id, body: { notes: "rack 4" } }],
        [{ hostId: mockFullHost.id, body: { exclude_scheduled_scans: true } }],
      ]);
    });

    it("saves notes on the click that closes the panel, and reports a failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("Network error"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel();
      const notesSection = within(panel).getByTestId("notes-section");
      await userEvent.click(within(notesSection).getAllByRole("button", { name: /edit/i })[0]);
      await userEvent.type(within(notesSection).getByRole("textbox"), "rack 4");
      await userEvent.click(within(panel).getByRole("button", { name: /close/i }));

      expect(panel).not.toBeInTheDocument();
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId: mockFullHost.id,
        body: { notes: "rack 4" },
      });
      expect(mockToastError).toHaveBeenCalledWith("Notes were not saved.");
    });
  });

  // ── Hostname cell inline editing (table row) ─────────────────

  it("shows hostname value in the hostname cell", () => {
    render(<HostsPage />);
    expect(screen.getByText("router.local")).toBeInTheDocument();
  });

  it("entering edit mode on hostname cell does not open the detail panel", async () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    // The hostname cell is index 2 in the data row
    const cells = within(rows[1]).getAllByRole("cell");
    const hostnameCell = cells[2];
    // Click the edit button inside the hostname cell
    const editBtns = within(hostnameCell).getAllByRole("button", { name: /edit/i });
    await userEvent.click(editBtns[0]);
    // The input should be visible inside the cell
    expect(within(hostnameCell).getByRole("textbox")).toBeInTheDocument();
    // The detail panel should NOT have opened
    expect(
      screen.queryByRole("dialog", { name: /host details/i }),
    ).not.toBeInTheDocument();
  });

  it("calls updateHostInline when hostname is edited and Enter is pressed", async () => {
    const mutateAsync = vi.fn().mockResolvedValue({});
    mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    const hostnameCell = cells[2];
    const editBtns = within(hostnameCell).getAllByRole("button", { name: /edit/i });
    await userEvent.click(editBtns[0]);
    const input = within(hostnameCell).getByRole("textbox");
    await userEvent.clear(input);
    await userEvent.type(input, "new-hostname");
    await userEvent.keyboard("{Enter}");

    expect(mutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({
        hostId: "host-1",
        body: expect.objectContaining({ hostname: "new-hostname" }),
      }),
    );
  });

  it("sends an empty hostname when the inline hostname is cleared", async () => {
    const mutateAsync = vi.fn().mockResolvedValue({});
    mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    const hostnameCell = cells[2];
    const editBtns = within(hostnameCell).getAllByRole("button", { name: /edit/i });
    await userEvent.click(editBtns[0]);
    const input = within(hostnameCell).getByRole("textbox");
    await userEvent.clear(input);
    await userEvent.keyboard("{Enter}");

    expect(mutateAsync).toHaveBeenCalledWith(
      expect.objectContaining({ hostId: "host-1", body: { hostname: "" } }),
    );
  });

  // ── Scan selected (bulk scan) ─────────────────────────────────

  it("does not show the Scan selected button when nothing is selected", () => {
    render(<HostsPage />);
    expect(
      screen.queryByRole("button", { name: /scan selected/i }),
    ).not.toBeInTheDocument();
  });

  it("shows the Scan selected button after checking a host row", async () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const checkbox = within(rows[1]).getByRole("checkbox");
    await userEvent.click(checkbox);
    expect(
      screen.getByRole("button", { name: /scan selected/i }),
    ).toBeInTheDocument();
  });

  it("opens the scan modal with initialTargets when Scan selected is clicked", async () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const checkbox = within(rows[1]).getByRole("checkbox");
    await userEvent.click(checkbox);
    await userEvent.click(
      screen.getByRole("button", { name: /scan selected/i }),
    );
    expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
    expect(screen.getByTestId("bulk-scan-targets")).toHaveTextContent(
      "192.168.1.1",
    );
  });

  it("passes all selected IPs when multiple hosts are checked", async () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(within(rows[1]).getByRole("checkbox"));
    await userEvent.click(within(rows[2]).getByRole("checkbox"));
    await userEvent.click(
      screen.getByRole("button", { name: /scan selected/i }),
    );
    const targets = screen.getByTestId("bulk-scan-targets").textContent ?? "";
    expect(targets).toContain("192.168.1.1");
    expect(targets).toContain("192.168.1.2");
  });

  it("closes the scan modal when it calls onClose", async () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(within(rows[1]).getByRole("checkbox"));
    await userEvent.click(
      screen.getByRole("button", { name: /scan selected/i }),
    );
    await userEvent.click(
      screen.getByRole("button", { name: /close scan modal/i }),
    );
    expect(screen.queryByTestId("run-scan-modal")).not.toBeInTheDocument();
  });

  it("renders the column toggle button", () => {
    // ColumnToggle is mocked to null — just verify the page renders without error
    render(<HostsPage />);
    expect(screen.getByRole("table")).toBeInTheDocument();
  });

  it("renders keyboard nav container with tabIndex 0", () => {
    render(<HostsPage />);
    // containerProps mock sets tabIndex: 0 on the wrapping div
    const navDiv = document.querySelector('[tabindex="0"]');
    expect(navDiv).toBeInTheDocument();
  });

  it("renders the Advanced filter button", () => {
    render(<HostsPage />);
    expect(
      screen.getByRole("button", { name: "Advanced filter" }),
    ).toBeInTheDocument();
  });

  it("lets the filter bar's buttons wrap", () => {
    render(<HostsPage />);
    // The row's width sets the width of the whole bar below sm. jsdom has no
    // layout, so this pins the classes and not the result.
    expect(
      screen.getByRole("button", { name: "Advanced filter" }).parentElement,
    ).toHaveClass("flex-wrap", "justify-end");
  });

  it("shows FilterBuilder when the Advanced filter button is clicked", async () => {
    const user = userEvent.setup();
    render(<HostsPage />);

    expect(screen.queryByTestId("filter-builder")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Advanced filter" }));
    expect(screen.getByTestId("filter-builder")).toBeInTheDocument();
  });

  it("shows the active filter chip after a filter is applied and builder is closed", async () => {
    const user = userEvent.setup();
    render(<HostsPage />);

    // Open the filter builder
    await user.click(screen.getByRole("button", { name: "Advanced filter" }));

    // Apply a filter via the mock builder's Apply button
    await user.click(screen.getByRole("button", { name: "Apply filter" }));

    // Close the filter builder so the chip becomes visible
    await user.click(screen.getByRole("button", { name: "Advanced filter" }));

    // The active filter chip should now be visible
    expect(screen.getByText("Active filter:")).toBeInTheDocument();
  });

  describe("link that filters by a group's name", () => {
    const groupId = "50000000-0000-4000-8000-000000000001";
    const byGroup = (value: string): FilterGroup => ({
      op: "AND",
      conditions: [{ field: "group", cmp: "is", value }],
    });
    const showGroups = (result: { data?: { id: string; name: string }[]; isLoading?: boolean }) =>
      vi.mocked(useGroups).mockReturnValue(result as unknown as ReturnType<typeof useGroups>);
    const failed = { data: undefined, isError: true };

    beforeEach(() => urlState.reset({ filter: serializeFilter(byGroup("Servers")) }));
    afterEach(() => showGroups({ data: [] }));

    it("asks the API for the group's ID", () => {
      showGroups({ data: [{ id: groupId, name: "Servers" }] });
      render(<HostsPage />);
      expect(mockUseHosts).toHaveBeenLastCalledWith(
        expect.objectContaining({ filter: JSON.stringify(byGroup(groupId)), enabled: true }),
      );
    });

    it("holds the request and shows the list as loading until the groups are known", () => {
      showGroups({ data: undefined, isLoading: true });
      mockUseHosts.mockReturnValue(makeUseHostsResult({ data: undefined }));
      const { container } = render(<HostsPage />);
      expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ enabled: false }));
      expect(container.querySelector(".animate-pulse")).toBeInTheDocument();
    });

    it("fails for a name no group has, instead of listing all hosts", () => {
      showGroups({ data: [] });
      mockUseHosts.mockReturnValue(makeUseHostsResult(failed));
      render(<HostsPage />);
      expect(mockUseHosts).toHaveBeenLastCalledWith(
        expect.objectContaining({ filter: JSON.stringify(byGroup("Servers")), enabled: true }),
      );
      expect(screen.getByText("Failed to load hosts.")).toBeInTheDocument();
    });
  });

  it("keeps host actions unavailable when a linked host cannot be loaded", () => {
    mockUseSearch.mockReturnValue({ hostId: "10000000-0000-4000-8000-000000000000", certPort: 443 });
    mockUseHost.mockReturnValue(makeUseHostResult({ data: undefined, isError: true, error: new Error("unavailable") }));
    render(<HostsPage />);
    expect(screen.getByText("Failed to load host details.")).toBeInTheDocument();
    expect(screen.queryByText("Delete host")).not.toBeInTheDocument();
  });

  it("says a linked host no longer exists when the API returns 404", () => {
    mockUseSearch.mockReturnValue({ hostId: "10000000-0000-4000-8000-000000000000", certPort: 443 });
    mockUseHost.mockReturnValue(makeUseHostResult({
      data: undefined, isError: true, error: new ApiError(404, { message: "host not found" }),
    }));
    render(<HostsPage />);
    expect(screen.getByText("This host no longer exists.")).toBeInTheDocument();
    expect(screen.queryByText("Failed to load host details.")).not.toBeInTheDocument();
  });

  describe("certificate detail rows", () => {
    const id = "10000000-0000-4000-8000-000000000000";

    function showCert(extra: Record<string, unknown>) {
      mockUseSearch.mockReturnValue({ hostId: id, certPort: 443 });
      mockUseHost.mockReturnValue(makeUseHostResult({ data: {
        ...mockFullHost, id,
        ports: [{ port: 443, protocol: "tcp", state: "open", service: "https" }],
        certificates: [{ id: "c", port: 443, subject_cn: "a.test", not_after: "2030-01-02T00:00:00Z", ...extra }],
      } }));
      render(<HostsPage />);
    }

    it("shows the validity start, lifetime and last observation", () => {
      showCert({ not_before: "2030-01-01T00:00:00Z", scanned_at: "2026-02-01T00:00:00Z" });
      expect(screen.getByText(/^Valid from:/)).toHaveTextContent("2030-01-01 00:00:00 UTC");
      expect(screen.getByText("Lifetime: 1d 0h")).toBeInTheDocument();
      expect(screen.getByText(/^Last observed:/)).toHaveTextContent("2026-02-01 00:00:00 UTC");
    });

    it("leaves out rows for values that were not recorded", () => {
      showCert({});
      expect(screen.queryByText(/^Valid from:/)).not.toBeInTheDocument();
      expect(screen.queryByText(/^Lifetime:/)).not.toBeInTheDocument();
      expect(screen.queryByText(/^Last observed:/)).not.toBeInTheDocument();
      expect(screen.getAllByText("observation time unknown").length).toBeGreaterThan(0);
    });
  });

  describe("certificate urgency colors", () => {
    const id = "10000000-0000-4000-8000-000000000000";
    const DAY = 86_400_000;
    const NOW = Date.parse("2026-03-01T12:00:00Z");

    function hostWithCert(notAfter: string) {
      return makeUseHostResult({ data: {
        ...mockFullHost, id,
        ports: [{ port: 443, protocol: "tcp", state: "open", service: "https" }],
        certificates: [{ id: "c", port: 443, subject_cn: "a.test", not_after: notAfter,
          scanned_at: "2026-02-01T00:00:00Z" }],
      } });
    }

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
      vi.setSystemTime(NOW);
      mockUseSearch.mockReturnValue({ hostId: id });
    });
    afterEach(() => { vi.useRealTimers(); });

    it("tints the TLS list and port row countdowns with the shared urgency color", () => {
      mockUseHost.mockReturnValue(hostWithCert(new Date(NOW + 10 * DAY).toISOString()));
      render(<HostsPage />);
      const times = Array.from(document.querySelectorAll("time.text-\\[\\#f97316\\]"));
      expect(times.length).toBeGreaterThan(0);
      expect(screen.getByText("TLS Certificates")).toBeInTheDocument();
    });

    it("flips the port-row badge to urgent after the clock ticks into the 30-day window", () => {
      // 31 days and 30 seconds left: not urgent yet.
      mockUseHost.mockReturnValue(hostWithCert(new Date(NOW + 31 * DAY + 30_000).toISOString()));
      render(<HostsPage />);
      const badge = () => screen.getByTitle("Show certificate details");
      expect(badge().className).not.toContain("text-warning");
      act(() => { vi.advanceTimersByTime(60_000); });
      expect(badge().className).toContain("text-warning");
    });
  });

  it("reports a missing certificate on a host that still exists", () => {
    mockUseSearch.mockReturnValue({ hostId: "10000000-0000-4000-8000-000000000000", certPort: 8443 });
    render(<HostsPage />);
    expect(screen.getByText(/No certificate is currently recorded for port 8443/)).toBeInTheDocument();
  });

  it("opens an off-page certificate by host ID and focuses its port", () => {
    const id = "10000000-0000-4000-8000-000000000000";
    mockUseSearch.mockReturnValue({ hostId: id, certPort: 8443 });
    mockUseHost.mockReturnValue(makeUseHostResult({ data: {
      ...mockFullHost, id, certificates: [
        { id: "a", port: 443 },
        { id: "b", port: 8443, subject_cn: "example.test" },
      ],
    } }));
    render(<HostsPage />);
    expect(mockUseHost).toHaveBeenCalledWith(id);
    expect(document.activeElement).toHaveTextContent("Port 8443");
    expect(document.activeElement).not.toHaveTextContent("Port 443");
  });

  it("initialises the active filter from the ?filter= URL param", () => {
    const group: FilterGroup = {
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    };
    mockUseSearch.mockReturnValue({ filter: serializeFilter(group) });

    render(<HostsPage />);

    expect(screen.getByTestId("filter-builder")).toBeInTheDocument();
    // The first query must already carry the filter, not a follow-up render.
    expect(mockUseHosts.mock.calls[0][0]).toEqual(
      expect.objectContaining({ filter: JSON.stringify(group) }),
    );
  });

  it("ignores an undecodable ?filter= URL param", () => {
    mockUseSearch.mockReturnValue({ filter: "not-a-valid-filter" });

    render(<HostsPage />);

    expect(screen.queryByTestId("filter-builder")).not.toBeInTheDocument();
    expect(mockUseHosts).not.toHaveBeenCalledWith(
      expect.objectContaining({ filter: expect.anything() }),
    );
  });

  // ── Bulk classification (#1413, #1414, #1350) ─────────────────

  describe("bulk classification", () => {
    async function setupBulkMocks() {
      const hooks = await import("../api/hooks/use-hosts");
      const setType = vi.fn().mockResolvedValue({ updated: 3, device_type: "smart_home" });
      const reclassifyAll = vi.fn().mockResolvedValue({ queued: 42 });
      vi.mocked(hooks.useBulkSetDeviceType).mockReturnValue({
        mutateAsync: setType,
        isPending: false,
      } as unknown as ReturnType<typeof hooks.useBulkSetDeviceType>);
      vi.mocked(hooks.useReclassifyAllDeviceTypes).mockReturnValue({
        mutateAsync: reclassifyAll,
        isPending: false,
      } as unknown as ReturnType<typeof hooks.useReclassifyAllDeviceTypes>);
      return { setType, reclassifyAll };
    }

    it("sets the device type of the selected hosts", async () => {
      const { setType } = await setupBulkMocks();
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: "Set device type…" }));
      const dialog = screen.getByRole("dialog", { name: "Set device type" });
      expect(within(dialog).getByText(/1 host selected on this page/)).toBeInTheDocument();
      await userEvent.selectOptions(within(dialog).getByRole("combobox"), "smart_home");
      await userEvent.click(within(dialog).getByRole("button", { name: "Apply to 1 host" }));
      expect(setType).toHaveBeenCalledWith({
        scope: { hostIds: ["host-1"] },
        deviceType: "smart_home",
      });
    });

    it("deletes the selected hosts only after a confirmation that names their number", async () => {
      await setupBulkMocks();
      const mutateAsync = vi.fn().mockResolvedValue({ deleted: 2 });
      mockUseBulkDeleteHosts.mockReturnValue(makeBulkDeleteMutationResult({ mutateAsync }));
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByLabelText("Select 192.168.1.2"));

      await userEvent.click(screen.getByRole("button", { name: /delete selected/i }));
      let dialog = screen.getByRole("dialog", { name: "Delete 2 hosts?" });
      await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
      expect(screen.getByText("2 selected")).toBeInTheDocument();

      await userEvent.click(screen.getByRole("button", { name: /delete selected/i }));
      dialog = screen.getByRole("dialog", { name: "Delete 2 hosts?" });
      await userEvent.click(within(dialog).getByRole("button", { name: "Delete 2 hosts" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(["host-1", "host-2"]);
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(screen.queryByText("2 selected")).not.toBeInTheDocument();
    });

    it("keeps the delete confirmation and the selection when deleting fails", async () => {
      await setupBulkMocks();
      const mutateAsync = vi.fn().mockRejectedValue(new Error("database is down"));
      mockUseBulkDeleteHosts.mockReturnValue(makeBulkDeleteMutationResult({ mutateAsync }));
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: /delete selected/i }));
      await userEvent.click(screen.getByRole("button", { name: "Delete 1 host" }));
      expect(mutateAsync).toHaveBeenCalledOnce();
      expect(screen.getByRole("dialog", { name: "Delete 1 host?" })).toBeInTheDocument();
      expect(screen.getByText("1 selected")).toBeInTheDocument();
    });

    it("closes the delete confirmation when a refetch drops a selected host", async () => {
      await setupBulkMocks();
      const { rerender } = render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: /delete selected/i }));
      expect(screen.getByRole("dialog", { name: "Delete 1 host?" })).toBeInTheDocument();

      mockUseHosts.mockReturnValue(
        makeUseHostsResult({
          data: {
            data: mockHosts.slice(1),
            pagination: { page: 1, page_size: 25, total_items: 2, total_pages: 1 },
          },
        }),
      );
      rerender(<HostsPage />);
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      // Selecting another host does not bring it back.
      await userEvent.click(screen.getByLabelText("Select 192.168.1.2"));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("offers every matching host once the whole page is selected", async () => {
      const { setType } = await setupBulkMocks();
      mockUseHosts.mockReturnValue(
        makeUseHostsResult({
          data: {
            data: mockHosts,
            pagination: { page: 1, page_size: 25, total_items: 60, total_pages: 3 },
          },
        }),
      );
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
      expect(screen.getByText("3 selected")).toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching hosts" }));

      expect(screen.getByText("All 60 matching hosts selected")).toBeInTheDocument();
      // Page-only actions are hidden while the selection covers every match.
      expect(screen.queryByRole("button", { name: /scan selected/i })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /delete selected/i })).not.toBeInTheDocument();

      await userEvent.click(screen.getByRole("button", { name: "Set device type…" }));
      const dialog = screen.getByRole("dialog", { name: "Set device type" });
      expect(within(dialog).getByText(/every host matching the current filter/)).toBeInTheDocument();
      await userEvent.click(within(dialog).getByRole("button", { name: "Apply to 60 hosts" }));
      expect(setType).toHaveBeenCalledWith({ scope: { filters: {} }, deviceType: "automatic" });
      // A successful change clears the selection.
      await waitFor(() => expect(screen.queryByText(/selected/)).not.toBeInTheDocument());
    });

    function manyMatches(total: number) {
      mockUseHosts.mockReturnValue(
        makeUseHostsResult({
          data: {
            data: mockHosts,
            pagination: { page: 1, page_size: 25, total_items: total, total_pages: 3 },
          },
        }),
      );
    }

    it("drops selection on navigation and when an equal-sized page replaces the rows", async () => {
      await setupBulkMocks();
      manyMatches(60);
      const view = render(<HostsPage />);
      const box = screen.getByLabelText("Select all hosts on this page");
      await userEvent.click(box);
      expect(box).toBeChecked();
      act(() => urlState.reset({ page: 2 }));
      expect(box).not.toBeChecked();
      await userEvent.click(box);
      const result = makeUseHostsResult();
      mockUseHosts.mockReturnValue(makeUseHostsResult({
        data: {
          ...result.data!,
          data: mockHosts.slice(0, 3).map((host) => ({ ...host, id: "new-" + host.id })),
        },
      }));
      view.rerender(<HostsPage />);
      expect(box).not.toBeChecked();
      expect(screen.queryByText("3 selected")).not.toBeInTheDocument();
    });

    it("goes back to the page selection", async () => {
      await setupBulkMocks();
      manyMatches(60);
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
      await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching hosts" }));
      await userEvent.click(screen.getByRole("button", { name: "Select only this page (3)" }));
      expect(screen.getByText("3 selected")).toBeInTheDocument();
    });

    it("does not bring back every matching host after the selection is cleared", async () => {
      await setupBulkMocks();
      manyMatches(60);
      render(<HostsPage />);
      const pageBox = screen.getByLabelText("Select all hosts on this page");
      await userEvent.click(pageBox);
      await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching hosts" }));
      await userEvent.click(screen.getByRole("button", { name: "Clear" }));
      await userEvent.click(pageBox);
      expect(screen.getByText("3 selected")).toBeInTheDocument();
      expect(screen.queryByText(/All 60 matching hosts selected/)).not.toBeInTheDocument();
    });

    it("asks to narrow the filter when more hosts match than one change allows", async () => {
      await setupBulkMocks();
      manyMatches(501);
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
      expect(screen.queryByRole("button", { name: /select all 501/i })).not.toBeInTheDocument();
      expect(screen.getByText(/501 hosts match; narrow the filter to 500 or fewer/)).toBeInTheDocument();
    });

    it("reclassifies every host matching the filter", async () => {
      const { reclassifyAll } = await setupBulkMocks();
      render(<HostsPage />);
      await userEvent.selectOptions(screen.getByRole("combobox", { name: /filter by status/i }), "up");
      await userEvent.click(screen.getByRole("button", { name: "Reclassify" }));
      const dialog = screen.getByRole("dialog", { name: "Reclassify device types" });
      await userEvent.click(within(dialog).getByRole("button", { name: "Reclassify" }));
      expect(reclassifyAll).toHaveBeenCalledWith({ status: "up" });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Reclassify device types" })).not.toBeInTheDocument(),
      );
    });
  });
});

// ── URL state (#1388) ─────────────────────────────────────────────

describe("HostsPage URL state", () => {
  const HOST_UUID = "10000000-0000-4000-8000-000000000001";
  const statusSelect = () => screen.getByRole("combobox", { name: /filter by status/i });
  const manyPages = () =>
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: mockHosts,
          pagination: { page: 1, page_size: 25, total_items: 58, total_pages: 3 },
        },
      }),
    );

  it("reads the list view from the URL", () => {
    urlState.reset({
      q: "router",
      status: "down",
      os: "Linux",
      type: "router",
      vendor: "acme",
      class: "low",
      sort: "ip_address",
      order: "asc",
      page: 2,
      size: 50,
    });
    manyPages();
    render(<HostsPage />);
    expect(screen.getByRole("textbox", { name: /search hosts/i })).toHaveValue("router");
    expect(statusSelect()).toHaveValue("down");
    expect(screen.getByRole("combobox", { name: /filter by os/i })).toHaveValue("Linux");
    expect(screen.getByRole("combobox", { name: /filter by device type/i })).toHaveValue("router");
    expect(screen.getByRole("combobox", { name: /filter by classification/i })).toHaveValue("low");
    expect(screen.getByRole("textbox", { name: /filter by vendor/i })).toHaveValue("acme");
    expect(screen.getByRole("combobox", { name: /rows per page/i })).toHaveValue("50");
    expect(screen.getByText(/Page 2 of 3/)).toBeInTheDocument();
    expect(mockUseHosts).toHaveBeenLastCalledWith({
      page: 2,
      page_size: 50,
      sort_by: "ip_address",
      sort_order: "asc",
      status: "down",
      search: "router",
      os: "Linux",
      device_type: "router",
      vendor: "acme",
      max_confidence: 59,
      enabled: true,
    });
  });

  it("shows the network from the URL and clears it", async () => {
    urlState.reset({ net: "10.0.20.0/24", page: 2 });
    manyPages();
    render(<HostsPage />);
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ network: "10.0.20.0/24", page: 2 }),
    );
    expect(screen.getByText("10.0.20.0/24")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Clear network filter" }));
    expect(urlState.search).toEqual({});
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.not.objectContaining({ network: expect.anything() }),
    );
    expect(screen.queryByText("10.0.20.0/24")).not.toBeInTheDocument();
  });

  it("uses the defaults, and keeps the URL empty, when nothing is set", () => {
    render(<HostsPage />);
    expect(mockUseHosts).toHaveBeenLastCalledWith({
      page: 1,
      page_size: 25,
      sort_by: "last_seen",
      sort_order: "desc",
      enabled: true,
    });
    expect(urlState.search).toEqual({});
  });

  it("pushes a history entry for a dropdown change and drops the default again", async () => {
    render(<HostsPage />);
    await userEvent.selectOptions(statusSelect(), "up");
    expect(urlState.search).toEqual({ status: "up" });
    expect(urlState.length).toBe(2);
    await userEvent.selectOptions(statusSelect(), "all");
    expect(urlState.search).toEqual({});
  });

  it("returns to page 1 when a filter changes", async () => {
    urlState.reset({ page: 3 });
    manyPages();
    render(<HostsPage />);
    await userEvent.selectOptions(statusSelect(), "up");
    expect(urlState.search).toEqual({ status: "up" });
  });

  it("writes typed search text with replace once typing pauses", async () => {
    render(<HostsPage />);
    const input = screen.getByRole("textbox", { name: /search hosts/i });
    await userEvent.type(input, "10.0");
    expect(urlState.search).toEqual({});
    await waitFor(() => expect(urlState.search).toEqual({ q: "10.0" }));
    // One entry for the whole typing, not one per keystroke.
    expect(urlState.length).toBe(1);
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ search: "10.0" }));
  });

  it("writes the vendor text with replace", async () => {
    render(<HostsPage />);
    await userEvent.type(screen.getByRole("textbox", { name: /filter by vendor/i }), "cisco");
    await waitFor(() => expect(urlState.search).toEqual({ vendor: "cisco" }));
    expect(urlState.length).toBe(1);
  });

  it("puts the sort in the URL and omits the default sort", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: /IP Address/ }));
    expect(urlState.search).toEqual({ sort: "ip_address", order: "desc" });
    await userEvent.click(screen.getByRole("columnheader", { name: /IP Address/ }));
    expect(urlState.search).toEqual({ sort: "ip_address", order: "asc" });
    await userEvent.click(screen.getByRole("columnheader", { name: /Last Seen/ }));
    expect(urlState.search).toEqual({});
  });

  it("puts the page and the page size in the URL", async () => {
    manyPages();
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /next page/i }));
    expect(urlState.search).toEqual({ page: 2 });
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /rows per page/i }), "100");
    // A new page size starts again from page 1.
    expect(urlState.search).toEqual({ size: 100 });
  });

  it("puts the advanced filter in the URL", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /advanced filter/i }));
    await userEvent.click(screen.getByRole("button", { name: "Apply filter" }));
    expect(urlState.search).toEqual({
      filter: serializeFilter({
        op: "AND",
        conditions: [{ field: "status", cmp: "is", value: "up" }],
      }),
    });
  });

  it("filters by a clicked tag with characters outside Latin-1", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { data: [{ ...mockHosts[0], tags: ["サーバー"] }] },
    }));
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: "サーバー" }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({
        filter: JSON.stringify({
          op: "AND",
          conditions: [{ field: "tags", cmp: "contains", value: "サーバー" }],
        }),
      }),
    );
  });

  it("restores the previous view on Back, including the typed text", async () => {
    render(<HostsPage />);
    await userEvent.type(screen.getByRole("textbox", { name: /search hosts/i }), "abc");
    await waitFor(() => expect(urlState.search).toEqual({ q: "abc" }));
    await userEvent.selectOptions(statusSelect(), "up");
    expect(urlState.search).toEqual({ q: "abc", status: "up" });

    act(() => urlState.back());
    expect(statusSelect()).toHaveValue("all");
    expect(screen.getByRole("textbox", { name: /search hosts/i })).toHaveValue("abc");
    // The typed search replaced the first entry rather than adding one.
    expect(urlState.search).toEqual({ q: "abc" });
  });

  it("clamps a page past the end with replace", async () => {
    urlState.reset({ page: 9 });
    manyPages();
    render(<HostsPage />);
    await waitFor(() => expect(urlState.search).toEqual({ page: 3 }));
    expect(urlState.length).toBe(1);
  });

  // ── Open host ────────────────────────────────────────────────

  it("opens a host by putting hostId in the URL, and Back closes the panel", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getAllByRole("row")[1]!);
    expect(urlState.search).toEqual({ hostId: "host-1" });
    expect(urlState.length).toBe(2);

    act(() => urlState.back());
    expect(screen.queryByRole("dialog", { name: /host details/i })).not.toBeInTheDocument();
    expect(urlState.search).toEqual({});
  });

  it("keeps the list view in the URL when a host is opened and closed", async () => {
    urlState.reset({ status: "up", page: 2 });
    manyPages();
    render(<HostsPage />);
    await userEvent.click(screen.getAllByRole("row")[1]!);
    expect(urlState.search).toEqual({ status: "up", page: 2, hostId: "host-1" });
    await userEvent.click(
      within(screen.getByRole("dialog", { name: /host details/i })).getByRole("button", {
        name: "Close panel",
      }),
    );
    expect(urlState.search).toEqual({ status: "up", page: 2 });
  });

  it("opens the host named in the URL together with the list view", () => {
    urlState.reset({ hostId: HOST_UUID, status: "up", page: 2 });
    manyPages();
    render(<HostsPage />);
    expect(screen.getByRole("dialog", { name: /host details/i })).toBeInTheDocument();
    expect(statusSelect()).toHaveValue("up");
    expect(screen.getByText(/Page 2 of 3/)).toBeInTheDocument();
  });

  // ── Total count ──────────────────────────────────────────────

  it("shows the total number of hosts", () => {
    mockUseHosts.mockReturnValue(
      makeUseHostsResult({
        data: {
          data: mockHosts,
          pagination: { page: 1, page_size: 25, total_items: 58, total_pages: 3 },
        },
      }),
    );
    render(<HostsPage />);
    expect(screen.getByText("58 hosts")).toBeInTheDocument();
  });

  it("shows 'N of M hosts' while a filter narrows the list", () => {
    urlState.reset({ status: "up" });
    mockUseStatsSummary.mockReturnValue({
      data: { hosts_by_os_family: [], hosts_by_status: { up: 3, down: 55 } },
    } as unknown as ReturnType<typeof useStatsSummary>);
    render(<HostsPage />);
    expect(screen.getByText("3 of 58 hosts")).toBeInTheDocument();
  });

  // ── Selection (#1350) ────────────────────────────────────────

  it("clears the selection when a filter changes", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    await userEvent.selectOptions(statusSelect(), "up");
    expect(screen.queryByText("3 selected")).not.toBeInTheDocument();
  });

  it("clears the selection when Back changes the filters", async () => {
    render(<HostsPage />);
    await userEvent.selectOptions(statusSelect(), "up");
    await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
    expect(screen.getByText("3 selected")).toBeInTheDocument();
    act(() => urlState.back());
    expect(screen.queryByText("3 selected")).not.toBeInTheDocument();
  });

  it("clears the selection when only the page changes", async () => {
    manyPages();
    render(<HostsPage />);
    await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
    await userEvent.click(screen.getByRole("button", { name: /next page/i }));
    expect(screen.queryByText("3 selected")).not.toBeInTheDocument();
  });

  // ── Previous / next host ─────────────────────────────────────

  describe("previous and next host", () => {
    // Five hosts on two pages of three and two; the mock follows the page param.
    const page1 = mockHosts.slice(0, 3);
    const page2 = [
      { ...mockHosts[0]!, id: "host-4", ip_address: "192.168.1.4" },
      { ...mockHosts[0]!, id: "host-5", ip_address: "192.168.1.5" },
    ];
    function twoPages() {
      mockUseHosts.mockImplementation(((params: { page?: number }) =>
        makeUseHostsResult({
          data: {
            data: params.page === 2 ? page2 : page1,
            pagination: {
              page: params.page ?? 1,
              page_size: 3,
              total_items: 5,
              total_pages: 2,
            },
          },
        })) as never);
    }
    const prev = () => screen.getByRole("button", { name: "Previous host" });
    const next = () => screen.getByRole("button", { name: "Next host" });

    it("shows the position and disables Previous on the first host", () => {
      urlState.reset({ hostId: "host-1", size: 3 });
      twoPages();
      render(<HostsPage />);
      expect(within(screen.getByRole("dialog", { name: /host details/i })).getByText("1 of 5")).toBeInTheDocument();
      expect(prev()).toBeDisabled();
      expect(next()).toBeEnabled();
    });

    it("moves to the next host, keeping the list view and replacing the entry", async () => {
      urlState.reset({ status: "up", size: 3 });
      twoPages();
      render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]!);
      const entries = urlState.length;
      await userEvent.click(next());
      expect(urlState.search).toEqual({ status: "up", size: 3, hostId: "host-2" });
      expect(urlState.length).toBe(entries);
      expect(screen.getByText("2 of 5")).toBeInTheDocument();
      await userEvent.click(prev());
      expect(urlState.search).toEqual({ status: "up", size: 3, hostId: "host-1" });
    });

    it("Back closes the panel after stepping through hosts", async () => {
      twoPages();
      render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]!);
      await userEvent.click(next());
      await userEvent.click(next());
      act(() => urlState.back());
      expect(urlState.search).toEqual({});
      expect(screen.queryByRole("dialog", { name: /host details/i })).not.toBeInTheDocument();
    });

    it("waits for both navigation and the new rows before stepping", async () => {
      urlState.reset({ hostId: "host-3", size: 3 });
      twoPages();
      const view = render(<HostsPage />);
      const oldPage = mockUseHosts.mock.results.at(-1)!.value;
      urlState.navigate.mockResolvedValueOnce(undefined);
      await userEvent.click(next());
      expect(urlState.navigate).toHaveBeenCalledTimes(1);

      mockUseHosts.mockReturnValue(oldPage);
      act(() => urlState.reset({ hostId: "host-3", size: 3, page: 2 }));
      expect(urlState.search.hostId).toBe("host-3");
      twoPages();
      view.rerender(<HostsPage />);
      expect(urlState.search.hostId).toBe("host-4");
    });

    it("continues on the next page from the last host of a page", async () => {
      urlState.reset({ hostId: "host-3", size: 3 });
      twoPages();
      render(<HostsPage />);
      expect(screen.getByText("3 of 5")).toBeInTheDocument();
      await userEvent.click(next());
      await waitFor(() =>
        expect(urlState.search).toEqual({ size: 3, page: 2, hostId: "host-4" }),
      );
      expect(screen.getByText("4 of 5")).toBeInTheDocument();
    });

    it("continues on the previous page from the first host of a page", async () => {
      urlState.reset({ hostId: "host-4", page: 2, size: 3 });
      twoPages();
      render(<HostsPage />);
      await userEvent.click(prev());
      await waitFor(() => expect(urlState.search).toEqual({ size: 3, hostId: "host-3" }));
    });

    it("disables Next on the last host of the last page", () => {
      urlState.reset({ hostId: "host-5", page: 2, size: 3 });
      twoPages();
      render(<HostsPage />);
      expect(screen.getByText("5 of 5")).toBeInTheDocument();
      expect(next()).toBeDisabled();
      expect(prev()).toBeEnabled();
    });

    it("offers no stepping for a host that is not in the list", () => {
      urlState.reset({ hostId: "host-elsewhere" });
      render(<HostsPage />);
      expect(screen.getByRole("dialog", { name: /host details/i })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Next host" })).not.toBeInTheDocument();
    });

    it("drops the certificate port when switching to another host", async () => {
      urlState.reset({ hostId: "host-1", certPort: 443, size: 3 });
      twoPages();
      render(<HostsPage />);
      await userEvent.click(next());
      expect(urlState.search).toEqual({ size: 3, hostId: "host-2" });
    });

    it("drops the certificate port when opening a host from the list", async () => {
      urlState.reset({ hostId: "host-1", certPort: 443 });
      render(<HostsPage />);
      await userEvent.click(
        within(screen.getByRole("dialog", { name: /host details/i })).getByRole("button", { name: "Close panel" }),
      );
      await userEvent.click(screen.getAllByRole("row")[2]!);
      expect(urlState.search).toEqual({ hostId: "host-2" });
    });

    it("does not open a host on the next page after the panel was closed", async () => {
      urlState.reset({ hostId: "host-3", size: 3 });
      mockUseHosts.mockImplementation(((params: { page?: number }) =>
        makeUseHostsResult({
          data: {
            data: params.page === 2 ? page2 : page1,
            // The next page loads late: it still reports page 1.
            pagination: { page: 1, page_size: 3, total_items: 5, total_pages: 2 },
          },
        })) as never);
      render(<HostsPage />);
      await userEvent.click(next());
      expect(urlState.search).toEqual({ size: 3, page: 2, hostId: "host-3" });
      await userEvent.click(
        within(screen.getByRole("dialog", { name: /host details/i })).getByRole("button", { name: "Close panel" }),
      );
      // The page now reports itself as loaded.
      mockUseHosts.mockImplementation(((params: { page?: number }) =>
        makeUseHostsResult({
          data: {
            data: params.page === 2 ? page2 : page1,
            pagination: { page: params.page ?? 1, page_size: 3, total_items: 5, total_pages: 2 },
          },
        })) as never);
      await userEvent.selectOptions(screen.getByRole("combobox", { name: /filter by status/i }), "up");
      expect(urlState.search.hostId).toBeUndefined();
    });
  });

  describe("role-aware controls", () => {
    function signIn(role: "admin" | "operator" | "readonly") {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
    }

    async function openPanel() {
      render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]!);
      return screen.getByRole("dialog", { name: /host details/i });
    }

    it.each(["readonly", "operator"] as const)(
      "shows a %s no host write controls in the list",
      (role) => {
        signIn(role);
        render(<HostsPage />);
        expect(screen.queryByRole("button", { name: "Reclassify" })).not.toBeInTheDocument();
        // Hostnames are plain text, not inline editors.
        expect(screen.getByText("router.local")).toBeInTheDocument();
        expect(screen.queryAllByRole("button", { name: "Edit" })).toHaveLength(0);
      },
    );

    it("shows a reader no selection or scan controls but keeps export", () => {
      signIn("readonly");
      render(<HostsPage />);
      expect(screen.queryByLabelText("Select 192.168.1.1")).not.toBeInTheDocument();
      expect(screen.queryByLabelText("Select all hosts on this page")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New scan" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Scan 192.168.1.1" })).not.toBeInTheDocument();
      expect(screen.getAllByRole("button", { name: /export/i }).length).toBeGreaterThan(0);
    });

    it("lets an operator select hosts to scan but not change them", async () => {
      signIn("operator");
      render(<HostsPage />);
      expect(screen.getByRole("button", { name: "New scan" })).toBeInTheDocument();
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      expect(screen.getByRole("button", { name: /scan selected/i })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Set device type…" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Set OS…" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /add to group/i })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /delete selected/i })).not.toBeInTheDocument();
    });

    it("shows an admin every bulk action", async () => {
      signIn("admin");
      render(<HostsPage />);
      expect(screen.getByRole("button", { name: "Reclassify" })).toBeInTheDocument();
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      expect(screen.getByRole("button", { name: "Set device type…" })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Set OS…" })).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /delete selected/i })).toBeInTheDocument();
    });

    it.each(["readonly", "operator"] as const)(
      "shows a %s no host write controls or alerts in the panel",
      async (role) => {
        signIn(role);
        mockUseHost.mockReturnValue(
          makeUseHostResult({
            data: {
              ...mockFullHost,
              notes: "rack 4",
              exclude_scheduled_scans: true,
              tags: ["prod"],
              device_id: "dev-1",
              device_name: "Router",
            },
          }),
        );
        const panel = await openPanel();
        expect(within(panel).queryByRole("button", { name: "alerts" })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: /delete host/i })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: "Detach" })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: /add to group/i })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("combobox", { name: "Device type" })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: /reclassify/i })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: /(edit|set) os/i })).not.toBeInTheDocument();
        expect(within(panel).queryAllByRole("button", { name: "Edit" })).toHaveLength(0);
        expect(within(panel).queryByRole("button", { name: 'Remove tag "prod"' })).not.toBeInTheDocument();
        expect(within(panel).getByText("rack 4")).toBeInTheDocument();
        expect(within(panel).getByText("Excluded from scheduled scans")).toBeInTheDocument();
        expect(within(panel).queryByLabelText("Exclude from scheduled scans")).not.toBeInTheDocument();
        expect(within(panel).getByText("prod")).toBeInTheDocument();
        expect(vi.mocked(useHostAlertRules)).not.toHaveBeenCalled();
      },
    );

    it.each([true, false])("shows VIP information without write controls to readers (VIP %s)", async (isVIP) => {
      signIn("readonly");
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, is_vip: isVIP, vip_hint: "Virtual MAC prefix (HSRP)" },
      }));
      const panel = within(await openPanel());
      expect(panel.getByText(isVIP ? "VIP" : "Possible floating VIP")).toBeInTheDocument();
      expect(panel.queryByLabelText("Floating VIP / cluster address")).not.toBeInTheDocument();
      expect(panel.queryByRole("button", { name: "Mark as VIP" })).not.toBeInTheDocument();
    });

    it("keeps scanning in the panel for an operator but not a reader", async () => {
      signIn("operator");
      const panel = await openPanel();
      expect(within(panel).getByRole("button", { name: "Scan" })).toBeInTheDocument();
      expect(within(panel).getByRole("button", { name: /smart scan/i })).toBeInTheDocument();
    });

    it("hides scanning in the panel from a reader", async () => {
      signIn("readonly");
      const panel = await openPanel();
      expect(within(panel).queryByRole("button", { name: "Scan" })).not.toBeInTheDocument();
      expect(within(panel).queryByRole("button", { name: /smart scan/i })).not.toBeInTheDocument();
    });

    it("shows an admin the host write controls and alerts", async () => {
      signIn("admin");
      const panel = await openPanel();
      expect(within(panel).getByRole("button", { name: /delete host/i })).toBeInTheDocument();
      expect(within(panel).getByRole("combobox", { name: "Device type" })).toBeInTheDocument();
      await userEvent.click(within(panel).getByRole("button", { name: "alerts" }));
      expect(vi.mocked(useHostAlertRules)).toHaveBeenCalledWith("host-1");
    });

    it("closes only the alert rule form on Escape, keeping the draft", async () => {
      signIn("admin");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: "alerts" }));
      await userEvent.click(within(panel).getByRole("button", { name: "+ Add Rule" }));
      const url = within(panel).getByPlaceholderText("https://hooks.example.com/...");
      await userEvent.type(url, "https://example.com/hook");
      await userEvent.keyboard("{Escape}");
      expect(url).not.toBeInTheDocument();
      expect(screen.getByRole("dialog", { name: /host details/i })).toBeInTheDocument();
      await userEvent.click(within(panel).getByRole("button", { name: "+ Add Rule" }));
      expect(within(panel).getByPlaceholderText("https://hooks.example.com/...")).toHaveValue(
        "https://example.com/hook",
      );
    });

    it("lets an operator refresh a host's identity but not rename it", async () => {
      signIn("operator");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: "identity" }));
      expect(within(panel).queryByRole("textbox", { name: "Custom name" })).not.toBeInTheDocument();
      expect(within(panel).getByRole("button", { name: /refresh identity now/i })).toBeInTheDocument();
    });

    it("shows a reader the identity without rename or refresh", async () => {
      signIn("readonly");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: "identity" }));
      expect(within(panel).queryByRole("textbox", { name: "Custom name" })).not.toBeInTheDocument();
      expect(within(panel).queryByRole("button", { name: /refresh identity now/i })).not.toBeInTheDocument();
    });

    it("shows an admin the custom name editor", async () => {
      signIn("admin");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: "identity" }));
      expect(within(panel).getByRole("textbox", { name: "Custom name" })).toBeInTheDocument();
    });

    it("does not fetch alert rules before the session check answers", async () => {
      resetAuthForTests();
      const panel = await openPanel();
      expect(within(panel).queryByRole("button", { name: "alerts" })).not.toBeInTheDocument();
      expect(vi.mocked(useHostAlertRules)).not.toHaveBeenCalled();
    });
  });

  describe("vacated IP hosts", () => {
    it("shows IP vacated badge, disables row Scan, and hides bulk Scan when only vacated hosts are selected", async () => {
      vi.mocked(useHosts).mockReturnValue({
        data: {
          data: [
            {
              ...mockHosts[0]!,
              id: "host-vacated",
              ip_address: "192.168.1.42",
              ip_vacated: true,
              status: "gone",
            },
          ],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
        },
        isLoading: false,
        isError: false,
      } as unknown as ReturnType<typeof useHosts>);

      render(<HostsPage />);
      expect(screen.getByText("IP vacated")).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Scan 192.168.1.42" }),
      ).toBeDisabled();

      await userEvent.click(
        screen.getByRole("checkbox", { name: "Select 192.168.1.42" }),
      );
      expect(
        screen.queryByRole("button", { name: /^scan selected/i }),
      ).not.toBeInTheDocument();
    });
  });
});

describe("HostsPage keyboard", () => {
  it("marks the row the arrow keys highlight and names it on the table", async () => {
    const user = userEvent.setup();
    render(<HostsPage />);
    const table = screen.getByRole("group", { name: "Hosts table" });
    await tabTo(user, table);

    await user.keyboard("{ArrowDown}{ArrowDown}");

    expectHighlighted(table, 1);
  });
});
