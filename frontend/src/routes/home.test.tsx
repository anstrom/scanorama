import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { deserializeFilter } from "../lib/filter-expr";
import { renderWithRouter, tabTo } from "../test/utils";

vi.mock("../api/hooks/use-networks", () => ({ useNetworkStats: vi.fn() }));
vi.mock("../api/hooks/use-scans", () => ({ useRunningScans: vi.fn() }));
vi.mock("../api/hooks/use-overview", () => ({ useAddressMap: vi.fn(), useHostChanges: vi.fn() }));
vi.mock("../api/hooks/use-dashboard", () => ({ useStatsSummary: vi.fn() }));
vi.mock("../api/hooks/use-host-coverage", () => ({ useHostCoverage: vi.fn() }));
vi.mock("../api/hooks/use-hosts", () => ({ useHosts: vi.fn() }));
vi.mock("../api/hooks/use-refresh", () => ({ useRefresh: vi.fn() }));
vi.mock("../hooks/use-home-refresh", () => ({ useHomeRefresh: vi.fn() }));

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

const navigate = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => navigate,
}));

import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useHostCoverage } from "../api/hooks/use-host-coverage";
import { useHosts } from "../api/hooks/use-hosts";
import { useNetworkStats } from "../api/hooks/use-networks";
import { useAddressMap, useHostChanges } from "../api/hooks/use-overview";
import { useRefresh, type RefreshStatus } from "../api/hooks/use-refresh";
import { useRunningScans } from "../api/hooks/use-scans";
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
    { device_type: "virtual_machine", count: 1 },
    { device_type: "unknown", count: 1 },
  ],
  ...overrides,
});

const start = vi.fn();
const stop = vi.fn();

function mockRefresh(status: RefreshStatus, options = {}) {
  const running = status.state === "discovering" || status.state === "scanning";
  mockQuery(useRefresh, undefined, { start, stop, status, running, disabled: running, retry: refetch, ...options });
}

function setupDefaultMocks() {
  mockRefresh({ state: "idle" });
  mockQuery(useHostCoverage, { total: 3, missing: { device_type: 1 } });
  mockQuery(useHosts, { data: [], pagination: { total_items: 0 } });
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
  mockQuery(useRunningScans, []);
  mockQuery(useStatsSummary, summary());
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  markSessionKnown();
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

  it("keeps operational details and verdicts off the page", async () => {
    mockQuery(useStatsSummary, summary({ hosts_with_mac_conflicts: 2 }));
    const { container } = await renderWithRouter(<HomePage />);
    expect(container).not.toHaveTextContent(/needs? attention|all clear|normal day|healthy|alert|conflict|confidence|evidence|certificate|duration|scans per day|recent scans|build time/i);
  });
});

describe("HomePage online identification", () => {
  it.each([
    [61, 12, "49 of 61 online hosts identified", { status: "up", type: "unknown" }],
    [61, 0, "All 61 online hosts identified", { status: "up" }],
    [1, 1, "0 of 1 online host identified", { status: "up", type: "unknown" }],
    [1, 0, "1 online host identified", { status: "up" }],
  ] as const)("links %s online hosts with %s unknown to the matching list", async (total, unknown, label, search) => {
    mockQuery(useHostCoverage, { total, missing: { device_type: unknown } });
    await renderWithRouter(<HomePage />);
    expect(useHostCoverage).toHaveBeenCalledWith({ status: "up" });
    expect(linkTarget(label)).toEqual({ path: "/hosts", search, filter: null });
  });

  it.each([
    ["loading", undefined, loading],
    ["a failed update", { total: 61, missing: { device_type: 12 } }, failed],
    ["no online hosts", { total: 0, missing: { device_type: 0 } }, {}],
    ["missing counts", { total: 5 }, {}],
    ["too many unknown hosts", { total: 3, missing: { device_type: 4 } }, {}],
    ["a negative count", { total: 3, missing: { device_type: -1 } }, {}],
  ] as const)("keeps the headline and summary without the line during %s", async (_reason, data, state) => {
    mockQuery(useHostCoverage, data, state);
    await renderWithRouter(<HomePage />);
    const hero = section("Address map");
    expect(hero.queryByText(/online hosts? identified/)).not.toBeInTheDocument();
    expect(hero.getByRole("heading", { name: "45 hosts on 2 networks" })).toBeInTheDocument();
    expect(hero.getByText(/Last discovery 3h ago/)).toBeInTheDocument();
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
    expect(screen.getByText("Device types")).toBeInTheDocument();
  });
});

