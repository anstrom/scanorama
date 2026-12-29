import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { markSignedIn, resetAuthForTests } from "../lib/auth";
import { deserializeFilter } from "../lib/filter-expr";
import { createTestQueryClient, renderWithRouter, tabTo } from "../test/utils";

vi.mock("../api/hooks/use-system", () => ({ useVersion: vi.fn() }));
vi.mock("../api/hooks/use-networks", () => ({ useNetworkStats: vi.fn() }));
vi.mock("../api/hooks/use-scans", () => ({
  useRecentScans: vi.fn(),
  useRunningScans: vi.fn(),
  useScan: vi.fn(),
  useScanActivity: vi.fn(),
}));
vi.mock("../api/hooks/use-overview", () => ({
  useAddressMap: vi.fn(),
  useFailedDiscoveries: vi.fn(),
  useHostChanges: vi.fn(),
  useFailedScans: vi.fn(),
}));
vi.mock("../api/hooks/use-dashboard", () => ({ useStatsSummary: vi.fn() }));
vi.mock("../api/hooks/use-expiring-certs", () => ({ useExpiringCerts: vi.fn() }));
vi.mock("../api/hooks/use-smart-scan", () => ({
  useProfileRecommendations: vi.fn(),
  useTriggerSmartScanBatch: vi.fn(),
}));
vi.mock("../hooks/use-home-refresh", () => ({ useHomeRefresh: vi.fn() }));

vi.mock("../components/scan-detail-panel", () => ({
  ScanDetailPanel: ({
    scan,
    onScanAgain,
  }: {
    scan: { id?: string; status?: string };
    onScanAgain?: (targets: string[]) => void;
  }) => (
    <div data-testid="scan-panel">
      {scan.id} {scan.status}
      <button onClick={() => onScanAgain?.(["10.1.1.1", "10.1.1.2"])}>Rescan targets</button>
    </div>
  ),
}));
vi.mock("../components/run-scan-modal", () => ({
  RunScanModal: ({ initialTarget, onClose }: { initialTarget?: string; onClose: () => void }) => (
    <div data-testid="run-scan-modal">
      <span data-testid="run-scan-target">{initialTarget}</span>
      <button onClick={onClose}>Close scan dialog</button>
    </div>
  ),
}));
vi.mock("../components/add-network-modal", () => ({
  AddNetworkModal: () => <div data-testid="add-network-modal" />,
}));
vi.mock("../components/create-discovery-modal", () => ({
  CreateDiscoveryModal: () => <div data-testid="discovery-modal" />,
}));

const navigate = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
}));

import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useExpiringCerts } from "../api/hooks/use-expiring-certs";
import { useNetworkStats } from "../api/hooks/use-networks";
import {
  useAddressMap,
  useFailedDiscoveries,
  useHostChanges,
  useFailedScans,
} from "../api/hooks/use-overview";
import { useRecentScans, useRunningScans, useScan, useScanActivity } from "../api/hooks/use-scans";
import { useProfileRecommendations, useTriggerSmartScanBatch } from "../api/hooks/use-smart-scan";
import { useVersion } from "../api/hooks/use-system";
import { HomePage } from "./home";
import { buildingLayout, windowPosition } from "./home/building";

const DAY = 86_400_000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const NEW_SINCE = "2026-12-16T12:00:00Z";
const HOST_ID = "10000000-0000-4000-8000-000000000000";

const refetch = vi.fn();

/** Sets what a mocked query hook returns; the rest is a settled query. */
function mockQuery(hook: unknown, data: unknown, query: Record<string, unknown> = {}) {
  vi.mocked(hook as () => unknown).mockReturnValue({
    data,
    isLoading: false,
    isError: false,
    refetch,
    ...query,
  });
}
const loading = { isLoading: true };
const failed = { isError: true };

const OFFICE = {
  id: "n1",
  name: "Office",
  cidr: "10.0.0.0/24",
  cell_prefix: 32,
  cell_count: 256,
  host_count: 3,
  new_count: 1,
  omitted_hosts: 0,
  last_discovery: ago(3 * 3_600_000 + 60_000),
  cells: [
    { offset: 5, address: "10.0.0.5", state: "answered", host_id: HOST_ID, name: "nas", hosts: 1 },
    { offset: 6, address: "10.0.0.6", state: "new", host_id: "h6", hosts: 1 },
    { offset: 7, address: "10.0.0.7", state: "no_answer", host_id: "h7", name: "tv", hosts: 1 },
  ],
  excluded: [{ offset: 16, count: 16 }],
};
const CAMPUS = {
  id: "n2",
  name: "Campus",
  cidr: "10.8.0.0/16",
  cell_prefix: 24,
  cell_count: 256,
  host_count: 40,
  new_count: 0,
  omitted_hosts: 0,
  discovery_started_at: ago(60_000),
  cells: [{ offset: 2, address: "10.8.2.0/24", state: "answered", hosts: 40 }],
  excluded: [],
};

const addressMap = (overrides: Record<string, unknown> = {}) => ({
  new_since: NEW_SINCE,
  networks: [OFFICE, CAMPUS],
  totals: { answered: 41, new: 1, no_answer: 1, gone: 2 },
  hosts_outside: 0,
  ...overrides,
});

