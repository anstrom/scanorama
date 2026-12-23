import { deserializeFilter } from "../lib/filter-expr";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createTestQueryClient, renderWithRouter } from "../test/utils";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { DashboardPage } from "./dashboard";
import { markSignedIn, resetAuthForTests } from "../lib/auth";

// Mock all the API hooks so we don't need MSW or network requests
vi.mock("../api/hooks/use-system", () => ({
  useVersion: vi.fn(),
}));

vi.mock("../api/hooks/use-networks", () => ({
  useNetworkStats: vi.fn(),
}));

vi.mock("../api/hooks/use-scans", () => ({
  useRecentScans: vi.fn(),
  useScanActivity: vi.fn(),
}));

vi.mock("../api/hooks/use-hosts", () => ({
  useActiveHostCount: vi.fn(),
}));

vi.mock("../api/hooks/use-discovery", () => ({
  useDiscoveryJobs: vi.fn(),
  useDiscoveryDiff: vi.fn(),
}));

vi.mock("../api/hooks/use-dashboard", () => ({
  useStatsSummary: vi.fn(),
}));

vi.mock("../api/hooks/use-expiring-certs", () => ({
  useExpiringCerts: vi.fn(),
}));

vi.mock("../api/hooks/use-smart-scan", () => ({
  useProfileRecommendations: vi.fn(),
  useTriggerSmartScanBatch: vi.fn(),
}));

vi.mock("../components/scan-detail-panel", () => ({
  ScanDetailPanel: ({
    onScanAgain,
  }: {
    onScanAgain?: (targets: string[]) => void;
  }) => (
    <button onClick={() => onScanAgain?.(["10.1.1.1", "10.1.1.2"])}>
      Rescan targets
    </button>
  ),
}));

vi.mock("../components/run-scan-modal", () => ({
  RunScanModal: ({
    initialTarget,
    onClose,
  }: {
    initialTarget?: string;
    onClose: () => void;
  }) => (
    <div data-testid="run-scan-modal">
      <span data-testid="run-scan-target">{initialTarget}</span>
      <button onClick={onClose}>Close scan dialog</button>
    </div>
  ),
}));

vi.mock("../components/activity-feed", () => ({
  ActivityFeed: () => null,
}));

import { useVersion } from "../api/hooks/use-system";
import { useNetworkStats } from "../api/hooks/use-networks";
import { useRecentScans, useScanActivity } from "../api/hooks/use-scans";
import { useActiveHostCount } from "../api/hooks/use-hosts";
import { useDiscoveryJobs, useDiscoveryDiff } from "../api/hooks/use-discovery";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useExpiringCerts } from "../api/hooks/use-expiring-certs";
import {
  useProfileRecommendations,
  useTriggerSmartScanBatch,
} from "../api/hooks/use-smart-scan";

const mockUseVersion = vi.mocked(useVersion);
const mockUseNetworkStats = vi.mocked(useNetworkStats);
const mockUseRecentScans = vi.mocked(useRecentScans);
const mockUseScanActivity = vi.mocked(useScanActivity);
const mockUseActiveHostCount = vi.mocked(useActiveHostCount);
const mockUseDiscoveryJobs = vi.mocked(useDiscoveryJobs);
const mockUseDiscoveryDiff = vi.mocked(useDiscoveryDiff);
const mockUseStatsSummary = vi.mocked(useStatsSummary);
const mockUseExpiringCerts = vi.mocked(useExpiringCerts);
const mockUseProfileRecommendations = vi.mocked(useProfileRecommendations);
const mockUseTriggerSmartScanBatch = vi.mocked(useTriggerSmartScanBatch);