describe("HomePage before there is data", () => {
  const nothing = { networks: [], totals: { answered: 0, new: 0, no_answer: 0, gone: 0 } };

  it("starts a new installation with adding a network", async () => {
    mockQuery(useAddressMap, addressMap(nothing));
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "Nothing on the map yet" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "New and changed" })).not.toBeInTheDocument();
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

  it("explains the map when the networks have no hosts", async () => {
    const empty = { ...OFFICE, cells: [], host_count: 0, new_count: 0, last_discovery: undefined };
    mockQuery(useAddressMap, addressMap({ ...nothing, networks: [empty] }));
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("heading", { name: "0 hosts on 1 network" })).toBeInTheDocument();
    expect(
      screen.getByText("No discovery has run yet. Windows light up when one finds a host."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "New hosts" })).not.toBeInTheDocument();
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
  it("links each change with the name or maker, type, address and day", async () => {
    await renderWithRouter(<HomePage />);
    const week = section("New and changed");
    const host = week.getByRole("link", { name: /nas NAS 10.0.0.5 back after 12 days Today/ });
    expect(host.querySelector("svg")).not.toBeNull();
    expect(host).toHaveAttribute("href", `/hosts?hostId=${HOST_ID}`);
    expect(week.getByRole("link", { name: /Espressif Unknown 10.0.0.6 new Today/ })).toBeInTheDocument();
  });

  it("treats a randomized address as unnamed and keeps a real display name", async () => {
    mockQuery(useHostChanges, {
      new_count: 2,
      changes: [
        { change: "new", host_id: "h1", ip_address: "192.0.2.1", vendor: "Randomized MAC" },
        { change: "new", host_id: "h2", ip_address: "192.0.2.2", vendor: "Randomized MAC", name: "Lab tablet" },
      ],
    });
    await renderWithRouter(<HomePage />);
    const list = section("New and changed");
    expect(list.getByRole("link", { name: /Unnamed host Unknown 192.0.2.1/ })).toBeInTheDocument();
    expect(list.getByRole("link", { name: /Lab tablet Unknown 192.0.2.2/ })).toBeInTheDocument();
    expect(list.queryByText("Randomized MAC")).not.toBeInTheDocument();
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
    const week = section("New and changed");
    expect(week.getAllByRole("listitem")).toHaveLength(7);
    await userEvent.click(week.getByRole("button", { name: "Show 3 more" }));
    expect(week.getAllByRole("listitem")).toHaveLength(10);
    expect(week.getByText("These are the latest 10 of 60 changes.")).toBeInTheDocument();
    await userEvent.click(week.getByRole("button", { name: "Show fewer" }));
    expect(week.getAllByRole("listitem")).toHaveLength(7);
  });

  it("has loading, empty and error states", async () => {
    mockQuery(useHostChanges, undefined, loading);
    const first = await renderWithRouter(<HomePage />);
    expect(section("New and changed").getByTestId("rows-loading")).toBeInTheDocument();
    first.unmount();

    mockQuery(useHostChanges, { new_count: 0, gone_count: 0, returned_count: 0, changes: [] });
    const second = await renderWithRouter(<HomePage />);
    expect(
      section("New and changed").getByText("No hosts appeared or went away in the last 7 days."),
    ).toBeInTheDocument();
    second.unmount();

    mockQuery(useHostChanges, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(section("New and changed").getByRole("alert")).toHaveTextContent(
      "Could not load recent changes.",
    );
  });
});