const summary = (overrides: Record<string, unknown> = {}) => ({
  hosts_by_status: { up: 3, down: 1 },
  hosts_by_os_family: [{ family: "Linux", count: 2 }],
  top_ports: [{ port: 22, count: 15 }],
  stale_host_count: 2,
  avg_scan_duration_s: 185,
  avg_knowledge_score: 0,
  knowledge_score_distribution: { "0_25": 0, "25_50": 0, "50_75": 0, "75_100": 0 },
  hosts_by_device_type: [
    { device_type: "printer", count: 2 },
    { device_type: "unknown", count: 1 },
  ],
  ...overrides,
});

function setupDefaultMocks() {
  mockQuery(useVersion, {
    version: "v0.15.0",
    service: "scanorama",
    commit: "abc1234",
    build_time: "2025-01-01T12:00:00Z",
  });
  mockQuery(useNetworkStats, {
    networks: { total: 6, active: 5 },
    hosts: { total: 42, active: 30 },
    exclusions: { total: 7, global: 3, network: 4 },
  });
  mockQuery(useAddressMap, addressMap());
  mockQuery(useHostChanges, {
    new_count: 1,
    gone_count: 2,
    returned_count: 1,
    changes: [
      { change: "new", at: ago(1000), host_id: "h6", ip_address: "10.0.0.6", vendor: "Espressif" },
      {
        change: "returned",
        at: ago(1000),
        away_since: ago(12 * DAY),
        host_id: HOST_ID,
        ip_address: "10.0.0.5",
        name: "nas",
        device_type: "nas",
      },
    ],
  });
  mockQuery(useRecentScans, {
    data: [
      {
        id: "s1",
        status: "completed",
        targets: ["192.168.1.0/24"],
        hosts_up: 10,
        open_ports: 4,
        duration_ms: 2000,
        completed_at: ago(5 * 60_000),
      },
    ],
  });
  mockQuery(useRunningScans, []);
  mockQuery(useFailedScans, []);
  mockQuery(useFailedDiscoveries, []);
  mockQuery(useScan, undefined);
  mockQuery(useScanActivity, [
    { date: "Tue", completed: 3, failed: 1, running: 0 },
    { date: "Today", completed: 0, failed: 0, running: 1 },
  ]);
  mockQuery(useStatsSummary, summary(), { dataUpdatedAt: Date.parse("2026-12-17T12:00:00Z") });
  mockQuery(useExpiringCerts, { certificates: [], days: 30 });
  mockQuery(useProfileRecommendations, []);
  vi.mocked(useTriggerSmartScanBatch).mockReturnValue({
    mutate: vi.fn(),
    isPending: false,
  } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  setupDefaultMocks();
});

const section = (name: string) => within(screen.getByRole("region", { name }));

function parseHref(href: string | null) {
  const url = new URL(href ?? "", "http://x");
  return {
    path: url.pathname,
    search: Object.fromEntries(url.searchParams),
    filter: deserializeFilter(url.searchParams.get("filter") ?? undefined),
  };
}
const linkTarget = (name: string | RegExp) =>
  parseHref(screen.getByRole("link", { name }).getAttribute("href"));

const is = (field: string, value: string) => ({ field, cmp: "is", value });
const isNot = (field: string, value: string) => ({ field, cmp: "is_not", value });
const and = (...conditions: object[]) => ({ op: "AND", conditions });

describe("HomePage headline", () => {
  it("counts the hosts and networks on the map and links to both", async () => {
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "45 hosts on 2 networks" })).toBeInTheDocument();
    expect(linkTarget("45 hosts").path).toBe("/hosts");
    expect(linkTarget("2 networks").path).toBe("/networks");
  });

  it("sums up the week and the last discovery", async () => {
    await renderWithRouter(<HomePage />);
    expect(
      screen.getByText("1 new, 2 gone, and 1 back in the last 7 days. Last discovery 3h ago."),
    ).toBeInTheDocument();
  });

  it("leaves out the kinds of change that did not happen", async () => {
    mockQuery(useHostChanges, { new_count: 0, gone_count: 0, returned_count: 1, changes: [] });
    await renderWithRouter(<HomePage />);
    expect(screen.getByText(/^1 back in the last 7 days\./)).toBeInTheDocument();
  });

  it("says so when nothing changed", async () => {
    mockQuery(useHostChanges, { new_count: 0, gone_count: 0, returned_count: 0, changes: [] });
    await renderWithRouter(<HomePage />);
    expect(
      screen.getByText(/^No hosts appeared or went away in the last 7 days\. Last discovery/),
    ).toBeInTheDocument();
  });

  it("opens the hosts that are new by the server's cutoff", async () => {
    await renderWithRouter(<HomePage />);
    await userEvent.click(screen.getByRole("button", { name: "New hosts" }));
    const { to, search } = navigate.mock.calls[0]![0];
    expect(to).toBe("/hosts");
    expect(deserializeFilter(search.filter)).toEqual(
      and({ field: "first_seen", cmp: "gt", value: NEW_SINCE }, isNot("status", "gone")),
    );
  });

  it("opens the affected hosts, counting multiple reports on one host separately", async () => {
    mockQuery(useStatsSummary, summary({ pending_mac_conflicts: 3, hosts_with_mac_conflicts: 2 }));
    await renderWithRouter(<HomePage />);
    expect(linkTarget("3 pending MAC conflicts on 2 hosts")).toMatchObject({
      path: "/hosts", search: { conflicts: "pending" },
    });
    expect(section("Needs a decision").queryByText(/^Nothing right now/)).not.toBeInTheDocument();
  });

  it("opens stale hosts with the rule and time the count uses", async () => {
    await renderWithRouter(<HomePage />);
    await userEvent.click(screen.getByRole("button", { name: "2 stale hosts" }));
    expect(deserializeFilter(navigate.mock.calls[0]![0].search.filter)).toEqual(
      and(
        // 7 days before the count was fetched, not before now.
        { field: "last_seen", cmp: "lt", value: "2026-12-10T12:00:00.000Z" },
        isNot("status", "gone"),
      ),
    );
  });

  it("leaves out stale hosts when there are none", async () => {
    mockQuery(useStatsSummary, summary({ stale_host_count: 0 }));
    await renderWithRouter(<HomePage />);
    expect(screen.queryByRole("button", { name: /stale/ })).not.toBeInTheDocument();
  });
});

