import { type ReactNode } from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { HostsPage } from "./hosts";
import { useHostCoverage } from "../api/hooks/use-host-coverage";
import { hostsFilter, serializeFilter, type FilterExpr } from "../lib/filter-expr";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { useHostAlertRules } from "../api/hooks/use-alerts";
import { useUpdateHostTags } from "../api/hooks/use-tags";
import { expectHighlighted, renderWithRouter, tabTo } from "../test/utils";

vi.mock("../api/hooks/use-catalog", () => ({
  useCatalog: () => ({ data: { products: [{ id: "gitlab", name: "GitLab" }] } }),
}));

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

vi.mock("../api/hooks/use-host-coverage", () => ({
  useHostCoverageDetails: vi.fn(() => ({ data: undefined, isError: false })),
  useHostCoverage: vi.fn(() => ({
    isError: false,
    data: { total: 58, os_general: 30, missing: { name: 24, os: 9, device_type: 30, mac: 5 }, knowledge_score: {} },
  })),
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

vi.mock("../api/hooks/use-smart-scan-run", () => ({
  useSmartScanRun: vi.fn(() => ({ data: null })),
  useSmartScanRunRefresh: vi.fn(),
  useStartSmartScanRun: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useStopSmartScanRun: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

import { useSmartScanRun } from "../api/hooks/use-smart-scan-run";
import {
  useHosts,
  useHost,
  useHostScans,
  useUpdateHost,
  useSetDeviceType,
  useDeleteHost,
  useBulkDeleteHosts,
  useBulkSetDeviceType,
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
  ToastProvider: ({ children }: { children: ReactNode }) => children,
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
  openFilters,
  pickMore,
  mockFullHost,
  makeUseHostsResult,
  makeUseHostResult,
  makeUseHostScansResult,
  makeMutationResult,
  makeDeleteMutationResult,
  makeBulkDeleteMutationResult,
} from "./hosts-test-fixtures";

async function setupDefaultMocks() {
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
}

beforeEach(setupDefaultMocks);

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

  it("keeps warnings in coverage and out of the one-line list", async () => {
    mockUseHosts.mockReturnValue(makeUseHostsResult({
      data: { data: [
        { id: "a", ip_address: "192.0.2.1", ignore_scanning: true, pending_mac_conflicts: 2 },
        { id: "b", ip_address: "192.0.2.2", ignore_scanning: false, exclude_scheduled_scans: true },
      ] },
    }));
    await renderWithRouter(<HostsPage />, { path: "/hosts" });
    function checkRows() {
      expect(screen.getByText("2 MAC conflicts")).toBeInTheDocument();
      expect(screen.getByRole("row", { name: /192\.0\.2\.1/ })).toHaveTextContent("Scanning paused");
      expect(screen.getByRole("row", { name: /192\.0\.2\.2/ })).not.toHaveTextContent("Scanning paused");
    }
    expect(within(screen.getByRole("table")).queryByText(/MAC conflicts|Scanning paused/)).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Coverage" }));
    checkRows();
  });

  it("keeps product links scoped through paging and coverage and clears the filter", async () => {
    urlState.reset({ product: "gitlab", page: 2, status: "up" });
    manyPages();
    await renderWithRouter(<HostsPage />, { path: "/hosts" });
    expect(screen.getByText("GitLab")).toBeVisible();
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ product: "gitlab", page: 2 }));
    await userEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(useHostCoverage).toHaveBeenCalledWith({ status: "up", product: "gitlab" }, true);
    await userEvent.click(screen.getByRole("button", { name: "Clear Product filter" }));
    expect(urlState.search).toEqual({ status: "up", view: "coverage" });
    expect(mockUseHosts.mock.lastCall?.[0]).not.toHaveProperty("product");
  });

  it("filters pending MAC conflicts before paging and keeps the other filters", async () => {
    urlState.reset({ page: 3, status: "up" });
    manyPages();
    await renderWithRouter(<HostsPage />, { path: "/hosts" });
    await openFilters();
    const select = screen.getByRole("combobox", { name: "MAC address" });
    await userEvent.selectOptions(select, "pending");
    expect(urlState.search).toEqual({ conflicts: "pending", status: "up" });
    await userEvent.click(screen.getByRole("button", { name: /next page/i }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2, pending_mac: true }));
    await userEvent.selectOptions(select, "");
    expect(urlState.search).toEqual({ status: "up" });
    expect(mockUseHosts.mock.lastCall?.[0]).not.toHaveProperty("pending_mac");
  });

  it("keeps the scanning filter across pages and counts, and clears it", async () => {
    urlState.reset({ page: 3, status: "up" });
    manyPages();
    mockUseStatsSummary.mockReturnValue({
      data: { hosts_by_status: { up: 80, down: 20 } },
    } as unknown as ReturnType<typeof useStatsSummary>);
    await renderWithRouter(<HostsPage />, { path: "/hosts" });
    await openFilters();
    const select = screen.getByRole("combobox", { name: "Automatic scanning" });
    await userEvent.selectOptions(select, "paused");
    expect(urlState.search).toEqual({ scanning: "paused", status: "up" });
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, ignore_scanning: true }));
    expect(screen.getByRole("status")).toHaveTextContent("58 of 100 hosts");
    await userEvent.click(screen.getByRole("button", { name: /next page/i }));
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2, ignore_scanning: true }));
    await userEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(useHostCoverage).toHaveBeenCalledWith({ status: "up", ignore_scanning: true }, true);
    await userEvent.selectOptions(select, "active");
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, ignore_scanning: false }));
    await userEvent.selectOptions(select, "");
    expect(urlState.search).toEqual({ status: "up", view: "coverage" });
    expect(mockUseHosts.mock.lastCall?.[0]).not.toHaveProperty("ignore_scanning");
  });

  it("uses the scanning state from the URL for all matching hosts", async () => {
    urlState.reset({ scanning: "active", status: "up" });
    manyPages();
    const mutateAsync = vi.fn().mockResolvedValue({ updated: 58 });
    vi.mocked(useBulkSetDeviceType).mockReturnValue({
      mutateAsync, isPending: false,
    } as unknown as ReturnType<typeof useBulkSetDeviceType>);
    await renderWithRouter(<HostsPage />, { path: "/hosts" });
    await openFilters();
    expect(screen.getByRole("combobox", { name: "Automatic scanning" })).toHaveValue("active");
    await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
    await userEvent.click(screen.getByRole("button", { name: "Select all 58 matching hosts" }));
    await userEvent.click(screen.getByRole("button", { name: "Set device type…" }));
    await userEvent.click(screen.getByRole("button", { name: "Apply to 58 hosts" }));
    expect(mutateAsync).toHaveBeenCalledWith({
      scope: { filters: { status: "up", ignore_scanning: false } }, deviceType: "automatic",
    });
  });

  it("reads the list view from the URL", async () => {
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
    await openFilters();
    expect(screen.getByRole("textbox", { name: /search hosts/i })).toHaveValue("router");
    expect(statusSelect()).toHaveValue("down");
    expect(screen.getByRole("combobox", { name: "Operating system" })).toHaveValue("Linux");
    expect(screen.getByRole("combobox", { name: /filter by device type/i })).toHaveValue("router");
    expect(screen.getByRole("combobox", { name: "Identification" })).toHaveValue("low");
    expect(screen.getByRole("textbox", { name: "Maker" })).toHaveValue("acme");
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

    await userEvent.click(screen.getByRole("button", { name: "Clear Network filter" }));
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
    await userEvent.selectOptions(statusSelect(), "");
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
    await openFilters();
    await userEvent.type(screen.getByRole("textbox", { name: "Maker" }), "cisco");
    await waitFor(() => expect(urlState.search).toEqual({ vendor: "cisco" }));
    expect(urlState.length).toBe(1);
  });

  it("puts the sort in the URL and omits the default sort", async () => {
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: /Address/ }));
    expect(urlState.search).toEqual({ sort: "ip_address", order: "desc" });
    await userEvent.click(screen.getByRole("columnheader", { name: /Address/ }));
    expect(urlState.search).toEqual({ sort: "ip_address", order: "asc" });
    await userEvent.click(screen.getByRole("columnheader", { name: /Last seen/ }));
    expect(urlState.search).toEqual({});
  });

  it.each([{}, { view: "coverage" }])("keeps paging in the URL for %j", async (view) => {
    urlState.reset(view);
    manyPages();
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /next page/i }));
    expect(urlState.search).toEqual({ ...view, page: 2 });
    await userEvent.selectOptions(screen.getByRole("combobox", { name: /rows per page/i }), "100");
    // A new page size starts again from page 1.
    expect(urlState.search).toEqual({ ...view, size: 100 });
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, page_size: 100 }));
    act(() => urlState.back());
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2, page_size: 25 }));
  });

  it("puts the advanced filter in the URL", async () => {
    render(<HostsPage />);
    await openFilters();
    await userEvent.click(screen.getByRole("button", { name: "Combine your own conditions…" }));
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
    await pickMore("Choose columns");
    await userEvent.click(screen.getByRole("checkbox", { name: "Tags" }));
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
    expect(statusSelect()).toHaveValue("");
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

  it("docks the scan a link names beside the host until it is closed", async () => {
    urlState.reset({ hostId: "host-1", scan: "scan-9" });
    render(<HostsPage />);
    expect(screen.getByTestId("host-scan-panel")).toHaveTextContent("scan-9");
    await userEvent.click(screen.getByRole("button", { name: "Close scan panel" }));
    expect(screen.queryByTestId("host-scan-panel")).toBeNull();
    expect(urlState.search).toEqual({ hostId: "host-1" });
  });

  it("docks the Smart Scan report a link names", () => {
    urlState.reset({ hostId: "host-1", run: "run-0" });
    render(<HostsPage />);
    expect(useSmartScanRun).toHaveBeenCalledWith("host-1", "run-0");
    expect(screen.getByRole("dialog", { name: /smart scan/i })).toBeInTheDocument();
    expect(screen.queryByTestId("host-scan-panel")).toBeNull();
  });

  it("leaves a linked scan behind when another host opens", async () => {
    urlState.reset({ hostId: "host-1", scan: "scan-9" });
    render(<HostsPage />);
    await userEvent.click(screen.getAllByRole("row")[2]!);
    expect(urlState.search).toEqual({ hostId: "host-2" });
    expect(screen.queryByTestId("host-scan-panel")).toBeNull();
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
    expect(screen.getByRole("status")).toHaveTextContent("3 of 58 hosts");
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
      async (role) => {
        signIn(role);
        render(<HostsPage />);
        await userEvent.click(screen.getByRole("button", { name: "More" }));
        expect(screen.queryByRole("menuitem", { name: "Reclassify hosts" })).not.toBeInTheDocument();
        // Hostnames are plain text, not inline editors.
        expect(screen.getByText("router.local")).toBeInTheDocument();
        expect(screen.queryAllByRole("button", { name: "Edit" })).toHaveLength(0);
      },
    );

    it("shows a reader no selection or scan controls but keeps export", async () => {
      signIn("readonly");
      render(<HostsPage />);
      expect(screen.queryByLabelText("Select 192.168.1.1")).not.toBeInTheDocument();
      expect(screen.queryByLabelText("Select all hosts on this page")).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New scan" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Scan 192.168.1.1" })).not.toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "More" }));
      expect(screen.getAllByRole("menuitem", { name: /export/i })).toHaveLength(2);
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
      await userEvent.click(screen.getByRole("button", { name: "More" }));
      expect(screen.getByRole("menuitem", { name: "Reclassify hosts" })).toBeInTheDocument();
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
            },
          }),
        );
        const panel = await openPanel();
        for (const name of [/^Type /, /Notes, tags/, /Scanning settings/]) {
          await userEvent.click(within(panel).getByRole("button", { name }));
        }
        expect(within(panel).queryByRole("button", { name: "+ Add Rule" })).not.toBeInTheDocument();
        expect(within(panel).queryByRole("button", { name: /delete host/i })).not.toBeInTheDocument();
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
      await userEvent.click(panel.getByRole("button", { name: "Scanning settings" }));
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
      await userEvent.click(within(panel).getByRole("button", { name: /^Type / }));
      expect(within(panel).getByRole("combobox", { name: "Device type" })).toBeInTheDocument();
      await userEvent.click(within(panel).getByRole("button", { name: "Scanning settings" }));
      expect(vi.mocked(useHostAlertRules)).toHaveBeenCalledWith("host-1");
    });

    it("closes only the alert rule form on Escape, keeping the draft", async () => {
      signIn("admin");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: "Scanning settings" }));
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
      await userEvent.click(within(panel).getByRole("button", { name: /Technical details/ }));
      expect(within(panel).queryByRole("button", { name: /Edit (host name|custom name)/ })).toBeNull();
      expect(within(panel).getByRole("button", { name: /refresh identity now/i })).toBeInTheDocument();
    });

    it("shows a reader the identity without rename or refresh", async () => {
      signIn("readonly");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: /Technical details/ }));
      expect(within(panel).queryByRole("button", { name: /Edit (host name|custom name)/ })).toBeNull();
      expect(within(panel).queryByRole("button", { name: /refresh identity now/i })).not.toBeInTheDocument();
    });

    it("shows an admin the custom name editor", async () => {
      signIn("admin");
      const panel = await openPanel();
      await userEvent.click(within(panel).getByRole("button", { name: /Technical details/ }));
      await userEvent.click(within(panel).getByRole("button", { name: "Edit custom name" }));
      expect(within(panel).getByRole("textbox", { name: "Custom name" })).toBeInTheDocument();
    });

    it("does not fetch alert rules before the session check answers", async () => {
      resetAuthForTests();
      const panel = await openPanel();
      expect(within(panel).queryByRole("button", { name: "+ Add Rule" })).not.toBeInTheDocument();
      expect(vi.mocked(useHostAlertRules)).not.toHaveBeenCalled();
    });
  });

  describe("vacated IP hosts", () => {
    it("explains why the address is vacated, disables row Scan, and hides bulk Scan when only vacated hosts are selected", async () => {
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
      expect(screen.getByTitle(/IP vacated/)).toBeInTheDocument();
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

describe("HostsPage coverage", () => {
  const missingOS = { field: "missing", cmp: "is", value: "os" } as const;

  it("opens from the toolbar and filters the list, counting under the list's filters", async () => {
    urlState.reset({ status: "up" });
    render(<HostsPage />);
    expect(useHostCoverage).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(urlState.search).toEqual({ view: "coverage", status: "up" });
    expect(useHostCoverage).toHaveBeenCalledWith({ status: "up" }, true);

    await userEvent.click(screen.getByRole("button", { name: "Missing OS: 9 of 30 hosts" }));
    expect(urlState.search).toEqual({ view: "coverage", status: "up", filter: hostsFilter(missingOS) });
    const filter = JSON.stringify({ op: "AND", conditions: [missingOS] });
    expect(mockUseHosts).toHaveBeenLastCalledWith(expect.objectContaining({ status: "up", filter }));
    expect(useHostCoverage).toHaveBeenLastCalledWith({ status: "up", filter }, true);

    await userEvent.click(screen.getByRole("button", { name: /^Missing OS/ }));
    expect(urlState.search).toEqual({ view: "coverage", status: "up" });
  });

  it("shows the matrix in place of the host table, without the column choice", async () => {
    urlState.reset({ view: "coverage" });
    render(<HostsPage />);
    expect(screen.getByRole("table", { name: "Host coverage matrix" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "More" }));
    expect(screen.queryByRole("menuitem", { name: "Choose columns" })).not.toBeInTheDocument();
  });

  it("keeps the filter when it has no room for another condition", async () => {
    const conditions: FilterExpr[] = Array.from({ length: 20 }, (_, i) => ({
      field: "open_port", cmp: "is_not", value: String(i + 1),
    }));
    const filter = serializeFilter({ op: "AND", conditions });
    urlState.reset({ view: "coverage", filter });
    render(<HostsPage />);
    await userEvent.click(screen.getByRole("button", { name: /^Missing OS/ }));
    expect(urlState.search.filter).toBe(filter);
    expect(mockToastError).toHaveBeenCalledWith(expect.stringContaining("too large"));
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
