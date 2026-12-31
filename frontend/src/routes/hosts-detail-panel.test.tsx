import { identityCase } from "../test/identity";
import { clearUnsavedNotesForTests } from "./hosts/unsaved-notes";
import { useState, type ReactNode } from "react";
import { useHostScanRefresh } from "../hooks/use-host-scan-refresh";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { createUrlState } from "../test/url-state";
import { HostsPage } from "./hosts";
import { ApiError } from "../api/errors";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { useUpdateHostTags } from "../api/hooks/use-tags";
import { useKeyboardShortcuts } from "../hooks/use-keyboard-shortcuts";
import { deferred, refetchable, renderWithRouter } from "../test/utils";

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
  useSmartScanStage: vi.fn(),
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


import {
  useSmartScanStage,
  useTriggerSmartScan,
  type ScanStage,
} from "../api/hooks/use-smart-scan";

const mockUseSmartScanStage = vi.mocked(useSmartScanStage);
const mockUseTriggerSmartScan = vi.mocked(useTriggerSmartScan);

function mockSmartScanStage(stage: ScanStage) {
  mockUseSmartScanStage.mockReturnValue({
    refetch: vi.fn().mockResolvedValue({ data: stage, isSuccess: true }),
  } as unknown as ReturnType<typeof useSmartScanStage>);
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
  mockUseSmartScanStage.mockReset().mockReturnValue({
    refetch: vi.fn(),
  } as unknown as ReturnType<typeof useSmartScanStage>);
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

describe("HostsPage", () => {
  describe("HostDetailPanel", () => {
    beforeEach(clearUnsavedNotesForTests);

    const technical = "Technical details and decision history";
    const notes = "Notes, tags and groups";
    const history = "Scan history";
    const settings = "Scanning settings";

    async function openPanel(...sections: (string | RegExp)[]) {
      render(<HostsPage />);
      const rows = screen.getAllByRole("row");
      await userEvent.click(rows[1]); // host-1
      const panel = screen.getByRole("dialog", { name: /host details/i });
      for (const name of sections) await userEvent.click(within(panel).getByRole("button", { name }));
      return panel;
    }

    it("opens when a table row is clicked", async () => {
      const panel = await openPanel();
      expect(panel).toBeInTheDocument();
    });

    it("starts with identity, last seen and open services, keeping measurements and controls closed", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({ data: {
        ...mockFullHost, display_name: "Example host", linked_hosts: [
          { id: "other", ip_address: "198.51.100.23", display_name: "Example host" },
        ], last_seen: new Date(Date.now() - 120_000).toISOString(), response_time_avg_ms: 42,
        identity: identityCase("hint-only"),
      } }));
      const panel = within(await openPanel());
      expect(panel.getByRole("heading", { name: "Example host" })).toBeVisible();
      expect(panel.getByText(/last seen 2m ago/)).toBeVisible();
      expect(panel.getByRole("link", { name: "198.51.100.23" })).toHaveAttribute("href", "#/hosts?hostId=other");
      for (const name of [/^Device /, /^Type /, /^OS /, /^Software /, notes, settings, history, technical]) {
        expect(panel.getByRole("button", { name, expanded: false })).toBeVisible();
      }
      expect(panel.queryByText(/Support ended|Review MAC|RTT avg|Scan count|Scan time|Knowledge score|^ID$/)).toBeNull();
      expect(panel.queryByRole("button", { name: /Choose another|Correct|Wrong/ })).toBeNull();
      const ports = panel.getByRole("button", { name: "Open ports (2)", expanded: true });
      expect(panel.getByText("ssh")).toBeVisible();
      await userEvent.click(ports);
      expect(panel.getByText("ssh")).not.toBeVisible();
      await userEvent.click(panel.getByRole("button", { name: technical }));
      expect(panel.getByText("42 ms")).toBeVisible();
      expect(panel.getByText(mockFullHost.id)).toBeVisible();
    });

    it("flags ended support only for a resolved product and omits empty history", async () => {
      mockUseHostScans.mockReturnValue(makeUseHostScansResult({ data: { data: [] } }));
      mockUseHost.mockReturnValue(makeUseHostResult({ data: {
        ...mockFullHost, identity: identityCase("operator-choice-over-fresh-hint"),
      } }));
      const panel = within(await openPanel());
      expect(panel.getByText("Support ended")).toBeVisible();
      expect(panel.queryByRole("button", { name: history })).toBeNull();
      expect(panel.getByRole("button", { name: /^Device / })).not.toHaveTextContent(/Support|Suggestion/);
    });

    it("keeps a custom name draft when Technical details closes", async () => {
      const panel = within(await openPanel(technical));
      const button = panel.getByRole("button", { name: technical });
      await userEvent.click(panel.getByRole("button", { name: "Edit custom name" }));
      const input = panel.getByRole("textbox", { name: "Custom name" });
      await userEvent.type(input, "Draft");
      await userEvent.click(button);
      expect(input).not.toBeVisible();
      await userEvent.click(button);
      expect(input).toHaveValue("Draft");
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
      const panel = await openPanel(notes);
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
      const panel = await openPanel(history);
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
      const panel = await openPanel(history);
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
      await userEvent.click(within(panel).getByRole("button", { name: history }));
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
      const panel = await openPanel(technical);
      const identity = within(panel).getByRole("heading", { name: /Identity/ }).closest("section")!;
      expect(within(identity).getByText("Reported mDNS model")).toBeInTheDocument();
      expect(within(identity).getByText("MacBookPro18,3")).toBeInTheDocument();
    });

    it("shows each section once after refreshes", async () => {
      const errors = vi.spyOn(console, "error");
      const full = makeUseHostResult({ data: mockFullHost });
      const pending = makeUseHostResult({ data: undefined, isLoading: true });
      mockUseHost.mockReturnValue(full);
      const { rerender } = render(<HostsPage />);
      await userEvent.click(screen.getAllByRole("row")[1]);
      for (const result of [pending, full, pending, full]) {
        mockUseHost.mockReturnValue(result);
        rerender(<HostsPage />);
      }
      const panel = within(screen.getByRole("dialog", { name: "Host details" }));
      expect(panel.getAllByRole("heading", { name: "Addresses" })).toHaveLength(1);
      expect(errors.mock.calls.flat().join(" ")).not.toContain("same key");
      errors.mockRestore();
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
        const panel = await openPanel(technical);
        const identity = within(panel).getByRole("heading", { name: /Identity/ });
        expect(identity).toHaveTextContent("(DNS Zone)");
      });

      it("lists the host's zone names, address records before aliases", async () => {
        const panel = await openPanel(technical);
        const list = within(panel).getByRole("list", { name: "DNS zone names" });
        const items = within(list).getAllByRole("listitem");
        expect(items.map((li) => li.textContent)).toEqual([
          "A*.apps.lab.local(wildcard)· lab.local",
          "Ak8s-node-1.lab.local· Lab (lab.local)",
          "CNAMEgrafana.lab.local→alias ofk8s-node-1.lab.local· Lab (lab.local)",
        ]);
      });

      it("shows dns_zone candidates and the zone names in Technical details", async () => {
        const panel = await openPanel(technical);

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
        const panel = await openPanel(technical);
        expect(within(panel).queryByRole("list", { name: "DNS zone names" })).toBeNull();
        expect(within(panel).queryByText("DNS names")).toBeNull();
      });
    });

    it("omits the model row when no mDNS model was reported", async () => {
      const panel = await openPanel(technical);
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

    it("shows the type icon beside the label in the Type row", async () => {
      const panel = await openPanel(/^Type /);
      const row = within(panel).getByRole("button", { name: "Type Router" });
      const value = within(row).getByText("Router");
      expect(value.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
    });

    it("shows the inferred device type with its confidence", async () => {
      const panel = await openPanel(/^Type /, technical);
      expect(
        within(panel).getByRole("heading", { name: "Device type" }),
      ).toBeInTheDocument();
      expect(
        within(panel).getByText("80%"),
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
      const panel = await openPanel(/^Type /);
      await userEvent.selectOptions(
        within(panel).getByRole("combobox", { name: /device type/i }),
        "printer",
      );
      await userEvent.click(within(panel).getByRole("button", { name: "Save" }));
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
      const panel = await openPanel(/^Type /);
      const select = within(panel).getByRole("combobox", { name: /device type/i });
      expect(select).toHaveValue("router");
      await userEvent.selectOptions(select, "");
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: "host-1",
        deviceType: null,
      });
    });

    it("offers no device type change when the host details fail to load", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({ data: undefined, isError: true }),
      );
      const panel = await openPanel(/^Type /);
      expect(
        within(panel).queryByRole("combobox", { name: /device type/i }),
      ).not.toBeInTheDocument();
    });

    it("displays OS product and version from the resolved host", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, identity: identityCase("one-entry-per-kind-and-subject") },
      }));
      const panel = await openPanel();
      expect(within(panel).getByText("DSM 7.2")).toBeInTheDocument();
      expect(within(panel).queryByText("Linux 5.4")).not.toBeInTheDocument();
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

      const panel = await openPanel(technical);
      expect(within(panel).getByTestId("host-networks")).toBeInTheDocument();
      expect(within(panel).getByText("10.0.0.0/24")).toBeInTheDocument();
      expect(within(panel).getByText("dmz")).toBeInTheDocument();
    });

    it("hides 'Member of' section when host has no network memberships", async () => {
      const panel = await openPanel(technical);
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
      const panel = await openPanel(/^OS /);
      expect(within(panel).getByRole("button", { name: "Choose another" })).toBeInTheDocument();
    });

    it("shows open ports from the full host response", async () => {
      const panel = await openPanel();
      // port 22 is open
      expect(within(panel).getByText("22")).toBeInTheDocument();
      expect(within(panel).getByText("ssh")).toBeInTheDocument();
    });

    it("shows closed ports in the closed/filtered section", async () => {
      const panel = await openPanel(technical);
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
      const panel = within(await openPanel(technical));
      expect(panel.getByText("(router ARP)")).toBeInTheDocument();
    });

    it("marks a MAC read from the scanner's interface", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, mac_source: "interface" },
      }));
      const panel = within(await openPanel(technical));
      expect(panel.getByTitle("Read from the scanner's own network interface")).toBeInTheDocument();
    });

    it("shows no source hint for a MAC seen locally", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, mac_source: "arp" },
      }));
      const panel = within(await openPanel(technical));
      expect(panel.queryByText("(router ARP)")).not.toBeInTheDocument();
    });

    it("keeps host measurements separate from total scan duration", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, scan_duration_ms: 12000, scan_port_count: 100, automatic_tags: ["slow-scan"] },
      }));
      mockUseHostScans.mockReturnValue(makeUseHostScansResult({
        data: { data: [{ id: "s1", duration_ms: 55000, host_duration_ms: 9000, host_port_count: 300 }] },
      }));
      const panel = within(await openPanel(technical, history, notes));
      expect(panel.getByText("12.0 s · 120 ms/port")).toBeInTheDocument();
      expect(panel.getByText(/latest measured scan without service or OS detection/)).toBeInTheDocument();
      expect(panel.queryByText(/Host time|30 ms\/port/)).toBeNull();
      expect(panel.getByText("slow-scan")).toBeInTheDocument();
    });
    it("shows scan history entries", async () => {
      const panel = await openPanel(history);
      // The scan history renders the scan's status badge ("completed") which is
      // unique in the panel — the host's own status badge shows "up".
      expect(within(panel).getByText("completed")).toBeInTheDocument();
    });

    it("links scan comparisons to the host whose history is open", async () => {
      mockUseHostScans.mockReturnValue(makeUseHostScansResult({
        data: { data: [{ id: "baseline", name: "Baseline" }, { id: "current", name: "Current" }] },
      }));
      const panel = within(await openPanel(history));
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

      const panel = await openPanel(history);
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

      await openPanel(history);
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

      const panel = await openPanel(history);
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

      const panel = await openPanel(history);
      const nextBtn = within(panel).getByRole("button", { name: "Next →" });
      await userEvent.click(nextBtn);

      expect(mockUseHostScans).toHaveBeenCalledWith(
        "host-1",
        expect.objectContaining({ page: 2 }),
      );
    });

    it("hides scan history pagination when there is only one page", async () => {
      // Default makeUseHostScansResult returns total_pages: 1
      const panel = await openPanel(history);
      // Pagination buttons should not be rendered
      expect(
        within(panel).queryByRole("button", { name: /← prev/i }),
      ).not.toBeInTheDocument();
    });

    // ── Inline hostname editing ───────────────────────────────────

    it("edits the hostname from the header without opening Technical details", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = within(await openPanel());
      await userEvent.click(panel.getByRole("button", { name: "Edit host name" }));
      const input = panel.getByRole("textbox", { name: "Hostname" });
      expect(input).toHaveFocus();
      await userEvent.clear(input);
      await userEvent.type(input, "new-hostname{Enter}");
      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id, body: { hostname: "new-hostname" },
      });
    });

    it("cancels a header edit with Escape without closing the host", async () => {
      const mutateAsync = vi.fn();
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = within(await openPanel());
      await userEvent.click(panel.getByRole("button", { name: "Edit host name" }));
      await userEvent.type(panel.getByRole("textbox"), "draft{Escape}");
      expect(mutateAsync).not.toHaveBeenCalled();
      expect(panel.getByRole("button", { name: "Edit host name" })).toBeVisible();
    });

    it("keeps the underlying hostname in Technical details when a custom name wins", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({ data: {
        ...mockFullHost, custom_name: "Studio", display_name_source: "custom", display_name: "Studio",
      } }));
      const panel = within(await openPanel(technical));
      expect(panel.getByRole("button", { name: "Edit hostname" })).toBeVisible();
      expect(panel.queryByRole("button", { name: "Edit custom name" })).toBeNull();
      await userEvent.click(panel.getByRole("button", { name: "Edit host name" }));
      expect(panel.getByRole("textbox", { name: "Custom name" })).toHaveValue("Studio");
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
      mockSmartScanStage({
        stage: "os_detection",
        scan_type: "syn",
        ports: "22,80,443",
        os_detection: true,
        reason: "no OS information",
      });

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      expect(screen.getByTestId("smart-scan-preview-modal")).toBeInTheDocument();
    });

    it("shows one notification for a skipped host while keeping the panel and button focus", async () => {
      const stage: ScanStage = { stage: "skip", reason: "tried recently on 2026-12-10 12:00 UTC" };
      const request = deferred<{ data: ScanStage; isSuccess: boolean }>();
      const refetch = vi.fn().mockReturnValue(request.promise);
      const trigger = vi.fn();
      mockUseSmartScanStage.mockReturnValue({ refetch } as unknown as ReturnType<typeof useSmartScanStage>);
      mockUseTriggerSmartScan.mockReturnValue({
        mutateAsync: trigger,
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);

      const panel = await openPanel();
      const button = within(panel).getByRole("button", { name: "Smart Scan" });
      const user = userEvent.setup();
      await user.click(button);
      expect(button).toHaveFocus();
      expect(button).toHaveAttribute("aria-busy", "true");
      await user.keyboard("{Enter}");
      expect(refetch).toHaveBeenCalledTimes(1);
      expect(mockToastSuccess).not.toHaveBeenCalled();

      await act(async () => request.resolve({ data: stage, isSuccess: true }));

      expect(mockToastSuccess).toHaveBeenCalledExactlyOnceWith("No scan needed — tried recently on 2026-12-10 12:00 UTC.");
      expect(panel).toBeInTheDocument();
      expect(button).toHaveFocus();
      expect(button).toHaveAttribute("aria-busy", "false");
      expect(screen.queryByTestId("smart-scan-preview-modal")).not.toBeInTheDocument();
      expect(trigger).not.toHaveBeenCalled();
    });

    it("reports a failed host preview and allows another request", async () => {
      const refetch = vi.fn()
        .mockRejectedValueOnce(new ApiError(500, { message: "Could not load host stage" }))
        .mockResolvedValueOnce({ data: { stage: "os_detection" }, isSuccess: true });
      mockUseSmartScanStage.mockReturnValue({ refetch } as unknown as ReturnType<typeof useSmartScanStage>);
      const panel = await openPanel();
      const button = within(panel).getByRole("button", { name: "Smart Scan" });
      const user = userEvent.setup();

      await user.click(button);
      expect(mockToastError).toHaveBeenCalledExactlyOnceWith("Could not load host stage");
      expect(mockToastSuccess).not.toHaveBeenCalled();
      expect(screen.queryByTestId("smart-scan-preview-modal")).not.toBeInTheDocument();
      expect(button).toHaveAttribute("aria-busy", "false");
      expect(button).toHaveFocus();

      await user.click(button);
      expect(screen.getByTestId("smart-scan-preview-modal")).toBeInTheDocument();
    });

    it("ignores a skipped host response after its panel has closed", async () => {
      const request = deferred<{ data: ScanStage; isSuccess: boolean }>();
      mockUseSmartScanStage.mockReturnValue({
        refetch: vi.fn().mockReturnValue(request.promise),
      } as unknown as ReturnType<typeof useSmartScanStage>);

      const panel = await openPanel();
      const user = userEvent.setup();
      await user.click(within(panel).getByRole("button", { name: "Smart Scan" }));
      await user.keyboard("{Escape}");
      expect(panel).not.toBeInTheDocument();

      await act(async () => request.resolve({ data: { stage: "skip" }, isSuccess: true }));
      expect(mockToastSuccess).not.toHaveBeenCalled();
      expect(screen.queryByTestId("smart-scan-preview-modal")).not.toBeInTheDocument();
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
      mockSmartScanStage({ stage: "port_expansion", scan_type: "connect", ports: "1-1024", reason: "no ports" });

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
      mockSmartScanStage({
        stage: "port_expansion",
        scan_type: "connect",
        ports: "1-1024",
        reason: "no ports",
      });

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
      mockSmartScanStage({
        stage: "port_expansion",
        scan_type: "connect",
        ports: "1-1024",
        reason: "no ports",
      });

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
        mutateAsync: vi.fn().mockResolvedValue({ queued: false, message: "scan already queued or running" }),
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScan>);
      mockSmartScanStage({
        stage: "port_expansion",
        scan_type: "connect",
        ports: "1-1024",
        reason: "no ports",
      });

      await openPanel();
      await userEvent.click(
        screen.getByRole("button", { name: /smart scan/i }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: /run smart scan/i }),
      );

      expect(mockToastSuccess).toHaveBeenCalledWith("No scan needed — scan already queued or running.");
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

    it("shows hardware evidence and overrides only hardware", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, hardware: "virtual", hardware_source: "inferred",
          hardware_confidence: 65, hardware_evidence: [{source: "vendor", detail: "VMware", points: 40}] },
      }));
      const panel = within(await openPanel(technical));
      expect(panel.getByText("Inferred · 65/100")).toBeInTheDocument();
      expect(panel.getByText("MAC vendor · VMware")).toBeInTheDocument();
      await userEvent.selectOptions(panel.getByLabelText("Hardware classification"), "physical");
      expect(mutateAsync).toHaveBeenCalledWith({ hostId: mockFullHost.id, body: { hardware: "physical" } });
    });

    it.each([
      [{ ip_vacated: true }, "Vacated address"],
      [{ is_vip: true }, "Floating address"],
      [{ hardware_evidence: [{ source: "vendor", detail: "VMware" }] }, "Virtual interface only"],
      [{ hardware_evidence: [{ source: "vendor", detail: "VMware" }, { source: "port", detail: "902/tcp" }] }, "Conflicting evidence"],
    ] as const)("explains unknown hardware for %o", async (signals, explanation) => {
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, hardware: "unknown", hardware_source: "inferred", hardware_confidence: 0, ...signals },
      }));
      const panel = within(await openPanel(technical));
      expect(within(panel.getByRole("region", { name: "Hardware form" })).getByText(explanation)).toBeInTheDocument();
    });

    it("restores automatic hardware detection from an explicit unknown override", async () => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, hardware: "unknown", hardware_source: "manual" },
      }));
      const panel = within(await openPanel(technical));
      const select = panel.getByLabelText("Hardware classification");
      expect(select).toHaveValue("unknown");
      await userEvent.selectOptions(select, "automatic");
      expect(mutateAsync).toHaveBeenCalledWith({ hostId: mockFullHost.id, body: { hardware: "automatic" } });
    });

    it("keeps the hardware selection and explains a failed update", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("Permission denied"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, hardware: "virtual", hardware_source: "manual" },
      }));
      const panel = within(await openPanel(technical));
      const select = panel.getByLabelText("Hardware classification");
      await userEvent.selectOptions(select, "physical");
      expect(mockToastError).toHaveBeenCalledWith("Failed to update hardware: Permission denied");
      expect(select).toHaveValue("virtual");
    });

    it.each([true, false])("toggles the VIP flag from %s without changing other fields", async (isVIP) => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, is_vip: isVIP, vip_reason: "MetalLB" },
      }));
      const panel = within(await openPanel(settings));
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
      const panel = within(await openPanel(settings));
      expect(panel.getByText("Possible floating VIP")).toBeInTheDocument();
      expect(panel.getByText(/Virtual MAC prefix/)).toBeInTheDocument();
      expect(mutateAsync).not.toHaveBeenCalled();
      await userEvent.click(panel.getByRole("button", { name: "Mark as VIP" }));
      expect(mutateAsync).toHaveBeenCalledWith({ hostId: mockFullHost.id, body: { is_vip: true } });
    });

    it("keeps the VIP flag unchanged on failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("unavailable"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = within(await openPanel(settings));
      const checkbox = panel.getByLabelText("Floating VIP / cluster address");
      await userEvent.click(checkbox);
      expect(checkbox).not.toBeChecked();
      expect(mockToastError).toHaveBeenCalledWith("Failed to update the VIP flag.");
    });

    const pauseLabel = "Pause automatic scanning";
    const excludeLabel = "Exclude from scheduled scans";

    it.each([
      { label: pauseLabel, paused: false, excluded: true, body: { active: false } },
      { label: pauseLabel, paused: true, excluded: true, body: { active: true } },
      { label: excludeLabel, paused: true, excluded: false, body: { exclude_scheduled_scans: true } },
      { label: excludeLabel, paused: true, excluded: true, body: { exclude_scheduled_scans: false } },
    ])("changes only $label with paused=$paused and excluded=$excluded", async ({ label, paused, excluded, body }) => {
      const mutateAsync = vi.fn().mockResolvedValue({});
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      urlState.reset({ hostId: mockFullHost.id });
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, ignore_scanning: paused, exclude_scheduled_scans: excluded },
      }));
      const page = await renderWithRouter(<HostsPage />, { path: "/hosts" });
      await userEvent.click(screen.getByRole("button", { name: settings }));
      expect(screen.getByRole("checkbox", { name: pauseLabel, checked: paused })).toBeEnabled();
      expect(screen.getByRole("checkbox", { name: excludeLabel, checked: excluded })).toBeEnabled();
      await userEvent.click(screen.getByLabelText(label));
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({ hostId: mockFullHost.id, body });

      page.unmount();
      const afterPause = label === pauseLabel ? !paused : paused;
      const afterExclude = label === excludeLabel ? !excluded : excluded;
      mockUseHost.mockReturnValue(makeUseHostResult({
        data: { ...mockFullHost, ignore_scanning: afterPause, exclude_scheduled_scans: afterExclude },
      }));
      await renderWithRouter(<HostsPage />, { path: "/hosts" });
      await userEvent.click(screen.getByRole("button", { name: settings }));
      expect(screen.getByRole("checkbox", { name: pauseLabel, checked: afterPause })).toBeEnabled();
      expect(screen.getByRole("checkbox", { name: excludeLabel, checked: afterExclude })).toBeEnabled();
    });

    it("keeps scanning paused when resuming fails", async () => {
      mockUseHost.mockReturnValue(makeUseHostResult({ data: { ...mockFullHost, ignore_scanning: true } }));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync: vi.fn().mockRejectedValue(new Error()) }));
      urlState.reset({ hostId: mockFullHost.id });
      await renderWithRouter(<HostsPage />, { path: "/hosts" });
      await userEvent.click(screen.getByRole("button", { name: settings }));
      await userEvent.click(screen.getByLabelText(pauseLabel));
      expect(screen.getByLabelText(pauseLabel)).toBeChecked();
      expect(mockToastError).toHaveBeenCalledWith("Failed to update automatic scanning.");
    });

    it("shows the scanning state without a pause control to readers", async () => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
      mockUseHost.mockReturnValue(makeUseHostResult({ data: { ...mockFullHost, ignore_scanning: true } }));
      urlState.reset({ hostId: mockFullHost.id });
      await renderWithRouter(<HostsPage />, { path: "/hosts" });
      await userEvent.click(screen.getByRole("button", { name: settings }));
      expect(screen.getByText("Automatic scanning paused")).toBeInTheDocument();
      expect(screen.queryByLabelText(pauseLabel)).not.toBeInTheDocument();
    });

    it("keeps the existing scheduled exclusion on update failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("unavailable"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));
      const panel = await openPanel(settings);
      const checkbox = within(panel).getByLabelText("Exclude from scheduled scans");
      await userEvent.click(checkbox);
      expect(checkbox).not.toBeChecked();
      expect(mockToastError).toHaveBeenCalledWith("Failed to update scheduled scan exclusion.");
    });

    // ── Notes section ─────────────────────────────────────────────

    it("shows the Notes section in the detail panel", async () => {
      const panel = await openPanel(notes);
      expect(within(panel).getByTestId("notes-section")).toBeInTheDocument();
    });

    it("shows 'No notes.' placeholder when notes are absent", async () => {
      const panel = await openPanel(notes);
      expect(within(panel).getByText("No notes.")).toBeInTheDocument();
    });

    it("shows notes text when host has notes", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, notes: "This is a test server." },
        }),
      );
      const panel = await openPanel(notes);
      expect(within(panel).getByText("This is a test server.")).toBeInTheDocument();
    });

    it("does not show the legacy description field as notes", async () => {
      mockUseHost.mockReturnValue(
        makeUseHostResult({
          data: { ...mockFullHost, description: "Legacy description." },
        }),
      );
      const panel = await openPanel(notes);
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
      const panel = await openPanel(notes);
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

      const panel = await openPanel(notes);
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      const textarea = within(notesSection).getByRole("textbox");
      await userEvent.clear(textarea);
      await userEvent.type(textarea, "New notes.");
      await userEvent.keyboard("{Control>}{Enter}{/Control}");

      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { notes: "New notes.", expected_notes: "Old notes." },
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

      const panel = await openPanel(notes);
      const notesSection = within(panel).getByTestId("notes-section");
      const editBtns = within(notesSection).getAllByRole("button", { name: /edit/i });
      await userEvent.click(editBtns[0]);
      await userEvent.clear(within(notesSection).getByRole("textbox"));
      await userEvent.keyboard("{Control>}{Enter}{/Control}");

      expect(mutateAsync).toHaveBeenCalledWith({
        hostId: mockFullHost.id,
        body: { notes: "", expected_notes: "Old notes." },
      });
    });

    it("keeps the editor open and shows the error when saving notes fails", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("notes too long (max 10000 characters)"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel(notes);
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

      const panel = await openPanel(notes, settings);
      const notesSection = within(panel).getByTestId("notes-section");
      await userEvent.click(within(notesSection).getAllByRole("button", { name: /edit/i })[0]);
      await userEvent.type(within(notesSection).getByRole("textbox"), "rack 4");
      await userEvent.click(within(panel).getByLabelText("Exclude from scheduled scans"));

      expect(mutateAsync.mock.calls).toEqual([
        [{ hostId: mockFullHost.id, body: { notes: "rack 4", expected_notes: "" } }],
        [{ hostId: mockFullHost.id, body: { exclude_scheduled_scans: true } }],
      ]);
    });

    it("saves notes on the click that closes the panel, and reports a failure", async () => {
      const mutateAsync = vi.fn().mockRejectedValue(new Error("Network error"));
      mockUseUpdateHost.mockReturnValue(makeMutationResult({ mutateAsync }));

      const panel = await openPanel(notes);
      const notesSection = within(panel).getByTestId("notes-section");
      await userEvent.click(within(notesSection).getAllByRole("button", { name: /edit/i })[0]);
      await userEvent.type(within(notesSection).getByRole("textbox"), "rack 4");
      await userEvent.click(within(panel).getByRole("button", { name: /close/i }));

      expect(panel).not.toBeInTheDocument();
      expect(mutateAsync).toHaveBeenCalledExactlyOnceWith({
        hostId: mockFullHost.id,
        body: { notes: "rack 4", expected_notes: "" },
      });
      expect(mockToastError).toHaveBeenCalledWith("Notes were not saved.");
    });
  });
});