describe("HomePage address map", () => {
  const at = (cells: number, offset: number) => {
    const { x, y } = windowPosition(buildingLayout(cells), offset);
    return { clientX: x + 2, clientY: y + 2 }; // jsdom places every element at 0, 0
  };
  const building = (name: string) => screen.getByRole("img", { name: `Address map of ${name}` });

  it("names every network, with a link to its hosts", async () => {
    await renderWithRouter(<HomePage />);
    expect(linkTarget("Office")).toMatchObject({ path: "/hosts", search: { net: "10.0.0.0/24" } });
    expect(screen.getByText("3 hosts, 1 new")).toBeInTheDocument();
    expect(screen.getByText("40 hosts, a window per /24")).toBeInTheDocument();
  });

  it("steps through occupied addresses without tabbing through every window", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<HomePage />);
    const window = screen.getByRole("link", { name: /nas, 10.0.0.5/ });
    await tabTo(user, window);
    await user.keyboard("{ArrowRight}");
    expect(window).toHaveAccessibleName(/10.0.0.6/);
    expect(screen.getByRole("tooltip")).toHaveTextContent("First found this week");
    expect(window).toHaveAttribute("href", "/hosts?hostId=h6");
    await user.keyboard("{ArrowLeft}");
    expect(window).toHaveAccessibleName(/nas, 10.0.0.5/);
  });

  it("marks a network with a running discovery", async () => {
    await renderWithRouter(<HomePage />);
    const label = screen.getByText("Discovery running").closest("li")!;
    expect(within(label).getByRole("link", { name: "Campus" })).toBeInTheDocument();
    expect(building("Campus").querySelector(".map-sweep")).not.toBeNull();
    expect(building("Office").querySelector(".map-sweep")).toBeNull();
  });

  it("marks a network with a running scan", async () => {
    mockQuery(useRunningScans, [
      { id: "s9", status: "running", targets: ["10.0.0.5"] },
      { id: "s10", status: "running", network_id: "n2", targets: ["10.8.0.0/16"] },
    ]);
    await renderWithRouter(<HomePage />);
    const label = screen.getByText("Scan running").closest("li")!;
    expect(within(label).getByRole("link", { name: "Office" })).toBeInTheDocument();
    expect(building("Office").querySelector(".map-sweep")).not.toBeNull();
    expect(within(building("Office")).getByTestId("digital-rain")).toBeInTheDocument();
    expect(screen.getByText("Discovery and scan running")).toBeInTheDocument();
  });

  it("leaves idle networks still", async () => {
    mockQuery(useAddressMap, addressMap({ networks: [OFFICE] }));
    mockQuery(useRunningScans, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(screen.queryByText(/(discovery|scan) running$/i)).not.toBeInTheDocument();
    expect(screen.queryByTestId("digital-rain")).not.toBeInTheDocument();
  });

  it("finds the window under the pointer in an enlarged building", async () => {
    await renderWithRouter(<HomePage />);
    const office = building("Office");
    const { width } = buildingLayout(256);
    vi.spyOn(office, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, width * 1.5, 0));
    const { clientX, clientY } = at(256, 40);
    fireEvent.pointerMove(office, { clientX: clientX * 1.5, clientY: clientY * 1.5 });
    expect(screen.getByRole("tooltip")).toHaveTextContent("10.0.0.40");
  });

  it("says how many IPv6 hosts are not shown", async () => {
    const v6 = { ...OFFICE, id: "n6", name: "Lab", cidr: "fd00::/64", cell_prefix: 128,
      cell_count: 3, host_count: 1500, new_count: 0, omitted_hosts: 476, excluded: [] };
    mockQuery(useAddressMap, addressMap({ networks: [v6] }));
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("1,500 hosts, 476 not shown")).toBeInTheDocument();
  });

  it.each([
    [5, "nas", "10.0.0.5. Answered last time"],
    [6, "10.0.0.6", "First found this week"],
    [7, "tv", "10.0.0.7. Did not answer last time"],
    [17, "10.0.0.17", "Excluded from scans"],
    [40, "10.0.0.40", "Unused"],
  ])("describes window %i under the pointer", async (offset, title, detail) => {
    await renderWithRouter(<HomePage />);
    fireEvent.pointerMove(building("Office"), at(256, offset));
    const tooltip = screen.getByRole("tooltip");
    expect(within(tooltip).getByText(title)).toBeInTheDocument();
    expect(within(tooltip).getByText(detail)).toBeInTheDocument();
    fireEvent.pointerLeave(building("Office"));
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();
  });

  it("describes a block of a large network", async () => {
    await renderWithRouter(<HomePage />);
    fireEvent.pointerMove(building("Campus"), at(256, 2));
    expect(screen.getByRole("tooltip")).toHaveTextContent("10.8.2.0/2440 hosts");
  });

  it("opens the host, or the block's hosts, behind a window", async () => {
    await renderWithRouter(<HomePage />);
    fireEvent.click(building("Office"), at(256, 5));
    expect(navigate).toHaveBeenLastCalledWith({ to: "/hosts", search: { hostId: HOST_ID } });
    fireEvent.click(building("Campus"), at(256, 2));
    expect(navigate).toHaveBeenLastCalledWith({ to: "/hosts", search: { net: "10.8.2.0/24" } });
    fireEvent.click(building("Office"), at(256, 40)); // unused
    expect(navigate).toHaveBeenCalledTimes(2);
  });

  it("links the counts in the key to the hosts they count", async () => {
    await renderWithRouter(<HomePage />);
    const older = { field: "first_seen", cmp: "lt", value: NEW_SINCE };
    expect(linkTarget("Answered last time 41")).toMatchObject({
      search: { status: "up" },
      filter: and(older),
    });
    expect(linkTarget("New this week 1").filter).toEqual(
      and({ field: "first_seen", cmp: "gt", value: NEW_SINCE }, isNot("status", "gone")),
    );
    expect(linkTarget("No answer 1").filter).toEqual(
      and(isNot("status", "up"), isNot("status", "gone"), older),
    );
    expect(linkTarget("Gone 2").search).toEqual({ status: "gone" });
  });

  it("explains excluded windows only when there are any", async () => {
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("Excluded from scans")).toBeInTheDocument();
  });

  it("leaves excluded windows out of the key when there are none", async () => {
    mockQuery(useAddressMap, addressMap({ networks: [CAMPUS] }));
    await renderWithRouter(<HomePage />);
    expect(screen.queryByText("Excluded from scans")).not.toBeInTheDocument();
  });

  it("mentions hosts outside the networks", async () => {
    mockQuery(useAddressMap, addressMap({ hosts_outside: 1 }));
    await renderWithRouter(<HomePage />);
    expect(
      screen.getByText("The counts include 1 host outside these networks."),
    ).toBeInTheDocument();
  });

  it("shows skeletons while it loads", async () => {
    mockQuery(useAddressMap, undefined, loading);
    await renderWithRouter(<HomePage />);
    expect(screen.getByTestId("map-loading").querySelector(".animate-pulse")).not.toBeNull();
  });

  it("falls back to the network statistics and offers a retry when it fails", async () => {
    mockQuery(useAddressMap, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "42 hosts on 5 networks" })).toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Could not load the address map.");
    await userEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledTimes(1);
    // The rest of the page still works.
    expect(screen.getByText("192.168.1.0/24")).toBeInTheDocument();
  });
});