describe("HomePage unidentified hosts", () => {
  it("prefers a DNS name to a guess and skips address-only names and randomized makers", async () => {
    const identity = { hardware: { state: "unidentified", shown: { label: "Lab hub" } } };
    mockQuery(useHosts, { data: [
      { id: "h1", ip_address: "192.0.2.1", display_name: "lab.example.test", display_name_source: "dns_zone",
        identity, vendor: "Example Maker" },
      { id: "h2", ip_address: "192.0.2.2", display_name: "192.0.2.2", identity, vendor: "Example Maker" },
      { id: "h3", ip_address: "192.0.2.3", vendor: "Randomized MAC" },
      { id: "h4", ip_address: "192.0.2.4", vendor: "Randomized MAC",
        identity: { hardware: { state: "unidentified", suggestions: [], description: "Randomized MAC" } } },
    ] });
    await renderWithRouter(<HomePage />);
    const list = section("Not identified yet");
    expect(list.getByRole("link", { name: "192.0.2.1 lab.example.test 0 open ports" })).toBeInTheDocument();
    expect(list.getByRole("link", { name: "192.0.2.2 Lab hub 0 open ports" })).toBeInTheDocument();
    expect(list.getAllByText("Unknown maker")).toHaveLength(2);
    expect(list.queryByText("Randomized MAC")).not.toBeInTheDocument();
  });

  it("requests five, shows a guess or maker and links the total to the same filter", async () => {
    const hosts = Array.from({ length: 6 }, (_, i) => ({
      id: `h${i}`, ip_address: `192.0.2.${i + 1}`, device_type: "unknown", open_ports: i,
      vendor: "Example Maker",
      identity: { hardware: { state: "unidentified", shown: { label: i === 0 ? "Lab hub" : "Example Maker" } } },
    }));
    mockQuery(useHosts, { data: hosts, pagination: { total_items: 17 } });
    await renderWithRouter(<HomePage />);
    expect(useHosts).toHaveBeenCalledWith(expect.objectContaining({ device_type: "unknown", page_size: 5 }));
    const list = section("Not identified yet");
    expect(list.getAllByRole("listitem")).toHaveLength(5);
    expect(list.getByRole("link", { name: "192.0.2.1 Lab hub 0 open ports" })).toHaveAttribute("href", "/hosts?hostId=h0");
    expect(list.getByRole("link", { name: "192.0.2.2 Example Maker 1 open port" })).toHaveAttribute("href", "/hosts?hostId=h1");
    expect(linkTarget("Show all 17")).toMatchObject({ path: "/hosts", search: { type: "unknown" } });
  });

  it.each([[1, "1 address is"], [2, "2 addresses are"]])("counts %i shared addresses, even without unknown hosts", async (count, text) => {
    mockQuery(useStatsSummary, summary({ pending_mac_conflicts: 4, hosts_with_mac_conflicts: count }));
    await renderWithRouter(<HomePage />);
    expect(section("Not identified yet").getByText(/more than one device/)).toHaveTextContent(text);
    expect(linkTarget(/Choose which one/)).toMatchObject({ path: "/hosts", search: { conflicts: "pending" } });
    expect(screen.queryByText(/Show all/)).not.toBeInTheDocument();
  });

  it("leaves the section out when empty", async () => {
    await renderWithRouter(<HomePage />);
    expect(screen.queryByText("Not identified yet")).not.toBeInTheDocument();
  });
});

describe("HomePage device types", () => {
  it("links every type, including unknown, and offers ways to explore the inventory", async () => {
    await renderWithRouter(<HomePage />);
    expect(linkTarget("Printer 2")).toMatchObject({ path: "/hosts", search: { type: "printer" } });
    expect(linkTarget("Virtual machine 1").search).toEqual({ type: "virtual_machine" });
    expect(linkTarget("Unknown 1").search).toEqual({ type: "unknown" });
    expect(section("Device types").getAllByRole("listitem").every((row) => row.querySelector("svg"))).toBe(true);
    expect(linkTarget("By OS").search).toEqual({ sort: "os_family", order: "asc" });
    expect(linkTarget("Services").path).toBe("/services");
    expect(linkTarget("Open ports").search).toEqual({ sort: "open_ports" });
  });

  it("says when there are no hosts", async () => {
    mockQuery(useStatsSummary, summary({ hosts_by_device_type: [] }));
    await renderWithRouter(<HomePage />);
    expect(section("Device types").getByText("No hosts yet.")).toBeInTheDocument();
  });
});

