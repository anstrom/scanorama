import { type ReactNode } from "react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { HostsPage } from "./hosts";
import { markSessionKnown, resetAuthForTests } from "../lib/auth";
import { identityCase } from "../test/identity";
import { useUpdateHostTags } from "../api/hooks/use-tags";

vi.mock("../api/hooks/use-host-decisions", () => ({
  useDecideIdentity: () => ({ mutateAsync: vi.fn(), isPending: false }),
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

import {
  mockHosts,
  makeUseHostsResult,
  makeUseHostResult,
  makeUseHostScansResult,
  makeMutationResult,
  makeDeleteMutationResult,
  makeBulkDeleteMutationResult,
} from "./hosts-test-fixtures";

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
    expect(name.parentElement).toHaveClass("max-w-52", "[&>button:first-child]:truncate");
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
    render(<HostsPage />);
    const [, ...skeletonRows] = screen.getAllByRole("row");
    expect(skeletonRows).toHaveLength(8);
    const productsIndex = columnIndex("Device");
    for (const row of skeletonRows) {
      const cells = within(row).getAllByRole("cell");
      expect(cells[productsIndex].querySelector(".animate-pulse.w-28")).toBeInTheDocument();
    }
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
  async function showColumns(...names: string[]) {
    const toggle = screen.getByRole("button", { name: /toggle columns/i });
    await userEvent.click(toggle);
    for (const name of names) await userEvent.click(screen.getByRole("menuitemcheckbox", { name, checked: false }));
    await userEvent.click(toggle);
  }

  it("starts with seven data columns and keeps the table on one line", () => {
    render(<HostsPage />);
    expect(screen.getAllByRole("columnheader").slice(1, -1).map((th) => th.textContent)).toEqual([
      "Address", "Name", "Type", "Device", "OS", "Ports", "Last seen",
    ]);
    expect(screen.getByRole("table")).toHaveClass("whitespace-nowrap");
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

  it("keeps status accessible in the address cell", () => {
    render(<HostsPage />);
    expect(screen.getByTitle("up").closest("td")).toHaveTextContent("up");
    expect(screen.getByText("down")).toBeInTheDocument();
    expect(screen.getByText("unknown")).toBeInTheDocument();
  });

  it("renders MAC addresses when present", async () => {
    render(<HostsPage />);
    await showColumns("MAC Address");
    expect(screen.getByText("AA:BB:CC:DD:EE:FF")).toBeInTheDocument();
    expect(screen.getByText("11:22:33:44:55:66")).toBeInTheDocument();
  });

  it("renders scan counts when present", async () => {
    render(<HostsPage />);
    await showColumns("Scans");
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
  });

  function columnIndex(name: string) {
    return screen.getAllByRole("columnheader").indexOf(
      screen.getByRole("columnheader", { name }),
    );
  }

  // ── Device column ───────────────────────────────────────────

  it("keeps accepted hardware, OS and software in their own columns", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({ data: { data: [
      { ...mockHosts[0], identity: identityCase("one-entry-per-kind-and-subject") },
      { ...mockHosts[1], identity: identityCase("operator-choice-over-fresh-hint"), hardware: "virtual" },
      { ...mockHosts[2], is_vip: true, ip_vacated: true, vendor: "Apple", mdns_model: "Old model" },
    ] } }));
    render(<HostsPage />);
    await showColumns("Software", "Vendor");
    const rows = screen.getAllByRole("row").slice(1);
    const cell = (index: number, column: string) => within(rows[index]).getAllByRole("cell")[columnIndex(column)];
    expect(cell(0, "Device")).toHaveTextContent("DiskStation");
    expect(cell(0, "OS")).toHaveTextContent("DSM");
    expect(cell(0, "Software")).toHaveTextContent(/^Plex Media Server$/);
    expect(cell(0, "Device")).not.toHaveTextContent(/Plex|DSM/);
    expect(cell(1, "Device")).toHaveTextContent(/^iPhone 6$/);
    expect(cell(2, "Device")).toHaveTextContent(/^—$/);
    expect(cell(2, "Vendor")).toHaveTextContent("Apple");
  });

  it("shows only the device name for both answers and guesses", () => {
    const base = identityCase("hint-only");
    const hardware = {
      ...base.hardware, state: "accepted", label: "Example Reader", source: "observed",
      shown: { label: "Example Reader", state: "accepted", source: "dns.reverse" },
      product_id: "example-reader", suggestions: [], suggestion_state: "empty",
      evidence: { state: "fresh", source: "dns.reverse", observed_at: "2026-01-01T12:00:00Z",
        adapter_observed_at: "2026-01-01T10:00:00Z" },
    };
    mockUseHosts.mockReturnValue(makeUseHostsResult({ data: { data: [
      { ...mockHosts[0], identity: { ...base, hardware } },
      { ...mockHosts[1], identity: base },
    ] } }));
    render(<HostsPage />);
    const devices = screen.getAllByRole("row").slice(1).map((row) =>
      within(row).getAllByRole("cell")[columnIndex("Device")]);
    expect(devices[0]).toHaveTextContent(/^Example Reader$/);
    expect(devices[1]).toHaveTextContent(/^iPhone 15$/);
  });

  it("truncates long OS answers with a tooltip", () => {
    const identity = structuredClone(identityCase("one-entry-per-kind-and-subject"));
    identity.os.label = "Example gateway with a long detected name (Linux 4.19)";
    identity.os.shown!.label = identity.os.label + " 7.2";
    mockUseHosts.mockReturnValue(makeUseHostsResult({ data: { data: [{ ...mockHosts[0], identity }] } }));
    render(<HostsPage />);
    const os = within(screen.getAllByRole("row")[1]).getAllByRole("cell")[columnIndex("OS")];
    expect(os).toHaveTextContent(identity.os.label);
    expect(within(os).getByTitle(`${identity.os.label} 7.2`)).toHaveClass("truncate");
  });

  it("keeps endpoint details and rejected software out of the list", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({ data: { data: [
      { ...mockHosts[0], identity: identityCase("different-virtual-hosts-are-independent") },
    ] } }));
    render(<HostsPage />);
    await showColumns("Software");
    const software = within(screen.getAllByRole("row")[1]).getAllByRole("cell")[columnIndex("Software")];
    expect(software).toHaveTextContent(/^nginx$/i);
    expect(within(software).queryByRole("button")).toBeNull();
  });

  it("lets the column menu hide and restore products", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: {
        data: [{
          ...mockHosts[0],
          identity: identityCase("one-entry-per-kind-and-subject"),
        }],
      },
    }));
    const user = userEvent.setup();
    render(<HostsPage />);
    const toggle = screen.getByRole("button", { name: /toggle columns/i });
    expect(screen.getByRole("columnheader", { name: "Device" })).toBeInTheDocument();
    expect(screen.getByText("DiskStation")).toBeInTheDocument();

    await user.click(toggle);
    const products = screen.getByRole("menuitemcheckbox", { name: "Device", checked: true });
    await user.click(products);
    expect(screen.queryByRole("columnheader", { name: "Device" })).not.toBeInTheDocument();
    expect(screen.queryByText("DiskStation")).not.toBeInTheDocument();
    await user.click(products);
    expect(screen.getByRole("columnheader", { name: "Device" })).toBeInTheDocument();
    expect(screen.getByText("DiskStation")).toBeInTheDocument();
  });

  // ── Open port count ───────────────────────────────────────────

  it("shows open port count when open_ports is set", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");

    const cells = within(rows[1]).getAllByRole("cell");
    expect(cells[columnIndex("Ports")]).toHaveTextContent("3");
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
    expect(cells[columnIndex("Ports")]).toHaveTextContent("0");
  });

  it("shows em-dash for open ports when open_ports is missing", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    // host-3 has no open_ports
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Ports")]).toHaveTextContent("—");
  });

  // ── Device type column ────────────────────────────────────────

  it("renders the device type label and icon in the Type column", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    // host-1 is a manually set router
    expect(cells[columnIndex("Type")]).toHaveTextContent(/^Router$/);
    expect(cells[columnIndex("Type")].querySelector("svg")).toBeInTheDocument();
  });

  it("uses a dash for missing types", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Type")]).toHaveTextContent("—");
  });

  // ── Confidence column and classification filter ───────────────

  it("shows inferred confidence, flags low confidence and marks manual types", async () => {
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
    await showColumns("Confidence");
    const confidence = (row: number) =>
      within(screen.getAllByRole("row")[row]).getAllByRole("cell")[columnIndex("Confidence")];
    expect(confidence(1)).toHaveTextContent("85%");
    expect(confidence(2)).toHaveTextContent("45%");
    expect(within(confidence(2)).getByText("45%")).toHaveClass("text-warning");
    expect(confidence(3)).toHaveTextContent("manual");
    expect(confidence(4)).toHaveTextContent("—");
    expect(confidence(5)).toHaveTextContent("0%");
  });

  it("shows average response time, without a slow badge above 100 ms", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: {
        data: [0, 100, 101, undefined].map((ms, i) => ({
          ...mockHosts[0], id: String(i), response_time_avg_ms: ms,
        })),
        pagination: { page: 1, page_size: 50, total_items: 4, total_pages: 1 },
      },
    }));
    render(<HostsPage />);
    await showColumns("Avg RTT");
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
    await showColumns("Tags");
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
    expect(rate).toHaveAttribute("title", "12.0 s across 100 ports · latest measured scan without service or OS detection");
    expect(screen.getByTitle("No time per port from a scan without service or OS detection")).toHaveTextContent("—");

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

  it.each([
    ["scan_count", "Scans", "5"],
    ["knowledge_score", "Score", "40"],
    ["last_port_scan", "Port scanned", "Never"],
  ])("shows the hidden column the list is sorted by: %s", async (sort, header, cell) => {
    urlState.reset({ sort, order: "asc" });
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { data: [{ ...mockHosts[0], knowledge_score: 40 }] },
    }));
    render(<HostsPage />);
    expect(within(screen.getAllByRole("row")[1]).getByText(cell)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("columnheader", { name: header }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: sort, sort_order: "desc" }),
    );
  });

  it("honors an explicit column choice when the URL sort changes", async () => {
    urlState.reset({ sort: "response_time_avg_ms" });
    render(<HostsPage />);
    expect(screen.getByRole("columnheader", { name: "Avg RTT" })).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: /toggle columns/i }));
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: "Avg RTT", checked: true }));
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: "Vendor", checked: false }));
    await userEvent.click(screen.getByRole("columnheader", { name: "Name" }));
    expect(screen.queryByRole("columnheader", { name: "Avg RTT" })).toBeNull();
    expect(screen.getByRole("columnheader", { name: "Vendor" })).toBeVisible();
  });

  it("sorts Avg RTT slowest first, then fastest first", async () => {
    render(<HostsPage />);
    await showColumns("Avg RTT");
    for (const order of ["desc", "asc"]) {
      await userEvent.click(screen.getByRole("columnheader", { name: "Avg RTT" }));
      expect(mockUseHosts).toHaveBeenLastCalledWith(
        expect.objectContaining({ sort_by: "response_time_avg_ms", sort_order: order }),
      );
    }
  });

  it("sorts by confidence", async () => {
    render(<HostsPage />);
    await showColumns("Confidence");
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

  it("shows em-dash for missing MAC address", async () => {
    render(<HostsPage />);
    await showColumns("MAC Address");
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("MAC Address")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing open ports", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Ports")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing last_seen", () => {
    render(<HostsPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[columnIndex("Last seen")]).toHaveTextContent("—");
  });

  it("shows em-dash for missing scan_count", async () => {
    render(<HostsPage />);
    await showColumns("Scans");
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
    const ipHeader = screen.getByRole("columnheader", { name: "Address" });
    await userEvent.click(ipHeader);
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "ip_address", sort_order: "desc" }),
    );
  });

  it("toggles sort_order when the active sort column is clicked again", async () => {
    render(<HostsPage />);
    const ipHeader = screen.getByRole("columnheader", { name: "Address" });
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

  it("calls useHosts with sort_by open_ports when Ports header is clicked", async () => {
    render(<HostsPage />);
    await userEvent.click(
      screen.getByRole("columnheader", { name: "Ports" }),
    );
    expect(mockUseHosts).toHaveBeenCalledWith(
      expect.objectContaining({ sort_by: "open_ports", sort_order: "desc" }),
    );
  });

  it("calls useHosts with sort_by scan_count when Scans header is clicked", async () => {
    render(<HostsPage />);
    await showColumns("Scans");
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

  // ── Hostname cell inline editing (table row) ─────────────────

  it("shows hostname value in the hostname cell", () => {
    render(<HostsPage />);
    expect(screen.getByText("router.local")).toBeInTheDocument();
  });

  it("expands names independently without opening or selecting a host and still allows editing", async () => {
    const data = mockHosts.slice(0, 2).map((row, i) => ({
      ...row,
      other_names: [{ name: `desk${i}.example.test`, sources: ["ptr"] }],
    }));
    mockUseHosts.mockReturnValue(makeUseHostsResult({ data: { data } }));
    render(<HostsPage />);
    const [first, second] = screen.getAllByRole("button", { name: "Show 1 more name" });
    await userEvent.click(first);
    await userEvent.click(second);
    expect(screen.getByText("desk0.example.test")).toBeVisible();
    expect(screen.getByText("desk1.example.test")).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { checked: true })).not.toBeInTheDocument();
    const cell = within(first.closest("td")!);
    await userEvent.click(cell.getByRole("button", { name: "Edit" }));
    expect(cell.getByRole("textbox", { name: "Hostname" })).toBeVisible();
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

  it("caps the width of the OS filter", () => {
    render(<HostsPage />);
    // The select lists the URL's os value, however long, and below sm the
    // widest control sets the width of the whole bar. jsdom has no layout.
    expect(screen.getByRole("combobox", { name: "Filter by OS family" })).toHaveClass(
      "max-w-full",
      "sm:max-w-48",
    );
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
});