describe("HomePage before there is data", () => {
  const nothing = { networks: [], totals: { answered: 0, new: 0, no_answer: 0, gone: 0 } };

  it("starts a new installation with adding a network", async () => {
    mockQuery(useAddressMap, addressMap(nothing));
    mockQuery(useRecentScans, { data: [] });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "Nothing on the map yet" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "This week" })).not.toBeInTheDocument();
    expect(screen.getByText(/appear below the map after the first discovery/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Add a network" }));
    expect(screen.getByTestId("add-network-modal")).toBeInTheDocument();
  });

  it("does not offer a reader to add a network", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    mockQuery(useAddressMap, addressMap(nothing));
    await renderWithRouter(<HomePage />);
    expect(screen.queryByRole("button", { name: "Add a network" })).not.toBeInTheDocument();
  });

  it("still shows scans that ran before any network was added", async () => {
    mockQuery(useAddressMap, addressMap(nothing));
    await renderWithRouter(<HomePage />);
    expect(section("Scans").getByText("192.168.1.0/24")).toBeInTheDocument();
  });

  it("offers a discovery when the networks have no hosts", async () => {
    const empty = { ...OFFICE, cells: [], host_count: 0, new_count: 0, last_discovery: undefined };
    mockQuery(useAddressMap, addressMap({ ...nothing, networks: [empty] }));
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "0 hosts on 1 network" })).toBeInTheDocument();
    expect(
      screen.getByText("No discovery has run yet. Windows light up when one finds a host."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "New hosts" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Discover hosts" }));
    expect(screen.getByTestId("discovery-modal")).toBeInTheDocument();
  });

  it("explains the missing map when hosts belong to no network", async () => {
    mockQuery(useAddressMap, addressMap({ networks: [], hosts_outside: 45 }));
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "45 hosts on 0 networks" })).toBeInTheDocument();
    expect(screen.getByText(/draws hosts on the networks they belong to/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add a network" })).toBeInTheDocument();
  });
});