describe.each([
  ["Not identified yet", useHosts, "unidentified hosts"],
  ["Device types", useStatsSummary, "device types"],
] as const)("%s", (title, hook, what) => {
  it("shows loading rows", async () => {
    mockQuery(hook, undefined, loading);
    await renderWithRouter(<HomePage />);
    expect(section(title).getByTestId("rows-loading").querySelector(".animate-pulse")).not.toBeNull();
  });

  it("offers a retry on failure", async () => {
    mockQuery(hook, undefined, failed);
    await renderWithRouter(<HomePage />);
    expect(section(title).getByRole("alert")).toHaveTextContent(`Could not load ${what}.`);
    await userEvent.click(section(title).getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });
});

describe("HomePage refresh", () => {
  it("starts a refresh of all networks or one network and keeps both secondary actions", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<HomePage />);
    await user.click(screen.getByRole("button", { name: "Refresh all" }));
    expect(start).toHaveBeenCalledWith();
    screen.getByRole("button", { name: "Refresh Office" }).focus();
    await user.keyboard("{Enter}");
    expect(start).toHaveBeenLastCalledWith("n1");
    await user.click(screen.getByRole("button", { name: "Run a scan" }));
    expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close scan dialog" }));
    await user.click(screen.getByRole("button", { name: "Add a network" }));
    expect(screen.getByTestId("add-network-modal")).toBeInTheDocument();
  });

  it.each([
    [{ state: "discovering", networks_done: 1, networks_total: 3 }, "Looking for hosts: 1 of 3 networks"],
    [{ state: "discovering", networks_done: 2, networks_failed: 1, networks_total: 3 }, "Looking for hosts: 3 of 3 networks"],
    [{ state: "discovering", networks_total: 0 }, "Looking for hosts…"],
    [{ state: "scanning", scans_done: 12, scans_queued: 30 }, "Scanning hosts: 12 of 30 scans done"],
    [{ state: "scanning", scans_done: 2, scans_failed: 1, scans_queued: 3 }, "Waiting for other scans to finish."],
    [{ state: "scanning", scans_queued: 0 }, "Checking which hosts need a scan."],
  ] as const)("shows %s without announcing every count and offers Stop", async (status, text) => {
    mockRefresh(status);
    await renderWithRouter(<HomePage />);
    expect(screen.getByText(text)).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveAttribute("aria-live", "polite");
    expect(screen.getByRole("status")).not.toHaveTextContent(/\d/);
    for (const button of screen.getAllByRole("button", { name: /^Refresh/ })) expect(button).toBeDisabled();
    await userEvent.click(screen.getByRole("button", { name: "Stop" }));
    expect(stop).toHaveBeenCalledOnce();
  });

  it("announces a wait for other scans when the refresh has finished its own", async () => {
    mockRefresh({ state: "scanning", scans_done: 9, scans_queued: 9 });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("status")).toHaveTextContent("Waiting for other scans to finish.");
    expect(screen.queryByText(/9 of 9/)).not.toBeInTheDocument();
  });

  it.each([
    ["done", "Refreshed 2 minutes ago"],
    ["stopped", "The refresh was stopped."],
    ["failed", "The refresh failed."],
  ] as const)("describes a %s refresh and lets the user start again", async (state, message) => {
    mockRefresh({ state, finished_at: ago(125_000), error: "private details" });
    await renderWithRouter(<HomePage />);
    expect(section("Address map").getByRole("status").parentElement).toHaveTextContent(message);
    expect(screen.queryByText(/private details/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Stop" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Refresh all" })).toBeEnabled();
  });

  it.each([
    [1, 0, "Discovery failed on 1 network."],
    [0, 1, "1 scan failed."],
    [2, 3, "Discovery failed on 2 networks and 3 scans failed."],
  ] as const)("reports %i failed discoveries and %i failed scans when done", async (networks, scans, sentence) => {
    mockRefresh({
      state: "done", finished_at: ago(125_000), networks_failed: networks, scans_failed: scans,
      networks_total: 3, networks_done: 3 - networks, scans_queued: 5, scans_done: 5 - scans,
    });
    await renderWithRouter(<HomePage />);
    expect(screen.getByText("Refreshed 2 minutes ago").parentElement)
      .toHaveTextContent(`Refreshed 2 minutes ago. ${sentence}`);
    expect(screen.getByRole("status")).toHaveTextContent(sentence);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps outstanding work separate from failures after Stop", async () => {
    mockRefresh({ state: "stopped", scans_done: 2, scans_failed: 1, scans_queued: 7 });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("status")).toHaveTextContent(
      "The refresh was stopped. Scans already queued can still finish. 1 scan failed.",
    );
    expect(screen.queryByText(/of 7 scans/)).not.toBeInTheDocument();
  });

  it("does not infer a scan count or claim every host was scanned when none were queued", async () => {
    mockRefresh({ state: "done", finished_at: null, scans_queued: 0, scans_done: 0, scans_failed: 0 });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("status").textContent).toBe("Refresh finished.");
  });

  it.each([
    ["start", 400, "Choose an active network."],
    ["start", 404, "The selected network no longer exists."],
    ["start", 403, "You don’t have permission to start a refresh."],
    ["stop", 403, "You don’t have permission to stop a refresh."],
  ] as const)("explains a rejected %s (%i)", async (failedAction, failureStatus, message) => {
    mockRefresh({ state: failedAction === "stop" ? "scanning" : "idle" }, { failedAction, failureStatus });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("alert")).toHaveTextContent(message);
  });

  it("hides refresh and scan actions from readers", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    await renderWithRouter(<HomePage />);
    expect(useRefresh).toHaveBeenCalledWith(false);
    expect(screen.queryByRole("button", { name: /Refresh|Run a scan|Stop/ })).not.toBeInTheDocument();
  });

  it("allows an operator to refresh without editing networks", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("button", { name: "Refresh all" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Add a network" })).not.toBeInTheDocument();
  });

  it("offers a retry if status is unavailable", async () => {
    mockRefresh({ state: "idle" }, { statusError: true });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("alert")).toHaveTextContent("Could not check the refresh.");
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(refetch).toHaveBeenCalledOnce();
  });

  it.each(["start", "stop"] as const)("reports a failed %s", async (action) => {
    mockRefresh({ state: action === "start" ? "idle" : "scanning" }, { failedAction: action });
    await renderWithRouter(<HomePage />);
    expect(screen.getByRole("alert")).toHaveTextContent(`Could not ${action} the refresh.`);
  });
});
