import { type ReactNode } from "react";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { HostsPage } from "./hosts";
import { ApiError } from "../api/errors";
import { serializeFilter, type FilterGroup } from "../lib/filter-expr";
import { useGroups } from "../api/hooks/use-groups";
import { markSessionKnown, resetAuthForTests } from "../lib/auth";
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

const mockSmartScanFiltered = vi.fn();
vi.mock("../api/hooks/use-smart-scan", () => ({
  useSmartScanStage: vi.fn(() => ({ data: undefined, isLoading: false })),
  useTriggerSmartScan: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useTriggerSmartScanFiltered: vi.fn(() => ({ mutateAsync: mockSmartScanFiltered, isPending: false })),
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
  mockFullHost,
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

    it("lists distinct DNS SANs before a different legacy CN", () => {
      showCert({ sans: ["api.test", "API.test.", "b.test"] });
      const names = screen.getAllByText("api.test, b.test");
      const commonNames = screen.getAllByText("a.test");
      expect(names).toHaveLength(commonNames.length);
      expect(names[0].compareDocumentPosition(commonNames[0])).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    });

    it("does not repeat a SAN as a legacy CN", () => {
      showCert({ sans: ["A.TEST."] });
      expect(screen.getAllByText("A.TEST.").length).toBeGreaterThan(0);
      expect(screen.queryByText("CN")).not.toBeInTheDocument();
    });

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

    it("tints the TLS list and port row countdowns with the shared urgency color", async () => {
      mockUseHost.mockReturnValue(hostWithCert(new Date(NOW + 10 * DAY).toISOString()));
      render(<HostsPage />);
      await userEvent.click(screen.getByRole("button", { name: /Technical details/ }));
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

    it("shows and deletes every address in the reviewed device only", async () => {
      await setupBulkMocks();
      const mutateAsync = vi.fn().mockResolvedValue({ deleted: 2 });
      mockUseBulkDeleteHosts.mockReturnValue(makeBulkDeleteMutationResult({ mutateAsync }));
      const addresses = [
        { id: "a", ip_address: "192.0.2.1", status: "up" },
        { id: "b", ip_address: "198.51.100.1", status: "gone" },
      ];
      const device = { ...mockHosts[0], ...addresses[0], addresses };
      mockUseHosts.mockReturnValue(makeUseHostsResult({
        data: { data: [device], pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 } },
      }));
      const { rerender } = render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.0.2.1"));
      await userEvent.click(screen.getByRole("button", { name: /delete selected/i }));
      const dialog = screen.getByRole("dialog");
      expect(within(dialog).getByText("198.51.100.1")).toBeInTheDocument();
      device.addresses = [...addresses, { id: "c", ip_address: "203.0.113.1", status: "up" }];
      rerender(<HostsPage />);
      await userEvent.click(within(dialog).getByRole("button", { name: "Delete 2 hosts" }));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith(["a", "b"]);
    });

    it("sets the type on every member of the selected device", async () => {
      const { setType } = await setupBulkMocks();
      const addresses = [
        { id: "a", ip_address: "192.0.2.1", status: "up" },
        { id: "b", ip_address: "198.51.100.1", status: "gone" },
      ];
      mockUseHosts.mockReturnValue(makeUseHostsResult({
        data: { data: [{ ...mockHosts[0], ...addresses[0], addresses }],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 } },
      }));
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.0.2.1"));
      await userEvent.click(screen.getByRole("button", { name: "Set device type…" }));
      const dialog = screen.getByRole("dialog");
      expect(within(dialog).getByText(/2 addresses selected/)).toBeInTheDocument();
      await userEvent.click(within(dialog).getByRole("button", { name: "Apply to 2 hosts" }));
      expect(setType).toHaveBeenCalledWith({ scope: { hostIds: ["a", "b"] }, deviceType: "automatic" });
    });

    it("sets the device type of the selected hosts", async () => {
      const { setType } = await setupBulkMocks();
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: "Set device type…" }));
      const dialog = screen.getByRole("dialog", { name: "Set device type" });
      expect(within(dialog).getByText(/1 address selected on this page/)).toBeInTheDocument();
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

    const missingOS: FilterGroup = { op: "AND", conditions: [{ field: "missing", cmp: "is", value: "os" }] };

    it("smart scans every matching host, preselecting the stage for the filtered gap", async () => {
      await setupBulkMocks();
      manyMatches(60);
      urlState.reset({ filter: serializeFilter(missingOS) });
      mockSmartScanFiltered.mockResolvedValue({ queued: 60 });
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select all hosts on this page"));
      await userEvent.click(screen.getByRole("button", { name: "Select all 60 matching hosts" }));
      await userEvent.click(screen.getByRole("button", { name: "Smart scan…" }));
      const dialog = screen.getByRole("dialog", { name: "Smart scan" });
      expect(within(dialog).getByRole("combobox")).toHaveValue("os_detection");
      await userEvent.click(within(dialog).getByRole("button", { name: "Queue scans for 60 hosts" }));
      expect(mockSmartScanFiltered).toHaveBeenCalledExactlyOnceWith({
        scope: { filters: { filter: JSON.stringify(missingOS) } },
        stage: "os_detection",
      });
      expect(mockToastSuccess).toHaveBeenCalledWith("Smart scan queued for 60 hosts.");
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(screen.queryByText(/matching hosts selected/)).not.toBeInTheDocument();
    });

    it("smart scans only the selected hosts, and keeps the dialog when that fails", async () => {
      await setupBulkMocks();
      manyMatches(60);
      mockSmartScanFiltered.mockRejectedValue(new Error("queue is full"));
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: "Smart scan…" }));
      const dialog = screen.getByRole("dialog", { name: "Smart scan" });
      expect(within(dialog).getByRole("combobox")).toHaveValue("");
      await userEvent.click(within(dialog).getByRole("button", { name: "Queue scans for 1 host" }));
      expect(mockSmartScanFiltered).toHaveBeenCalledExactlyOnceWith({
        scope: { hostIds: ["host-1"] },
        stage: undefined,
      });
      expect(mockToastError).toHaveBeenCalledWith("queue is full");
      expect(screen.getByRole("dialog", { name: "Smart scan" })).toBeInTheDocument();
    });

    it.each([
      ["nothing was queued and a host failed", { queued: 0, failed: 1 }, mockToastError],
      ["some hosts were queued and one failed", { queued: 1, failed: 1 }, mockToastSuccess],
    ])("picks the toast when %s", async (_, result, toast) => {
      await setupBulkMocks();
      manyMatches(60);
      mockToastError.mockClear();
      mockToastSuccess.mockClear();
      mockSmartScanFiltered.mockResolvedValue(result);
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: "Smart scan…" }));
      const dialog = screen.getByRole("dialog", { name: "Smart scan" });
      await userEvent.click(within(dialog).getByRole("button", { name: "Queue scans for 1 host" }));
      expect(toast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining("Could not queue a scan for 1 host."));
      expect(mockToastError.mock.calls.length + mockToastSuccess.mock.calls.length).toBe(1);
    });

    it("closes the smart scan dialog when the list changes under it", async () => {
      await setupBulkMocks();
      manyMatches(60);
      render(<HostsPage />);
      await userEvent.click(screen.getByLabelText("Select 192.168.1.1"));
      await userEvent.click(screen.getByRole("button", { name: "Smart scan…" }));
      act(() => urlState.reset({ page: 2 }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(mockSmartScanFiltered).not.toHaveBeenCalled();
    });

    it("reclassifies every host matching the filter", async () => {
      const { reclassifyAll } = await setupBulkMocks();
      mockUseHosts.mockReturnValue(makeUseHostsResult({
        data: { data: mockHosts, pagination: { page: 1, page_size: 25, total_items: 61, total_addresses: 67, total_pages: 3 } },
      }));
      render(<HostsPage />);
      await userEvent.selectOptions(screen.getByRole("combobox", { name: /filter by status/i }), "up");
      await userEvent.click(screen.getByRole("button", { name: "Reclassify" }));
      const dialog = screen.getByRole("dialog", { name: "Reclassify device types" });
      expect(within(dialog).getByText(/67 addresses matching/)).toBeInTheDocument();
      await userEvent.click(within(dialog).getByRole("button", { name: "Reclassify" }));
      expect(reclassifyAll).toHaveBeenCalledWith({ status: "up" });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Reclassify device types" })).not.toBeInTheDocument(),
      );
    });
  });
});