describe("HomePage this week", () => {
  it("lists the changes with a link to each host", async () => {
    await renderWithRouter(<HomePage />);
    const week = section("This week");
    expect(week.getByText("Unnamed, Espressif")).toBeInTheDocument();
    expect(week.getByText("10.0.0.6, new")).toBeInTheDocument();
    expect(week.getByText("10.0.0.5, NAS, back after 12 days")).toBeInTheDocument();
    expect(parseHref(week.getByRole("link", { name: "nas" }).getAttribute("href")).search).toEqual({
      hostId: HOST_ID,
    });
    expect(week.getByRole("link", { name: "Discovery history" })).toHaveAttribute(
      "href",
      "/discovery",
    );
  });

  it("shows seven and expands to the rest", async () => {
    const changes = Array.from({ length: 10 }, (_, i) => ({
      change: "gone",
      at: ago(i * 1000),
      host_id: `h${i}`,
      ip_address: `10.0.0.${i}`,
      name: `host-${i}`,
    }));
    mockQuery(useHostChanges, { new_count: 0, gone_count: 60, returned_count: 0, changes });
    await renderWithRouter(<HomePage />);
    const week = section("This week");
    expect(week.getAllByRole("listitem")).toHaveLength(7);
    await userEvent.click(week.getByRole("button", { name: "Show 53 more" }));
    expect(week.getAllByRole("listitem")).toHaveLength(10);
    expect(week.getByText("These are the latest 10 of 60 changes.")).toBeInTheDocument();
    await userEvent.click(week.getByRole("button", { name: "Show fewer" }));
    expect(week.getAllByRole("listitem")).toHaveLength(7);
  });

  it("has loading, empty and error states", async () => {
    mockQuery(useHostChanges, undefined, loading);
    const first = await renderWithRouter(<HomePage />);
    expect(section("This week").getByTestId("rows-loading")).toBeInTheDocument();
    first.unmount();

    mockQuery(useHostChanges, { new_count: 0, gone_count: 0, returned_count: 0, changes: [] });
    const second = await renderWithRouter(<HomePage />);
    expect(
      section("This week").getByText("No hosts appeared or went away in the last 7 days."),
    ).toBeInTheDocument();
    second.unmount();

    mockQuery(useHostChanges, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(section("This week").getByRole("alert")).toHaveTextContent(
      "Could not load recent changes.",
    );
  });
});

describe("HomePage scans", () => {
  it("shows each scan's result", async () => {
    mockQuery(useRecentScans, {
      data: [
        { id: "r", status: "running", targets: ["10.0.0.1"], started_at: ago(4 * 60_000 + 1000) },
        { id: "p", status: "pending", targets: ["10.0.0.2"], created_at: ago(1000) },
        { id: "c", status: "completed", targets: ["10.0.0.3"], hosts_up: 1, open_ports: 6,
          duration_ms: 41_000, completed_at: ago(7_200_000 + 1000) },
        { id: "f", status: "failed", targets: ["10.0.0.4"], error_message: "timed out",
          completed_at: ago(1000) },
      ],
    });
    await renderWithRouter(<HomePage />);
    const scans = section("Scans");
    expect(scans.getByText("Running, started 4m ago")).toBeInTheDocument();
    expect(scans.getByText("Waiting to start")).toBeInTheDocument();
    expect(scans.getByText("1 host up · 6 open · 41.0 s")).toBeInTheDocument();
    expect(scans.getByText("Finished 2h ago")).toBeVisible();
    expect(scans.getByText("Failed: timed out")).toBeInTheDocument();
    expect(scans.getByText("Finished just now")).toBeVisible();
    expect(scans.getByText("Created just now")).toBeVisible();
    expect(scans.getByRole("link", { name: "All scans" })).toHaveAttribute("href", "/scans");
  });

  it("labels the timestamp it has when a finished scan lacks a completion time", async () => {
    const started = ago(10 * 60_000);
    const created = ago(12 * 60_000);
    mockQuery(useRecentScans, {
      data: [
        { id: "one", status: "completed", started_at: started, created_at: created },
        { id: "two", status: "failed", created_at: created },
        { id: "three", status: "completed" },
      ],
    });
    await renderWithRouter(<HomePage />);
    const scans = section("Scans");
    expect(scans.getByText("Started 10m ago")).toHaveAttribute("datetime", started);
    expect(scans.getByText("Created 12m ago")).toHaveAttribute("datetime", created);
    expect(scans.queryByText(/^Finished /)).toBeNull();
  });

  it("shows the scan's current state in the panel, not that of the row", async () => {
    mockQuery(useScan, { id: "s1", status: "failed" });
    await renderWithRouter(<HomePage />);
    await userEvent.click(screen.getByRole("button", { name: "192.168.1.0/24" }));
    expect(useScan).toHaveBeenLastCalledWith("s1");
    expect(screen.getByTestId("scan-panel")).toHaveTextContent("s1 failed");
  });

  it("opens the scan's panel, which can start a prefilled rescan", async () => {
    await renderWithRouter(<HomePage />);
    await userEvent.click(screen.getByRole("button", { name: "192.168.1.0/24" }));
    expect(screen.getByTestId("scan-panel")).toHaveTextContent("s1");
    await userEvent.click(screen.getByRole("button", { name: "Rescan targets" }));
    expect(screen.getByTestId("run-scan-target")).toHaveTextContent("10.1.1.1, 10.1.1.2");
    await userEvent.click(screen.getByRole("button", { name: "Close scan dialog" }));
    expect(screen.queryByTestId("run-scan-modal")).not.toBeInTheDocument();
    // The targets do not stick to the next scan.
    await userEvent.click(screen.getByRole("button", { name: "Run a scan" }));
    expect(screen.getByTestId("run-scan-target")).toBeEmptyDOMElement();
  });

  it("has loading, empty and error states", async () => {
    mockQuery(useRecentScans, undefined, loading);
    const first = await renderWithRouter(<HomePage />);
    expect(section("Scans").getByTestId("rows-loading")).toBeInTheDocument();
    first.unmount();

    mockQuery(useRecentScans, { data: [] });
    const second = await renderWithRouter(<HomePage />);
    expect(section("Scans").getByText("No scans yet.")).toBeInTheDocument();
    second.unmount();

    mockQuery(useRecentScans, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(section("Scans").getByRole("alert")).toHaveTextContent("Could not load scans.");
  });
});

describe("HomePage decisions", () => {
  const cert = (days: number, extra: Record<string, unknown> = {}) => ({
    host_id: HOST_ID,
    host_ip: "192.0.2.1",
    port: 443,
    hostname: "",
    subject_cn: `c${days}.example.com`,
    not_after: new Date(Date.now() + days * DAY + 60_000).toISOString(),
    days_left: days,
    scanned_at: new Date(Date.now() - 60_000).toISOString(),
    ...extra,
  });

  it("says when there is nothing to decide", async () => {
    await renderWithRouter(<HomePage />);
    expect(section("Needs a decision").getByText(/^Nothing right now/)).toBeInTheDocument();
  });

  it.each(["192.0.2.1", "2001:db8::1"])("links a certificate on %s to its host and port", async (ip) => {
    mockQuery(useExpiringCerts, { certificates: [cert(3, { host_ip: ip })] });
    await renderWithRouter(<HomePage />);
    expect(linkTarget("c3.example.com certificate expires in 3 days")).toMatchObject({
      path: "/hosts",
      search: { hostId: HOST_ID, certPort: "443" },
    });
    expect(screen.getByText(`${ip}, port 443`)).toBeInTheDocument();
    expect(screen.getByText("observed 1m ago")).toBeInTheDocument();
  });

  it("marks an old observation as stale in the certificate list", async () => {
    mockQuery(useExpiringCerts, {
      certificates: [cert(3, { scanned_at: new Date(Date.now() - 9 * DAY).toISOString() })],
    });
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("observed 9d ago, stale")).toBeInTheDocument();
  });

  it("collects certificates with more time left in one row", async () => {
    mockQuery(useExpiringCerts, {
      certificates: [cert(3), cert(10, { port: 8443 }), cert(20, { port: 9443 })],
    });
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("2 more certificates expire within 30 days")).toBeInTheDocument();
    expect(
      screen.getByText("c10.example.com expires in 10 days, c20.example.com expires in 20 days"),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Show certificates" }));
    const more = within(screen.getByRole("list", { name: "More certificates" }));
    const row = (name: string) => more.getByRole("link", { name }).closest("li")!;
    expect(row("c10.example.com").querySelector("time")).toHaveClass("text-[#f97316]");
    expect(row("c20.example.com").querySelector("time")).toHaveClass("text-warning");
    expect(linkTarget("c20.example.com").search).toEqual({ hostId: HOST_ID, certPort: "9443" });
  });

  it("offers to repeat a scan that failed in the last day", async () => {
    const scan = { status: "failed", targets: ["10.0.0.0/26"], error_message: "timed out" };
    mockQuery(
      useFailedScans,
      [
        { ...scan, id: "f2", completed_at: ago(3_600_000) },
        { ...scan, id: "f1", completed_at: ago(7_200_000) },
      ],
    );
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("timed out, 2 times in the last day")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Scan of 10.0.0.0/26 failed" }));
    expect(screen.getByTestId("scan-panel")).toHaveTextContent("f2");
    await userEvent.click(screen.getByRole("button", { name: "Scan again" }));
    expect(screen.getByTestId("run-scan-target")).toHaveTextContent("10.0.0.0/26");
  });

  it("links to the scans page past three failed targets", async () => {
    const failures = [1, 2, 3, 4, 5].map((i) => ({
      id: `f${i}`,
      status: "failed",
      targets: [`10.0.0.${i}`],
      completed_at: ago(i * 1000),
    }));
    mockQuery(useFailedScans, failures);
    await renderWithRouter(<HomePage />);
    expect(screen.getAllByRole("button", { name: /^Scan of/ })).toHaveLength(3);
    expect(linkTarget("2 more targets with failed scans").path).toBe("/scans");
  });

  it("links a failed discovery to its run", async () => {
    const run = { networks: ["10.0.0.0/24"], last_error: "nmap failed" };
    mockQuery(
      useFailedDiscoveries,
      [{ ...run, id: "d1", status: "failed", completed_at: ago(3_600_000) }],
    );
    await renderWithRouter(<HomePage />);
    expect(linkTarget("Discovery of 10.0.0.0/24 failed")).toMatchObject({
      path: "/discovery",
      search: { job: "d1" },
    });
    expect(screen.getByText("nmap failed")).toBeInTheDocument();
  });

  it("links to the discovery history past three networks", async () => {
    const failures = [1, 2, 3, 4].map((i) => ({
      id: `d${i}`,
      networks: [`10.0.${i}.0/24`],
      completed_at: ago(i * 1000),
    }));
    mockQuery(useFailedDiscoveries, failures);
    await renderWithRouter(<HomePage />);
    expect(screen.getAllByRole("link", { name: /^Discovery of/ })).toHaveLength(3);
    expect(linkTarget("1 more network with failed discoveries").path).toBe("/discovery");
  });

  it("reports each list that fails to load and keeps the others", async () => {
    mockQuery(useStatsSummary, undefined, failed);
    mockQuery(useExpiringCerts, undefined, failed);
    mockQuery(useFailedScans, undefined, failed);
    mockQuery(useFailedDiscoveries, undefined, failed);
    mockQuery(useProfileRecommendations, undefined, failed);
    await renderWithRouter(<HomePage />);
    const decisions = section("Needs a decision");
    expect(decisions.getByText("Could not load MAC conflicts.")).toBeInTheDocument();
    expect(decisions.getByText("Could not load certificates.")).toBeInTheDocument();
    expect(decisions.getByText("Could not load failed scans.")).toBeInTheDocument();
    expect(decisions.getByText("Could not load failed discoveries.")).toBeInTheDocument();
    expect(decisions.getByText("Could not load profile recommendations.")).toBeInTheDocument();
    expect(decisions.queryByText(/^Nothing right now/)).not.toBeInTheDocument();
  });

  it("shows skeletons while it loads", async () => {
    mockQuery(useExpiringCerts, undefined, loading);
    await renderWithRouter(<HomePage />);
    const decisions = section("Needs a decision");
    expect(decisions.getByTestId("rows-loading")).toBeInTheDocument();
    expect(decisions.queryByText(/^Nothing right now/)).not.toBeInTheDocument();
  });

  describe("profile recommendations", () => {
    beforeEach(() => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
      mockQuery(useProfileRecommendations, [
        { os_family: "Linux", host_count: 3, host_ids: ["a", "b", "c"], profile_name: "Linux Server" },
      ]);
    });

    it("names the profile and links to the hosts it counts", async () => {
      await renderWithRouter(<HomePage />);
      expect(screen.getByText("3 Linux hosts lack a deeper scan")).toBeInTheDocument();
      expect(screen.getByText(/Profile: Linux Server\./)).toBeInTheDocument();
      expect(linkTarget("Show the 3 hosts")).toMatchObject({
        path: "/hosts",
        filter: and(is("host_id", "a,b,c")),
      });
    });

    it("hides recommendations with no eligible hosts", async () => {
      mockQuery(useProfileRecommendations, [{ os_family: "Linux", host_count: 0 }]);
      await renderWithRouter(<HomePage />);
      expect(screen.queryByText(/deeper scan/)).not.toBeInTheDocument();
    });

    type Mutate = ReturnType<typeof useTriggerSmartScanBatch>["mutate"];
    const context = { client: createTestQueryClient(), meta: undefined };
    const mockMutate = (mutate: Mutate) =>
      vi.mocked(useTriggerSmartScanBatch).mockReturnValue({
        mutate,
        isPending: false,
      } as unknown as ReturnType<typeof useTriggerSmartScanBatch>);

    it.each([
      [2, 1, "Queued 2 scans for Linux. Skipped 1 host."],
      [0, 3, "Queued 0 scans for Linux. Skipped 3 hosts."],
    ])("reports %i queued and %i skipped", async (queued, skipped, message) => {
      mockMutate(
        vi.fn((body, options) => {
          expect(body).toEqual({ os_family: "Linux", stage: "port_expansion" });
          options?.onSuccess?.({ queued, skipped }, body, undefined, context);
        }),
      );
      await renderWithRouter(<HomePage />);
      await userEvent.click(screen.getByRole("button", { name: "Queue scans for Linux" }));
      expect(await screen.findByText(message)).toBeInTheDocument();
    });

    it("reports an error from the queue request", async () => {
      mockMutate(
        vi.fn((body, options) =>
          options?.onError?.(new Error("Queue unavailable"), body, undefined, context),
        ),
      );
      await renderWithRouter(<HomePage />);
      await userEvent.click(screen.getByRole("button", { name: "Queue scans for Linux" }));
      expect(await screen.findByText("Queue unavailable")).toBeInTheDocument();
    });
  });
});