function setupDefaultMocks() {
  mockUseVersion.mockReturnValue({
    data: {
      version: "v0.15.0",
      service: "scanorama",
      commit: "abc1234",
      build_time: "2025-01-01T12:00:00Z",
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useVersion>);

  mockUseNetworkStats.mockReturnValue({
    data: {
      networks: { total: 5 },
      hosts: { total: 42, active: 30 },
      exclusions: { total: 7, global: 3, network: 4 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useNetworkStats>);

  mockUseRecentScans.mockReturnValue({
    data: {
      data: [
        {
          id: "s1",
          status: "completed",
          targets: ["192.168.1.0/24"],
          hosts_discovered: 10,
          ports_scanned: 100,
          created_at: "2024-01-01T00:00:00Z",
        },
      ],
      pagination: { page: 1, page_size: 5, total_items: 1, total_pages: 1 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useRecentScans>);

  mockUseActiveHostCount.mockReturnValue({
    data: 30,
    isLoading: false,
  } as unknown as ReturnType<typeof useActiveHostCount>);

  mockUseScanActivity.mockReturnValue({
    data: [],
    isLoading: false,
  } as unknown as ReturnType<typeof useScanActivity>);

  mockUseDiscoveryJobs.mockReturnValue({
    data: undefined,
    isLoading: false,
  } as unknown as ReturnType<typeof useDiscoveryJobs>);

  mockUseDiscoveryDiff.mockReturnValue({
    data: undefined,
    isLoading: false,
    isError: false,
  } as unknown as ReturnType<typeof useDiscoveryDiff>);

  mockUseStatsSummary.mockReturnValue({
    data: undefined,
    isLoading: false,
  } as unknown as ReturnType<typeof useStatsSummary>);

  mockUseExpiringCerts.mockReturnValue({
    data: { certificates: [], days: 30 },
    isLoading: false,
  } as unknown as ReturnType<typeof useExpiringCerts>);

  mockUseProfileRecommendations.mockReturnValue({
    data: [],
    isLoading: false,
  } as unknown as ReturnType<typeof useProfileRecommendations>);

  mockUseTriggerSmartScanBatch.mockReturnValue({
    mutate: vi.fn(),
    isPending: false,
  } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  setupDefaultMocks();
});

describe("DashboardPage", () => {
  // ── Build info card ────────────────────────────────────────────────────────

  it("shows the version number", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("v0.15.0")).toBeInTheDocument();
  });

  it("shows the commit hash", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("abc1234")).toBeInTheDocument();
  });

  it("shows the Build info label", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Build info")).toBeInTheDocument();
  });

  it("shows the Version label", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Version")).toBeInTheDocument();
  });

  it("shows the Commit label", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Commit")).toBeInTheDocument();
  });

  it("shows the Built label", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Built")).toBeInTheDocument();
  });

  it("shows dev build badge when version is dev", async () => {
    mockUseVersion.mockReturnValue({
      data: {
        version: "dev",
        service: "scanorama",
        commit: "none",
        build_time: "unknown",
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useVersion>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("dev build")).toBeInTheDocument();
  });

  it("does not show dev build badge for a release version", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.queryByText("dev build")).not.toBeInTheDocument();
  });

  it("shows em-dash for commit when commit is none", async () => {
    mockUseVersion.mockReturnValue({
      data: {
        version: "dev",
        service: "scanorama",
        commit: "none",
        build_time: "unknown",
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useVersion>);
    await renderWithRouter(<DashboardPage />);
    // em-dashes appear for both commit and build_time fields
    const emDashes = screen.getAllByText("—");
    expect(emDashes.length).toBeGreaterThanOrEqual(2);
  });

  it("shows loading skeleton for build info while version is loading", async () => {
    mockUseVersion.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useVersion>);
    const { container } = await renderWithRouter(<DashboardPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  // ── Stat cards ─────────────────────────────────────────────────────────────

  it("renders all four stat card labels", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Networks")).toBeInTheDocument();
    expect(screen.getAllByText("Hosts").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("Active Hosts")).toBeInTheDocument();
    expect(screen.getByText("Global Exclusions")).toBeInTheDocument();
  });

  it("shows network count in stat card", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Networks")).toBeInTheDocument();
    expect(screen.getByText("5")).toBeInTheDocument();
  });

  it("shows host count in stat card", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getAllByText("Hosts").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("42")).toBeInTheDocument();
  });

  it("shows active host count from dedicated hook", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Active Hosts")).toBeInTheDocument();
    expect(screen.getByText("30")).toBeInTheDocument();
  });

  it("shows the global exclusion count, matching the Exclusions page", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Global Exclusions")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
    // The total includes network-scoped exclusions the page does not list.
    expect(screen.queryByText("7")).not.toBeInTheDocument();
  });

  it("links the global exclusions tile to the Exclusions page", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Global Exclusions").closest("a")).toHaveAttribute(
      "href",
      "/exclusions",
    );
  });

  it("shows em-dash when stat data is unavailable", async () => {
    mockUseNetworkStats.mockReturnValue({
      data: undefined,
      isLoading: false,
    } as unknown as ReturnType<typeof useNetworkStats>);
    await renderWithRouter(<DashboardPage />);
    const emDashes = screen.getAllByText("—");
    expect(emDashes.length).toBeGreaterThanOrEqual(3);
  });

  it("shows loading skeletons for stat cards while stats are loading", async () => {
    mockUseNetworkStats.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useNetworkStats>);
    mockUseActiveHostCount.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useActiveHostCount>);
    const { container } = await renderWithRouter(<DashboardPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  // ── Recent scans ───────────────────────────────────────────────────────────

  it("shows recent scans table heading", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Recent Scans")).toBeInTheDocument();
  });

  it("shows scan status and target in recent scans table", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("completed")).toBeInTheDocument();
    expect(screen.getByText("192.168.1.0/24")).toBeInTheDocument();
  });

  it("opens the run-scan dialog prefilled when a scan's panel offers a rescan", async () => {
    await renderWithRouter(<DashboardPage />);
    await userEvent.click(screen.getByText("192.168.1.0/24"));
    await userEvent.click(screen.getByRole("button", { name: "Rescan targets" }));
    expect(screen.getByTestId("run-scan-target")).toHaveTextContent(
      "10.1.1.1, 10.1.1.2",
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Close scan dialog" }),
    );
    expect(screen.queryByTestId("run-scan-modal")).not.toBeInTheDocument();
  });

  it("shows No scans found when scan list is empty", async () => {
    mockUseRecentScans.mockReturnValue({
      data: {
        data: [],
        pagination: { page: 1, page_size: 5, total_items: 0, total_pages: 0 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useRecentScans>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("No scans found.")).toBeInTheDocument();
  });

  it("shows loading skeleton for recent scans while scans are loading", async () => {
    mockUseRecentScans.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useRecentScans>);
    const { container } = await renderWithRouter(<DashboardPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  // ── Recent Discovery Changes widget ───────────────────────────────────────

  it("labels the discovery history shortcut by its destination", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByRole("button", { name: "Discovery history" })).toBeInTheDocument();
  });

  it("shows Recent Discovery Changes heading", async () => {
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Recent Discovery Changes")).toBeInTheDocument();
  });

  it("shows no discovery runs yet when there are no completed jobs", async () => {
    mockUseDiscoveryJobs.mockReturnValue({
      data: {
        data: [],
        pagination: { page: 1, page_size: 1, total_items: 0, total_pages: 0 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useDiscoveryJobs>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("No discovery runs yet.")).toBeInTheDocument();
  });

  it("shows diff counts when a completed job and diff are available", async () => {
    mockUseDiscoveryJobs.mockReturnValue({
      data: {
        data: [
          {
            id: "job-1",
            name: "Office LAN",
            networks: ["10.0.1.0/24"],
            status: "completed",
            started_at: new Date().toISOString(),
            created_at: new Date().toISOString(),
          },
        ],
        pagination: { page: 1, page_size: 1, total_items: 1, total_pages: 1 },
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useDiscoveryJobs>);
    mockUseDiscoveryDiff.mockReturnValue({
      data: {
        job_id: "job-1",
        new_hosts: [
          {
            id: "h1",
            ip_address: "10.0.1.50",
            status: "up",
            last_seen: new Date().toISOString(),
            first_seen: new Date().toISOString(),
          },
          {
            id: "h2",
            ip_address: "10.0.1.51",
            status: "up",
            last_seen: new Date().toISOString(),
            first_seen: new Date().toISOString(),
          },
        ],
        gone_hosts: [
          {
            id: "h3",
            ip_address: "10.0.1.10",
            status: "down",
            last_seen: new Date().toISOString(),
            first_seen: new Date().toISOString(),
          },
        ],
        changed_hosts: [],
        unchanged_count: 47,
      },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText(/2 new/)).toBeInTheDocument();
    expect(screen.getByText(/1 gone/)).toBeInTheDocument();
    expect(screen.getByText(/47 unchanged/)).toBeInTheDocument();
  });

  it("shows loading skeleton for the discovery widget while jobs are loading", async () => {
    mockUseDiscoveryJobs.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useDiscoveryJobs>);
    const { container } = await renderWithRouter(<DashboardPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("links only Active Hosts to an up-status filter", async () => {
    await renderWithRouter(<DashboardPage />);
    const active = screen.getByText("Active Hosts").closest("a")!;
    // The hosts page's own status param, so its status dropdown shows "Up".
    const url = new URL(active.href);
    expect(url.searchParams.get("status")).toBe("up");
    expect(url.searchParams.has("filter")).toBe(false);
    expect(screen.getByText("Hosts").closest("a")).toHaveAttribute("href", "/hosts");
  });

  it.each(["192.0.2.1", "2001:db8::1"])("links %s by host identity and port", async (ip) => {
    const id = "10000000-0000-4000-8000-000000000000";
    mockUseExpiringCerts.mockReturnValue({
      data: { certificates: [{ host_id: id, host_ip: ip, port: 443, hostname: "",
        not_after: "2030-01-01T00:00:00Z", days_left: 0 }] },
      isLoading: false,
    } as unknown as ReturnType<typeof useExpiringCerts>);
    await renderWithRouter(<DashboardPage />);
    const url = new URL(screen.getByText(ip).closest("a")!.href);
    expect(url.pathname).toBe("/hosts");
    expect(Object.fromEntries(url.searchParams)).toEqual({ hostId: id, certPort: "443" });
  });

  it.each([
    [3, "text-danger"],
    [10, "text-[#f97316]"],
    [20, "text-warning"],
  ])("tints a certificate expiring in %i days with %s", async (days, cls) => {
    const notAfter = new Date(Date.now() + days * 86_400_000 + 60_000).toISOString();
    mockUseExpiringCerts.mockReturnValue({
      data: { certificates: [{ host_id: "10000000-0000-4000-8000-000000000000",
        host_ip: "192.0.2.1", port: 443, hostname: "", not_after: notAfter, days_left: days }] },
      isLoading: false,
    } as unknown as ReturnType<typeof useExpiringCerts>);
    await renderWithRouter(<DashboardPage />);
    const time = screen.getByText("192.0.2.1").closest("a")!.querySelector("time")!;
    expect(time).toHaveClass(cls);
  });

  // ── Hosts by device type ─────────────────────────────────────────────────

  it("shows the hosts-by-device-type widget with counts", async () => {
    mockUseStatsSummary.mockReturnValue({
      data: {
        hosts_by_status: { up: 3 },
        hosts_by_os_family: [{ family: "Linux", count: 2 }],
        top_ports: [],
        stale_host_count: 0,
        avg_scan_duration_s: 0,
        avg_knowledge_score: 0,
        knowledge_score_distribution: { "0_25": 0, "25_50": 0, "50_75": 0, "75_100": 0 },
        hosts_by_device_type: [
          { device_type: "printer", count: 2 },
          { device_type: "unknown", count: 1 },
        ],
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useStatsSummary>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Hosts by Device Type")).toBeInTheDocument();
    expect(screen.getByText("Printer")).toBeInTheDocument();
    expect(screen.getByText("Unknown")).toBeInTheDocument();
  });

  // ── Avg scan time ────────────────────────────────────────────────────────

  it.each([
    [0, "—"],
    [0.047, "47 ms"],
    [2, "2.0 s"],
    [24.2, "24.2 s"],
    [185, "3 m 5 s"],
  ])("formats the average scan time %d s as %s", async (seconds, want) => {
    mockUseStatsSummary.mockReturnValue({
      data: {
        hosts_by_status: { up: 3 },
        hosts_by_os_family: [],
        top_ports: [],
        stale_host_count: 0,
        avg_scan_duration_s: seconds,
        avg_knowledge_score: 0,
        knowledge_score_distribution: { "0_25": 0, "25_50": 0, "50_75": 0, "75_100": 0 },
        hosts_by_device_type: [],
      },
      isLoading: false,
    } as unknown as ReturnType<typeof useStatsSummary>);
    await renderWithRouter(<DashboardPage />);
    const card = screen.getByText("Avg Scan Time").closest("div")!.parentElement!;
    expect(within(card).getByText(want)).toBeInTheDocument();
  });

  // ── Drill-down links ─────────────────────────────────────────────────────

  describe("host count links", () => {
    function linkTarget(name: string) {
      const href = screen.getByRole("link", { name }).getAttribute("href") ?? "";
      const url = new URL(href, "http://x");
      return {
        path: url.pathname,
        filter: deserializeFilter(url.searchParams.get("filter") ?? undefined),
        search: Object.fromEntries(url.searchParams),
      };
    }

    function mockSummary(overrides: Record<string, unknown> = {}, query: Record<string, unknown> = {}) {
      mockUseStatsSummary.mockReturnValue({
        data: {
          hosts_by_status: { up: 3, down: 1 },
          hosts_by_os_family: [{ family: "Linux", count: 2 }],
          top_ports: [{ port: 22, count: 15 }],
          stale_host_count: 2,
          avg_scan_duration_s: 0,
          avg_knowledge_score: 0,
          knowledge_score_distribution: { "0_25": 0, "25_50": 0, "50_75": 0, "75_100": 0 },
          hosts_by_device_type: [],
          ...overrides,
        },
        isLoading: false,
        ...query,
      } as unknown as ReturnType<typeof useStatsSummary>);
    }

    it("links a status the hosts page has no dropdown entry for by filter expression", async () => {
      mockSummary({ hosts_by_status: { archived: 2 } });
      await renderWithRouter(<DashboardPage />);
      expect(linkTarget("2 hosts with status archived")).toMatchObject({
        search: expect.not.objectContaining({ status: expect.anything() }),
        filter: { op: "AND", conditions: [{ field: "status", cmp: "is", value: "archived" }] },
      });
    });

    it("links each host status to that status", async () => {
      mockSummary();
      await renderWithRouter(<DashboardPage />);
      expect(linkTarget("3 hosts with status up")).toMatchObject({
        path: "/hosts",
        search: { status: "up" },
        filter: null,
      });
      expect(linkTarget("1 host with status down")).toMatchObject({
        search: { status: "down" },
        filter: null,
      });
      expect(screen.getByRole("link", { name: "4 total hosts" })).toHaveAttribute("href", "/hosts");
    });

    it("links each OS family to that family", async () => {
      mockSummary();
      await renderWithRouter(<DashboardPage />);
      expect(linkTarget("2 hosts with OS family Linux")).toMatchObject({
        path: "/hosts",
        filter: { op: "AND", conditions: [{ field: "os_family", cmp: "is", value: "Linux" }] },
      });
    });

    it("links each top port to hosts with that port open", async () => {
      mockSummary();
      await renderWithRouter(<DashboardPage />);
      expect(linkTarget("15 hosts with port 22 open")).toMatchObject({
        path: "/hosts",
        filter: { op: "AND", conditions: [{ field: "open_port", cmp: "is", value: "22" }] },
      });
    });

    it("opens stale hosts with the rule the count uses", async () => {
      const fetchedAt = Date.parse("2026-12-17T12:00:00Z");
      mockSummary({}, { dataUpdatedAt: fetchedAt });
      await renderWithRouter(<DashboardPage />);
      const { path, filter: expr } = linkTarget("2 stale hosts");
      expect(path).toBe("/hosts");
      const filter = expr as { conditions: Array<{ field: string; cmp: string; value: string }> };
      expect(filter.conditions[1]).toEqual({ field: "status", cmp: "is_not", value: "gone" });
      const cutoff = filter.conditions[0]!;
      expect(cutoff).toMatchObject({ field: "last_seen", cmp: "lt" });
      // The cutoff is 7 days before the count was fetched, not before now.
      expect(cutoff.value).toBe("2026-12-10T12:00:00.000Z");
    });

    it("links new, gone and changed hosts to the run's changes", async () => {
      mockUseDiscoveryJobs.mockReturnValue({
        data: { data: [{ id: "job-9", networks: ["10.0.0.0/24"], status: "completed" }] },
        isLoading: false,
      } as unknown as ReturnType<typeof useDiscoveryJobs>);
      const host = { id: "h", ip_address: "10.0.0.1", status: "up", last_seen: "", first_seen: "" };
      mockUseDiscoveryDiff.mockReturnValue({
        data: { job_id: "job-9", new_hosts: [host], gone_hosts: [], changed_hosts: [host, host],
          unchanged_count: 0 },
        isLoading: false,
        isError: false,
      } as unknown as ReturnType<typeof useDiscoveryDiff>);
      await renderWithRouter(<DashboardPage />);
      for (const name of [
        "1 new host in the last discovery run",
        "0 gone hosts in the last discovery run",
        "2 changed hosts in the last discovery run",
      ]) {
        expect(linkTarget(name)).toMatchObject({
          path: "/discovery",
          search: { job: "job-9", tab: "changes" },
        });
      }
    });

    it("links an eligible host count to that family's up hosts", async () => {
      mockUseProfileRecommendations.mockReturnValue({
        data: [{ os_family: "windows", host_count: 4, profile_name: "Windows" }],
        isLoading: false,
      } as unknown as ReturnType<typeof useProfileRecommendations>);
      await renderWithRouter(<DashboardPage />);
      expect(linkTarget("4 eligible hosts. View up hosts with OS family windows")).toMatchObject({
        path: "/hosts",
        filter: {
          op: "AND",
          conditions: [
            { field: "os_family", cmp: "is", value: "windows" },
            { field: "status", cmp: "is", value: "up" },
          ],
        },
      });
    });
  });
});

describe("DashboardPage per role", () => {
  beforeEach(() => {
    mockUseProfileRecommendations.mockReturnValue({
      data: [{ os_family: "linux", host_count: 3, profile_name: "Linux" }],
      isLoading: false,
    } as unknown as ReturnType<typeof useProfileRecommendations>);
  });

  it("shows a reader no Quick Scan or Queue Scan", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Profile Recommendations")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /quick scan/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /queue scan/i }),
    ).not.toBeInTheDocument();
  });

  it("shows an operator Quick Scan and Queue Scan", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    await renderWithRouter(<DashboardPage />);
    expect(
      screen.getByRole("button", { name: /quick scan/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /queue scan/i }),
    ).toBeInTheDocument();
  });
});

describe("Profile Recommendations", () => {
  beforeEach(() => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    mockUseProfileRecommendations.mockReturnValue({
      data: [{ os_family: "Linux", host_count: 3, profile_name: "Linux Profile" }],
      isLoading: false,
    } as unknown as ReturnType<typeof useProfileRecommendations>);
  });

  it("hides recommendations with no eligible hosts", async () => {
    mockUseProfileRecommendations.mockReturnValue({
      data: [{ os_family: "Linux", host_count: 0, profile_name: "Linux Profile" }],
      isLoading: false,
    } as unknown as ReturnType<typeof useProfileRecommendations>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.queryByText("Profile Recommendations")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Queue Scan" })).not.toBeInTheDocument();
  });

  it("keeps the widget visible when recommendations fail to load", async () => {
    mockUseProfileRecommendations.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as unknown as ReturnType<typeof useProfileRecommendations>);
    await renderWithRouter(<DashboardPage />);
    expect(screen.getByText("Profile Recommendations")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Could not load profile recommendations.");
    expect(screen.queryByRole("button", { name: "Queue Scan" })).not.toBeInTheDocument();
  });

  it.each([
    [2, 1, "Queued 2 scans for Linux. Skipped 1 host."],
    [0, 3, "Queued 0 scans for Linux. Skipped 3 hosts."],
  ])("reports %i queued and %i skipped", async (queued, skipped, message) => {
    const context = { client: createTestQueryClient(), meta: undefined };
    const mutate: ReturnType<typeof useTriggerSmartScanBatch>["mutate"] = vi.fn(
      (body, options) => {
        expect(body).toEqual({ os_family: "Linux", stage: "port_expansion" });
        options?.onSuccess?.({ queued, skipped }, body, undefined, context);
      },
    );
    mockUseTriggerSmartScanBatch.mockReturnValue({
      mutate,
      isPending: false,
    } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);

    await renderWithRouter(<DashboardPage />);
    await userEvent.click(screen.getByRole("button", { name: "Queue Scan" }));
    expect(await screen.findByText(message)).toBeInTheDocument();
  });

  it("reports an error from the queue request", async () => {
    const context = { client: createTestQueryClient(), meta: undefined };
    const mutate: ReturnType<typeof useTriggerSmartScanBatch>["mutate"] = vi.fn(
      (body, options) => {
        options?.onError?.(new Error("Queue unavailable"), body, undefined, context);
      },
    );
    mockUseTriggerSmartScanBatch.mockReturnValue({
      mutate,
      isPending: false,
    } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);

    await renderWithRouter(<DashboardPage />);
    await userEvent.click(screen.getByRole("button", { name: "Queue Scan" }));
    expect(await screen.findByText("Queue unavailable")).toBeInTheDocument();
  });
});