describe("HomePage per role", () => {
  beforeEach(() => {
    mockQuery(useProfileRecommendations, [
      { os_family: "Linux", host_count: 3, profile_name: "Linux Server" },
    ]);
    mockQuery(
      useFailedScans,
      [{ id: "f", status: "failed", targets: ["10.0.0.1"], completed_at: ago(1000) }],
    );
  });
  const actions = [/^run a scan$/i, /^scan again$/i, /^queue scans/i];

  it("shows a reader what was found, without actions that start scans", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("3 Linux hosts lack a deeper scan")).toBeInTheDocument();
    for (const name of actions) {
      expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    }
  });

  it("offers them to an operator", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    await renderWithRouter(<HomePage />);
    for (const name of actions) {
      expect(screen.getByRole("button", { name })).toBeInTheDocument();
    }
  });
});

it("keeps what loaded before on the page when a refetch fails", async () => {
  const hooks = [
    useAddressMap,
    useFailedDiscoveries,
    useExpiringCerts,
    useHostChanges,
    useNetworkStats,
    useProfileRecommendations,
    useRecentScans,
    useFailedScans,
    useStatsSummary,
  ];
  for (const hook of hooks) {
    const { data } = (vi.mocked(hook) as unknown as () => { data: unknown })();
    mockQuery(hook, data, failed);
  }
  await renderWithRouter(<HomePage />);
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.getByRole("img", { name: "Address map of Office" })).toBeInTheDocument();
  expect(section("This week").getByText("10.0.0.6, new")).toBeInTheDocument();
  expect(section("Scans").getByText("192.168.1.0/24")).toBeInTheDocument();
  expect(section("Needs a decision").getByText(/^Nothing right now/)).toBeInTheDocument();
  expect(section("Open ports").getByText("ssh")).toBeInTheDocument();
});

describe("HomePage breakdowns", () => {
  it("come before the lists", async () => {
    await renderWithRouter(<HomePage />);
    const breakdown = screen.getByRole("region", { name: "Scans per day" });
    const list = screen.getByRole("region", { name: "This week" });
    expect(breakdown.compareDocumentPosition(list)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it("links each count to its hosts", async () => {
    await renderWithRouter(<HomePage />);
    expect(linkTarget("2 hosts: Printer").filter).toEqual(and(is("device_type", "printer")));
    expect(linkTarget("1 host: Unknown").filter).toEqual(and(is("device_type", "unknown")));
    expect(linkTarget("2 hosts with OS family Linux").filter).toEqual(and(is("os_family", "Linux")));
    expect(linkTarget("15 hosts with port 22 open").filter).toEqual(and(is("open_port", "22")));
    expect(section("Open ports").getByText("ssh")).toBeInTheDocument();
  });

  it("sums the less common device types, apart from unknown", async () => {
    const types = ["server", "laptop", "phone", "camera", "printer", "switch", "router", "nas"];
    mockQuery(
      useStatsSummary,
      summary({
        hosts_by_device_type: [
          { device_type: "unknown", count: 50 },
          ...types.map((device_type, i) => ({ device_type, count: 20 - i })),
        ],
      }),
    );
    await renderWithRouter(<HomePage />);
    const names = section("Device types").getAllByRole("link").map((l) => l.getAttribute("aria-label"));
    expect(names).toHaveLength(8);
    expect(names.slice(-2)).toEqual(["27 hosts: other device types", "50 hosts: Unknown"]);
    expect(linkTarget("27 hosts: other device types").filter).toEqual(
      and(...[...types.slice(0, 6), "unknown"].map((t) => isNot("device_type", t))),
    );
  });

  it("lists every OS family, with unknown last", async () => {
    const families = ["Linux", "Windows", "macOS", "iOS", "Android", "BSD", "Embedded", "Other"];
    mockQuery(
      useStatsSummary,
      summary({
        hosts_by_os_family: [
          { family: "Unknown", count: 50 },
          ...families.map((family, i) => ({ family, count: 20 - i })),
        ],
      }),
    );
    await renderWithRouter(<HomePage />);
    const names = section("OS families")
      .getAllByRole("link")
      .map((l) => l.getAttribute("aria-label"));
    expect(names).toEqual([
      ...families.map((family, i) => `${20 - i} hosts with OS family ${family}`),
      "50 hosts with unknown OS family",
    ]);
    expect(linkTarget("50 hosts with unknown OS family").filter).toEqual(
      and(is("os_family", "Unknown")),
    );
  });

  it("shows the scans of each day", async () => {
    await renderWithRouter(<HomePage />);
    const perDay = section("Scans per day");
    expect(perDay.getByText("Tue: 3 completed, 1 failed")).toBeInTheDocument();
    expect(perDay.getByText("Today: 0 completed, 0 failed, 1 running")).toBeInTheDocument();
  });

  it("has loading, empty and error states", async () => {
    mockQuery(useStatsSummary, undefined, loading);
    mockQuery(useScanActivity, [], loading);
    const first = await renderWithRouter(<HomePage />);
    for (const name of ["Device types", "OS families", "Open ports", "Scans per day"]) {
      expect(screen.getByRole("region", { name }).querySelector(".animate-pulse")).not.toBeNull();
    }
    first.unmount();

    mockQuery(
      useStatsSummary,
      summary({ hosts_by_device_type: [], hosts_by_os_family: [], top_ports: [] }),
    );
    mockQuery(useScanActivity, [{ date: "Today", completed: 0, failed: 0, running: 0 }]);
    const second = await renderWithRouter(<HomePage />);
    expect(screen.getByText("No hosts yet.")).toBeInTheDocument();
    expect(screen.getByText("No OS families detected yet.")).toBeInTheDocument();
    expect(screen.getByText("No open ports found yet.")).toBeInTheDocument();
    expect(screen.getByText("No scans in the last 7 days.")).toBeInTheDocument();
    second.unmount();

    mockQuery(useStatsSummary, undefined, failed);
    mockQuery(useScanActivity, [], failed);
    await renderWithRouter(<HomePage />);
    expect(section("Device types").getByRole("alert")).toHaveTextContent("Could not load device types.");
    expect(section("Scans per day").getByRole("alert")).toHaveTextContent("Could not load scan activity.");
  });
});

describe("HomePage footer", () => {
  it("shows the build and the average scan time", async () => {
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("Scanorama v0.15.0")).toBeInTheDocument();
    expect(screen.getByText("abc1234")).toBeInTheDocument();
    expect(screen.getByText(/^Built .*2025/)).toBeInTheDocument();
    expect(screen.getByText("Average scan 3 m 5 s (last 30 days)")).toBeInTheDocument();
    expect(screen.queryByText("dev build")).not.toBeInTheDocument();
  });

  it("marks a development build and leaves out what is unknown", async () => {
    mockQuery(useVersion, { version: "dev", commit: "none", build_time: "unknown" });
    mockQuery(useStatsSummary, summary({ avg_scan_duration_s: 0 }));
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("dev build")).toBeInTheDocument();
    for (const text of [/^Commit/, /^Built/, /^Average scan/]) {
      expect(screen.queryByText(text)).not.toBeInTheDocument();
    }
  });

  it.each([
    ["loads", loading],
    ["fails to load", failed],
  ])("does not call the build a development build when its version %s", async (_case, query) => {
    mockQuery(useVersion, undefined, query);
    await renderWithRouter(<HomePage />);
    expect(screen.queryByText("dev build")).not.toBeInTheDocument();
  });

  it("links the global exclusions, not the total, to the Exclusions page", async () => {
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("link", { name: "3 global exclusions" })).toHaveAttribute(
      "href",
      "/exclusions",
    );
  });
});
