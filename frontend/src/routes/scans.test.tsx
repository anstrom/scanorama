import { ApiError } from "../api/errors";
import { useScanDiff } from "../api/hooks/use-scan-diff";
vi.mock("../api/hooks/use-scan-diff", () => ({
  useScanDiff: vi.fn(() => ({ isSuccess: true })),
}));
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { createUrlState } from "../test/url-state";
import { ScansPage } from "./scans";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { expectHighlighted, refetchable, renderWithRouter, tabTo } from "../test/utils";

const url = createUrlState();
const mockNavigate = url.navigate;

vi.mock("@tanstack/react-router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-router")>();
  return {
    ...actual,
    useNavigate: () => url.useNavigate(),
    useSearch: () => url.useSearch(),
  };
});

vi.mock("../api/hooks/use-scans", () => ({
  useScan: vi.fn(),
  useScans: vi.fn(),
  useScanResults: vi.fn(),
  useStopScan: vi.fn(),
  useDeleteScan: vi.fn(),
}));

const mockDownload = vi.hoisted(() => vi.fn());
vi.mock("../lib/export-url", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/export-url")>()),
  downloadExport: mockDownload,
}));

vi.mock("../api/hooks/use-profiles", () => ({
  useProfile: vi.fn(),
}));

vi.mock("../components", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../components")>();
  return {
    ...actual,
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
  };
});

import {
  useScan,
  useScans,
  useScanResults,
  useStopScan,
  useDeleteScan,
} from "../api/hooks/use-scans";
import { useProfile } from "../api/hooks/use-profiles";

const mockUseScans = vi.mocked(useScans);
const mockUseScan = vi.mocked(useScan);
const mockUseScanResults = vi.mocked(useScanResults);
const mockUseStopScan = vi.mocked(useStopScan);
const mockUseDeleteScan = vi.mocked(useDeleteScan);
const mockUseProfile = vi.mocked(useProfile);

const mockScans = [
  {
    id: "scan-1",
    status: "completed" as const,
    targets: ["192.168.1.0/24"],
    hosts_discovered: 25,
    ports_scanned: "22,80,443",
    duration_ms: 870000,
    started_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
    completed_at: new Date().toISOString(),
    name: "Weekly LAN scan",
    source: "api" as const,
    network_id: undefined,
    hosts_up: 12,
    open_ports: 7,
    scan_type: "connect" as const,
    ports: "22,80,443",
    profile_id: "profile-abc",
    error_message: undefined,
  },
  {
    id: "scan-2",
    status: "running" as const,
    source: "auto" as const,
    targets: ["10.0.0.0/8", "172.16.0.0/12"],
    hosts_discovered: 10,
    ports_scanned: undefined,
    duration_ms: undefined,
    started_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
    completed_at: undefined,
    name: undefined,
    scan_type: undefined,
    ports: undefined,
    profile_id: undefined,
    error_message: undefined,
  },
  {
    id: "scan-3",
    status: "failed" as const,
    source: "scheduled" as const,
    targets: undefined,
    hosts_discovered: undefined,
    ports_scanned: undefined,
    duration_ms: undefined,
    started_at: undefined,
    created_at: new Date().toISOString(),
    completed_at: undefined,
    name: undefined,
    scan_type: undefined,
    ports: undefined,
    profile_id: undefined,
    error_message: "Connection refused",
  },
  {
    id: "scan-4",
    status: "completed" as const,
    source: "api" as const,
    network_id: "net-1",
    hosts_up: 1,
    open_ports: 0,
    targets: ["10.0.0.0/8"],
    hosts_discovered: 5,
    ports_scanned: "22",
    duration_ms: 130000,
    started_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
    completed_at: new Date().toISOString(),
    name: undefined,
    scan_type: "connect" as const,
    ports: "22",
    profile_id: undefined,
    error_message: undefined,
  },
];

// The per-row comparison checkboxes, without the filter bar's.
function scanCheckboxes() {
  return within(
    screen.getByRole("group", { name: "Scans table" }),
  ).getAllByRole("checkbox");
}

// Cell index of each column in a data row; the checkbox is cell 0.
const COL = { what: 1, scan: 2, result: 3, startedBy: 4, started: 5, took: 6 } as const;

function cell(row: number, col: number) {
  return within(screen.getAllByRole("row")[row]!).getAllByRole("cell")[col]!;
}

function showScans(...scans: object[]) {
  mockUseScans.mockReturnValue(makeUseScansResult({
    data: { data: scans, pagination: { page: 1, page_size: 25, total_items: scans.length, total_pages: 1 } },
  }));
}

const showAutomatic = () => userEvent.click(screen.getByRole("button", { name: "Show automatic scans" }));

async function openMore(entry: string) {
  await userEvent.click(screen.getByRole("button", { name: "More" }));
  await userEvent.click(screen.getByRole("menuitem", { name: entry }));
}

const HOST_ID = "11111111-1111-4111-8111-111111111111";
const OLDER_RUN_ID = "44444444-4444-4444-8444-444444444444";
const LAST_SCAN_ID = "22222222-2222-4222-8222-222222222222";

/** The steps of one Smart Scan as one row. */
const smartRow = {
  id: "33333333-3333-4333-8333-333333333333",
  status: "completed",
  targets: ["192.0.2.10"],
  host: { id: HOST_ID, display_name: "printer-hall", display_name_source: "custom" },
  smart_scan: { combined: true, run: true, last_scan_id: LAST_SCAN_ID, steps: 4 },
  started_by: { kind: "user", name: "operator", you: true },
  hosts_up: 1,
  open_ports: 6,
  duration_ms: 130000,
  started_at: new Date().toISOString(),
};

const mockResultsData = {
  scan_id: "scan-1",
  total_hosts: 2,
  total_ports: 4,
  open_ports: 4,
  closed_ports: 0,
  generated_at: new Date().toISOString(),
  results: [
    {
      id: "r-1",
      host_ip: "192.168.1.1",
      hostname: "router.local",
      display_name: "router.local",
      display_name_source: "hostname",
      port: 80,
      protocol: "tcp",
      state: "open",
      service: "http",
    },
    {
      id: "r-2",
      host_ip: "192.168.1.2",
      hostname: undefined,
      port: 443,
      protocol: "tcp",
      state: "open",
      service: "https",
    },
  ],
  summary: {
    scan_id: "scan-1",
    total_hosts: 2,
    total_ports: 4,
    open_ports: 4,
    closed_ports: 0,
    duration_ms: 870000,
  },
};

function makeUseScansResult(overrides = {}) {
  return {
    data: {
      data: mockScans,
      pagination: { page: 1, page_size: 25, total_items: 3, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useScans>;
}

function makeUseScanResultsResult(overrides = {}) {
  return {
    data: mockResultsData,
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useScanResults>;
}

function makeUseProfileResult(overrides = {}) {
  return {
    data: { id: "profile-abc", name: "Weekly Connect Scan" },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useProfile>;
}

beforeEach(() => {
  vi.clearAllMocks();
  url.reset();
  resetAuthForTests();
  markSessionKnown();
  vi.mocked(useScanDiff).mockReset();
  mockUseScans.mockReturnValue(makeUseScansResult());
  mockUseScanResults.mockReturnValue(makeUseScanResultsResult());
  mockUseProfile.mockReturnValue(makeUseProfileResult());
  mockUseScan.mockReturnValue({
    data: undefined,
  } as unknown as ReturnType<typeof useScan>);
  mockUseStopScan.mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as unknown as ReturnType<typeof useStopScan>);
  mockUseDeleteScan.mockReturnValue({
    mutateAsync: vi.fn(),
    isPending: false,
  } as unknown as ReturnType<typeof useDeleteScan>);
});

describe("ScansPage", () => {
  // ── Filter controls ──────────────────────────────────────────
  it("renders the status filter select", () => {
    render(<ScansPage />);
    expect(
      screen.getByRole("combobox", { name: /filter by status/i }),
    ).toBeInTheDocument();
  });

  it("status select has all expected options", () => {
    render(<ScansPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    const options = within(select).getAllByRole("option");
    const values = options.map((o) => (o as HTMLOptionElement).value);
    expect(values).toEqual([
      "all",
      "pending",
      "running",
      "completed",
      "failed",
      "stopped",
    ]);
  });

  // ── Loading state ────────────────────────────────────────────
  it("renders skeleton rows when loading", () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<ScansPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThanOrEqual(8);
  });

  it("does not show empty message while loading", () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({ isLoading: true, data: undefined }),
    );
    render(<ScansPage />);
    expect(screen.queryByText("No scans found.")).not.toBeInTheDocument();
  });

  // ── Empty state ──────────────────────────────────────────────
  it("says automatic scans are hidden when the filtered list is empty", () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({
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
    render(<ScansPage />);
    expect(screen.getByText("No scans found. Automatic scans are hidden.")).toBeInTheDocument();
  });

  it("shows 'No scans found.' when the list is empty and automatic scans are shown", async () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({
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
    render(<ScansPage />);
    await showAutomatic();
    expect(screen.getByText("No scans found.")).toBeInTheDocument();
  });

  // ── Table structure ───────────────────────────────────────────
  it("renders the columns, without the optional ones", () => {
    render(<ScansPage />);
    expect(screen.getAllByRole("columnheader").slice(1).map((th) => th.textContent)).toEqual([
      "What", "Scan", "Result", "Started by", "Started", "Took",
    ]);
  });

  it("renders a row for each scan", () => {
    render(<ScansPage />);
    // 1 header row + 4 data rows
    const rows = screen.getAllByRole("row");
    expect(rows).toHaveLength(5);
  });

  // ── Scan data ─────────────────────────────────────────────────
  it("renders scan targets", () => {
    render(<ScansPage />);
    expect(screen.getByText("192.168.1.0/24")).toBeInTheDocument();
    expect(screen.getByText("10.0.0.0/8, 172.16.0.0/12")).toBeInTheDocument();
  });

  it("shows each scan's result: its status, and what it found", () => {
    render(<ScansPage />);
    expect(cell(1, COL.result)).toHaveTextContent("Done, 12 hosts");
    expect(cell(2, COL.result)).toHaveTextContent(/^Running$/);
    expect(cell(3, COL.result)).toHaveTextContent("Failed, Connection refused");
    expect(cell(4, COL.result)).toHaveTextContent("Done, 1 host");
  });

  it("shows the columns chosen in the More menu", async () => {
    render(<ScansPage />);
    await openMore("Choose columns");
    await userEvent.click(screen.getByRole("checkbox", { name: "Ports" }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Scan name" }));
    await userEvent.click(screen.getByRole("checkbox", { name: "Started by" }));
    expect(screen.getByText("22,80,443")).toBeInTheDocument();
    expect(screen.getByText("Weekly LAN scan")).toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: "Started by" })).toBeNull();
  });

  it("renders duration when present", () => {
    render(<ScansPage />);
    expect(screen.getByText("14 m 30 s")).toBeInTheDocument();
    expect(screen.getByText("2 m 10 s")).toBeInTheDocument();
  });

  // ── Em-dash for missing fields ────────────────────────────────
  it("shows em-dash for missing targets", () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    // scan-3 is the last data row (index 3)
    const cells = within(rows[3]).getAllByRole("cell");
    // Targets is index 1 (checkbox at 0)
    expect(cells[1]).toHaveTextContent("—");
  });

  it("shows em-dash for missing duration", () => {
    render(<ScansPage />);
    expect(cell(3, COL.took)).toHaveTextContent("—");
  });

  it("shows em-dash for missing started_at", () => {
    render(<ScansPage />);
    expect(cell(3, COL.started)).toHaveTextContent("—");
  });

  // ── Devices, networks and Smart Scans (#2466) ─────────────────
  it("asks for the steps of a Smart Scan as one row, in the list and in the total", () => {
    render(<ScansPage />);
    expect(mockUseScans).toHaveBeenCalledWith(
      expect.objectContaining({ page_size: 25, combine_smart_scans: true }),
    );
    expect(mockUseScans).toHaveBeenCalledWith({ page_size: 1, combine_smart_scans: true }, true);
  });

  it("shows a Smart Scan as one row that can't be compared", () => {
    showScans(smartRow, mockScans[0]!);
    render(<ScansPage />);
    expect(cell(1, COL.what)).toHaveTextContent("printer-hall192.0.2.10");
    expect(cell(1, COL.scan)).toHaveTextContent(/^Smart Scan$/);
    expect(cell(1, COL.result)).toHaveTextContent("Done, 6 open ports");
    expect(cell(1, COL.startedBy)).toHaveTextContent(/^You$/);
    expect(cell(1, COL.took)).toHaveTextContent("2 m 10 s");
    expect(within(cell(1, 0)).queryByRole("checkbox")).toBeNull();
    expect(within(cell(2, 0)).getByRole("checkbox")).toBeEnabled();
  });

  it.each([
    ["its own report", { ...smartRow }, "/hosts", { hostId: HOST_ID, run: smartRow.id }],
    ["its own report when it is an older one", { ...smartRow, id: OLDER_RUN_ID }, "/hosts", { hostId: HOST_ID, run: OLDER_RUN_ID }],
    ["its last scan, without a report", { ...smartRow, smart_scan: { ...smartRow.smart_scan, run: false } },
      "/hosts", { hostId: HOST_ID, scan: LAST_SCAN_ID }],
  ])("opens the host of a Smart Scan with %s", async (_, row, to, search) => {
    showScans(row);
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]!);
    expect(mockNavigate).toHaveBeenLastCalledWith({ to, search });
  });

  it("opens the last scan of a Smart Scan whose host is gone", async () => {
    showScans({ ...smartRow, host: undefined });
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]!);
    expect(url.search).toEqual({ scan: LAST_SCAN_ID });
  });

  it("filters by kind and starts at the first page", async () => {
    url.reset({ page: 2 });
    render(<ScansPage />);
    await userEvent.selectOptions(screen.getByLabelText("Filter by kind"), "smart");
    expect(url.search).toEqual({ kind: "smart" });
    expect(mockUseScans).toHaveBeenLastCalledWith(expect.objectContaining({ kind: "smart", page: 1 }));
  });

  it("exports the rows the filters leave", async () => {
    url.reset({ kind: "device", status: "completed" });
    render(<ScansPage />);
    await openMore("Export as CSV");
    expect(mockDownload).toHaveBeenCalledWith(
      "/api/v1/scans/export",
      expect.objectContaining({
        combine_smart_scans: true, kind: "device", status: "completed", hide_automatic: true,
      }),
      "csv",
    );
  });

  describe("on a phone", () => {
    beforeEach(() => {
      vi.stubGlobal("matchMedia", vi.fn(() => ({
        matches: false, addEventListener: vi.fn(), removeEventListener: vi.fn(),
      })));
    });
    afterEach(() => vi.unstubAllGlobals());

    it("lists scans as entries of two lines", () => {
      showScans(smartRow, { ...smartRow, id: "b", status: "running", smart_scan: { ...smartRow.smart_scan, step: 2 } });
      render(<ScansPage />);
      expect(screen.queryByRole("columnheader")).toBeNull();
      const entries = screen.getAllByRole("row");
      expect(entries[0]).toHaveTextContent("printer-hallDone");
      expect(entries[0]).toHaveTextContent("Smart Scan by you");
      expect(entries[1]).toHaveTextContent("Step 2 of 4");
    });

    it("keeps the filters behind a button and New scan in the menu", async () => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
      render(<ScansPage />);
      expect(screen.queryByLabelText("Filter by kind")).toBeNull();
      await userEvent.click(screen.getByRole("button", { name: /filters/i }));
      await userEvent.selectOptions(screen.getByLabelText("Filter by kind"), "network");
      expect(url.search).toEqual({ kind: "network" });
      await openMore("New scan");
      expect(screen.getByTestId("run-scan-modal")).toBeInTheDocument();
    });
  });

  // ── Automatic scans and search (#1387) ────────────────────────
  it("hides automatic scans by default", () => {
    render(<ScansPage />);
    expect(screen.getByText("Automatic scans hidden")).toBeInTheDocument();
    expect(mockUseScans).toHaveBeenLastCalledWith(
      expect.objectContaining({ hide_automatic: true }),
    );
  });

  it("hides automatic scans again from the More menu", async () => {
    url.reset({ automatic: "shown" });
    render(<ScansPage />);
    expect(screen.queryByText("Automatic scans hidden")).toBeNull();
    await openMore("Hide automatic scans");
    expect(url.search).toEqual({});
    expect(screen.getByText("Automatic scans hidden")).toBeInTheDocument();
  });

  it("requests every scan once automatic scans are shown", async () => {
    render(<ScansPage />);
    await showAutomatic();
    const lastCall =
      mockUseScans.mock.calls[mockUseScans.mock.calls.length - 1][0];
    expect(lastCall).not.toHaveProperty("hide_automatic");
    expect(lastCall).toHaveProperty("page", 1);
  });

  it("searches by name or target after a pause in typing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      render(<ScansPage />);
      const box = screen.getByRole("textbox", { name: "Search scans" });
      await userEvent.type(box, " 10.0.0.5 ");
      expect(mockUseScans).not.toHaveBeenCalledWith(
        expect.objectContaining({ search: expect.anything() }),
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(400);
      });
      expect(mockUseScans).toHaveBeenLastCalledWith(
        expect.objectContaining({ search: "10.0.0.5", page: 1 }),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it("sorts by duration from the column header", async () => {
    render(<ScansPage />);
    await userEvent.click(screen.getByRole("columnheader", { name: /Took/ }));
    expect(mockUseScans).toHaveBeenLastCalledWith(
      expect.objectContaining({ sort_by: "duration" }),
    );
  });

  // ── Status filter interaction ─────────────────────────────────
  it("calls useScans with the selected status filter", async () => {
    render(<ScansPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await userEvent.selectOptions(select, "running");
    expect(mockUseScans).toHaveBeenCalledWith(
      expect.objectContaining({ status: "running" }),
    );
  });

  it("calls useScans without status when 'all' is selected", async () => {
    render(<ScansPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await userEvent.selectOptions(select, "completed");
    await userEvent.selectOptions(select, "all");
    const lastCall =
      mockUseScans.mock.calls[mockUseScans.mock.calls.length - 1][0];
    expect(lastCall).not.toHaveProperty("status");
  });

  // ── Deep link ────────────────────────────────────────────────
  it("opens the detail panel for the scan named in ?scan=", () => {
    url.reset({ scan: "scan-1" });
    try {
      render(<ScansPage />);
      expect(
        screen.getByRole("dialog", { name: /scan details/i }),
      ).toBeInTheDocument();
    } finally {
      url.reset();
    }
  });

  it("fetches a ?scan= scan that is not on the current page", () => {
    const off = "99999999-9999-4999-8999-999999999999";
    url.reset({ scan: off });
    mockUseScan.mockImplementation(
      (id: string) =>
        ({
          data: id === off ? { ...mockScans[0], id: off } : undefined,
        }) as unknown as ReturnType<typeof useScan>,
    );
    try {
      render(<ScansPage />);
      expect(mockUseScan).toHaveBeenCalledWith(off);
      expect(
        screen.getByRole("dialog", { name: /scan details/i }),
      ).toBeInTheDocument();
    } finally {
      url.reset();
    }
  });

  it("opens a linked automatic scan the default filter leaves off the page", () => {
    const auto = "88888888-8888-4888-8888-888888888888";
    url.reset({ scan: auto });
    mockUseScan.mockImplementation(
      (id: string) =>
        ({
          data:
            id === auto
              ? { ...mockScans[1], id: auto, name: "Smart Scan: 10.0.0.9" }
              : undefined,
        }) as unknown as ReturnType<typeof useScan>,
    );
    try {
      render(<ScansPage />);
      expect(screen.getByText("Automatic scans hidden")).toBeInTheDocument();
      expect(mockUseScan).toHaveBeenCalledWith(auto);
      const dialog = screen.getByRole("dialog", { name: /scan details/i });
      expect(within(dialog).getByText("Smart Scan: 10.0.0.9")).toBeInTheDocument();
    } finally {
      url.reset();
    }
  });

  it("does not fetch a scan that is on the current page", () => {
    url.reset({ scan: "scan-1" });
    try {
      render(<ScansPage />);
      expect(mockUseScan).not.toHaveBeenCalledWith("scan-1");
    } finally {
      url.reset();
    }
  });

  it("clears ?scan= when the detail panel closes", async () => {
    url.reset({ scan: "scan-1", status: "completed" });
    try {
      render(<ScansPage />);
      const dialog = screen.getByRole("dialog", { name: /scan details/i });
      await userEvent.click(
        within(dialog).getByRole("button", { name: /close/i }),
      );
      expect(url.search).toEqual({ status: "completed" });
      expect(screen.queryByRole("dialog", { name: /scan details/i })).toBeNull();
    } finally {
      url.reset();
    }
  });

  it("opens a scan linked to while another one is open", async () => {
    render(<ScansPage />);
    act(() => void url.navigate({ to: "/scans", search: { scan: "scan-1" } }));
    const details = () => screen.getByRole("dialog", { name: /scan details/i });
    await userEvent.click(within(details()).getByRole("button", { name: /delete/i }));
    const confirm = { name: /confirm|yes/i };
    expect(within(details()).getByRole("button", confirm)).toBeInTheDocument();
    const first = details().textContent;
    act(() => void url.navigate({ to: "/scans", search: { scan: "scan-4" } }));
    expect(details().textContent).not.toBe(first);
    // The first scan's delete confirmation does not carry over.
    expect(within(details()).queryByRole("button", confirm)).toBeNull();
  });

  it("labels a stopped scan and keeps it apart from failed ones in the filter", async () => {
    mockUseScans.mockReturnValue(makeUseScansResult({
      data: {
        data: [{ ...mockScans[0], status: "failed", stopped: true, error_message: "stopped by user" }],
        pagination: { total_items: 1, total_pages: 1 },
      },
    } as never));
    render(<ScansPage />);
    expect(screen.getByText("Stopped", { selector: "span" })).toBeInTheDocument();
    expect(screen.queryByText("Failed", { selector: "span" })).not.toBeInTheDocument();

    const filter = screen.getByLabelText("Filter by status");
    await userEvent.selectOptions(filter, "stopped");
    expect(mockUseScans).toHaveBeenLastCalledWith(expect.objectContaining({ stopped: true }));
    expect(mockUseScans.mock.lastCall![0]).not.toHaveProperty("status");
    await userEvent.selectOptions(filter, "failed");
    expect(mockUseScans).toHaveBeenLastCalledWith(expect.objectContaining({ status: "failed", stopped: false }));
  });

  it("restores status, page and panel on reload and through history", async () => {
    mockUseScans.mockReturnValue(makeUseScansResult({
      data: { data: mockScans, pagination: { total_items: 39, total_pages: 2 } },
    }));
    const view = render(<ScansPage />);
    await userEvent.selectOptions(screen.getByLabelText("Filter by status"), "completed");
    await userEvent.click(screen.getByLabelText("Next page"));
    await userEvent.click(screen.getAllByRole("row")[1]);
    expect(url.search).toEqual({ status: "completed", page: 2, scan: "scan-1" });
    view.unmount();
    render(<ScansPage />);
    expect(screen.getByRole("dialog", { name: /scan details/i })).toBeVisible();
    act(() => url.back());
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByText("Page 2 of 2")).toBeVisible();
    expect(mockUseScans).toHaveBeenLastCalledWith(expect.objectContaining({
      status: "completed", page: 2,
    }));
    act(() => url.back());
    expect(screen.getByText("Page 1 of 2")).toBeVisible();
    act(() => url.forward());
    await userEvent.selectOptions(screen.getByLabelText("Filter by status"), "all");
    expect(url.search).toEqual({});
  });

  it("shows matching and overall totals even on a single page", () => {
    mockUseScans.mockImplementation((params) => makeUseScansResult({
      data: { data: mockScans, pagination: {
        total_items: params?.page_size === 1 ? 58 : 12, total_pages: 1,
      } },
    }));
    render(<ScansPage />);
    expect(screen.getByText("12 of 58 scans")).toBeVisible();
  });

  it("writes a clicked scan to the URL, and Back closes it", async () => {
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    expect(url.search).toEqual({ scan: "scan-1" });
    act(() => url.back());
    expect(screen.queryByRole("dialog", { name: /scan details/i })).toBeNull();
  });

  it("opens no detail panel without ?scan=", () => {
    render(<ScansPage />);
    expect(screen.queryByRole("dialog", { name: /scan details/i })).toBeNull();
  });

  // ── Detail panel: open on row click ──────────────────────────
  it("opens the detail panel when a scan row is clicked", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    // Click scan-1 row (index 1)
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /scan details/i }),
    ).toBeInTheDocument();
  });

  it("shows the scan targets in the detail panel header", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("192.168.1.0/24")).toBeInTheDocument();
  });

  // ── Long target lists (a network scan of its active hosts) ───
  const manyTargets = Array.from({ length: 12 }, (_, i) => `10.0.1.${i + 1}`);
  function renderLongTargetScan() {
    mockUseScans.mockReturnValue(
      makeUseScansResult({
        data: {
          data: [
            {
              ...mockScans[0],
              id: "scan-many",
              name: "Network scan: Lab (10.0.0.0/23, 12 active hosts)",
              targets: manyTargets,
            },
          ],
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 1,
            total_pages: 1,
          },
        },
      }),
    );
    render(<ScansPage />);
  }

  it("shows a long target list compactly in the table", () => {
    renderLongTargetScan();
    const cell = screen.getByText("10.0.1.1, 10.0.1.2 +10 more");
    expect(cell).toHaveAttribute("title", manyTargets.join(", "));
    expect(screen.queryByText(manyTargets.join(", "))).not.toBeInTheDocument();
  });

  it("lists every target of a long target list in the detail panel", async () => {
    renderLongTargetScan();
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(
      within(dialog).getByText("10.0.1.1, 10.0.1.2 +10 more"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("12 targets")).toBeInTheDocument();
    for (const t of manyTargets) {
      expect(within(dialog).getByText(t)).toBeInTheDocument();
    }
  });

  it("shows no expandable target list for a scan with few targets", async () => {
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).queryByText(/\d+ targets/)).not.toBeInTheDocument();
  });

  it("shows the scan status badge in the detail panel", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    // completed appears in the table AND in the panel header badge
    const badges = within(dialog).getAllByText("completed");
    expect(badges.length).toBeGreaterThanOrEqual(1);
  });

  it("shows the scan ID in the detail panel metadata", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("scan-1")).toBeInTheDocument();
  });

  it("shows the scan name in the detail panel when present", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("Weekly LAN scan")).toBeInTheDocument();
  });

  it("formats the duration in the detail panel", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("14 m 30 s")).toBeInTheDocument();
  });

  it("shows the scan type in the detail panel when present", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("connect")).toBeInTheDocument();
  });

  it("shows the ports in the detail panel when present", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("22, 80, 443")).toBeInTheDocument();
  });

  it("shows responding host count in the detail panel", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    // The scan's own hosts_up (12), as in the list row, not the 2 hosts that
    // happen to have result rows.
    expect(within(dialog).getByText("12 responding")).toBeInTheDocument();
  });

  it("shows whole-scan counts from the summary, not the current page", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          total_hosts: 12,
          summary: {
            scan_id: "scan-1",
            total_hosts: 12,
            total_ports: 241,
            open_ports: 13,
            closed_ports: 200,
            filtered_ports: 27,
          },
          pagination: {
            page: 1,
            page_size: 2,
            total_items: 13,
            total_pages: 7,
          },
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("12 responding")).toBeInTheDocument();
    expect(within(dialog).getByText("Open Ports (13)")).toBeInTheDocument();
    expect(within(dialog).getByText("Results 1–2 of 13")).toBeInTheDocument();
    // closed, filtered, open, then the one port in a state the summary
    // doesn't break out (unknown).
    expect(within(dialog).getByText("200")).toBeInTheDocument();
    expect(within(dialog).getByText("27")).toBeInTheDocument();
    expect(within(dialog).getByText("13")).toBeInTheDocument();
    expect(within(dialog).getByText("1")).toBeInTheDocument();
  });

  it("falls back to the page's counts when the summary is all zeros", async () => {
    // The server sends a zeroed summary when it can't compute one.
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          total_hosts: 0,
          open_ports: 0,
          summary: {
            scan_id: "scan-1",
            total_hosts: 0,
            total_ports: 0,
            open_ports: 0,
            closed_ports: 0,
          },
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("Open Ports (2)")).toBeInTheDocument();
    expect(within(dialog).getByText("12 responding")).toBeInTheDocument();
  });

  it("hides the OS rows for a scan that covered several hosts", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          results: mockResultsData.results.map((r) => ({
            ...r,
            os_name: "Linux 5.3 - 5.4",
            os_family: "Linux",
            os_confidence: 97,
          })),
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).queryByText("OS")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText(/Linux 5\.3 - 5\.4/),
    ).not.toBeInTheDocument();
  });

  it("shows the OS rows for a single-host scan", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          total_hosts: 1,
          summary: { ...mockResultsData.summary, total_hosts: 1 },
          results: [
            {
              ...mockResultsData.results[0],
              os_name: "Linux 5.3 - 5.4",
              os_family: "Linux",
              os_confidence: 97,
            },
          ],
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(
      within(dialog).getByText("Linux 5.3 - 5.4 (97% confidence)"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText("OS family")).toBeInTheDocument();
  });

  it("shows the profile name in the detail panel when present", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("Weekly Connect Scan")).toBeInTheDocument();
  });

  it("falls back to profile ID when profile name is not yet loaded", async () => {
    mockUseProfile.mockReturnValue(
      makeUseProfileResult({ data: undefined, isLoading: false }),
    );
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("profile-abc")).toBeInTheDocument();
  });

  it("shows a loading skeleton for profile while loading", async () => {
    mockUseProfile.mockReturnValue(
      makeUseProfileResult({ data: undefined, isLoading: true }),
    );
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(dialog.querySelector(".animate-pulse")).toBeInTheDocument();
  });

  it("shows the error message in the detail panel when present", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    // scan-3 has error_message
    await userEvent.click(rows[3]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("Connection refused")).toBeInTheDocument();
  });

  // ── Detail panel: results ─────────────────────────────────────
  it("shows scan results in the detail panel", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("192.168.1.1")).toBeInTheDocument();
    expect(within(dialog).getByText("router.local")).toBeInTheDocument();
  });

  it("hides the pagination bar when the results fit on one page", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          pagination: {
            page: 1,
            page_size: 100,
            total_items: 2,
            total_pages: 1,
          },
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(
      within(dialog).queryByRole("button", { name: /next page/i }),
    ).not.toBeInTheDocument();
  });

  it("pages through scan results with the pagination bar", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          pagination: { page: 1, page_size: 2, total_items: 5, total_pages: 3 },
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });

    expect(within(dialog).getByText("Results 1–2 of 5")).toBeInTheDocument();
    expect(within(dialog).getByText("Page 1 of 3")).toBeInTheDocument();
    expect(mockUseScanResults).toHaveBeenCalledWith(
      "scan-1",
      "completed",
      1,
      { state: "open" },
    );

    await userEvent.click(
      within(dialog).getByRole("button", { name: /next page/i }),
    );
    expect(mockUseScanResults).toHaveBeenCalledWith(
      "scan-1",
      "completed",
      2,
      { state: "open" },
    );
  });

  it("shows loading skeleton in panel while results are loading", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({ isLoading: true, data: undefined }),
    );
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    const skeletons = dialog.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("shows 'No results found.' when results array is empty", async () => {
    mockUseScanResults.mockReturnValue(
      makeUseScanResultsResult({
        data: { ...mockResultsData, results: [], summary: undefined },
      }),
    );
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[3]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("No results found.")).toBeInTheDocument();
  });

  it("can show the host OS when the scan found only closed ports", async () => {
    mockUseScanResults.mockImplementation((_id, _status, _page, options) =>
      makeUseScanResultsResult({
        data: {
          ...mockResultsData,
          summary: { ...mockResultsData.summary, total_hosts: 1, open_ports: 0, closed_ports: 4 },
          results: options?.state === "open" ? [] : [
            { ...mockResultsData.results[0], state: "closed", os_name: "FreeBSD" },
          ],
        },
      }),
    );
    render(<ScansPage />);
    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(within(dialog).getByText("No open ports found.")).toBeInTheDocument();
    expect(within(dialog).getByText("FreeBSD")).toBeInTheDocument();
  });

  // ── Detail panel: close ───────────────────────────────────────
  it("closes the detail panel when the close button is clicked", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /scan details/i }),
    ).toBeInTheDocument();

    const closeButton = screen.getByRole("button", { name: /close panel/i });
    await userEvent.click(closeButton);
    expect(
      screen.queryByRole("dialog", { name: /scan details/i }),
    ).not.toBeInTheDocument();
  });

  it("closes the detail panel when the backdrop is clicked", async () => {
    render(<ScansPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /scan details/i }),
    ).toBeInTheDocument();

    // The backdrop is the fixed overlay behind the dialog
    const backdrop = document.querySelector(".fixed.inset-0.bg-black\\/40");
    expect(backdrop).not.toBeNull();
    await userEvent.click(backdrop!);
    expect(
      screen.queryByRole("dialog", { name: /scan details/i }),
    ).not.toBeInTheDocument();
  });

  // ── Pagination bar ────────────────────────────────────────────
  it("changes the rows per page and resets to the first page", async () => {
    url.reset({ page: 2, status: "completed" });
    mockUseScans.mockReturnValue(makeUseScansResult({ data: {
      data: mockScans, pagination: { total_items: 30, total_pages: 2 },
    } }));
    await renderWithRouter(<ScansPage />, { path: "/scans" });
    const size = screen.getByLabelText("Rows per page");
    expect(size).toHaveValue("25");
    await userEvent.selectOptions(size, "50");
    expect(mockUseScans).toHaveBeenLastCalledWith(
      expect.objectContaining({ page: 1, page_size: 50, status: "completed" }),
    );
    expect(size).toHaveValue("50");
    expect(url.search).toEqual({ status: "completed", size: 50 });
    act(() => url.back());
    expect(size).toHaveValue("25");
    expect(screen.getByText("Page 2 of 2")).toBeVisible();
    act(() => url.forward());
    expect(size).toHaveValue("50");
    await userEvent.selectOptions(size, "25");
    expect(url.search).toEqual({ status: "completed" });
  });

  it("shows pagination when there are multiple pages", () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({
        data: {
          data: mockScans,
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 50,
            total_pages: 2,
          },
        },
      }),
    );
    render(<ScansPage />);
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
  });

  it("does not show pagination when the scan list is empty", () => {
    mockUseScans.mockReturnValue(
      makeUseScansResult({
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
    render(<ScansPage />);
    expect(screen.getByText("0 scans")).toBeVisible();
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });

  it("renders keyboard nav container with tabIndex 0", () => {
    render(<ScansPage />);
    // containerProps mock sets tabIndex: 0 on the wrapping div
    const navDiv = document.querySelector('[tabindex="0"]');
    expect(navDiv).toBeInTheDocument();
  });

  // ── Compare button ────────────────────────────────────────────
  describe("New scan prefill", () => {
    it("opens a blank dialog when no scans are ticked", async () => {
      render(<ScansPage />);
      await userEvent.click(screen.getByRole("button", { name: "New scan" }));
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(/^$/);
    });

    it("prefills the targets of the ticked scans, merged", async () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      await userEvent.click(checkboxes[0]); // scan-1: 192.168.1.0/24
      await userEvent.click(checkboxes[3]); // scan-4: 10.0.0.0/8
      await userEvent.click(
        screen.getByRole("button", { name: "Scan selected targets (2)" }),
      );
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(
        "192.168.1.0/24, 10.0.0.0/8",
      );
    });

    it("goes back to a blank dialog once the boxes are cleared", async () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      await userEvent.click(checkboxes[0]);
      await userEvent.click(checkboxes[0]);
      expect(
        screen.queryByRole("button", { name: /scan selected targets/i }),
      ).not.toBeInTheDocument();
      await userEvent.click(screen.getByRole("button", { name: "New scan" }));
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(/^$/);
    });

    it("keeps the selection across pages", async () => {
      const pageOf = (page: number, data: typeof mockScans) =>
        makeUseScansResult({
          data: {
            data,
            pagination: {
              page,
              page_size: 25,
              total_items: 50,
              total_pages: 2,
            },
          },
        });
      mockUseScans.mockImplementation(((params: { page?: number }) =>
        params?.page === 2
          ? pageOf(2, [mockScans[3]])
          : pageOf(1, mockScans)) as unknown as typeof useScans);
      render(<ScansPage />);
      await userEvent.click(scanCheckboxes()[0]); // scan-1 on page 1
      await userEvent.click(screen.getByRole("button", { name: /next/i }));
      expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();
      await userEvent.click(
        screen.getByRole("button", { name: "Scan selected targets (1)" }),
      );
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(
        "192.168.1.0/24",
      );
    });

    it("opens a blank dialog for the n shortcut even with scans ticked", async () => {
      render(<ScansPage />);
      await userEvent.click(scanCheckboxes()[0]);
      act(() => {
        document.dispatchEvent(new Event("new-scan-requested"));
      });
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(/^$/);
    });

    it("disables the button, with the reason, when the targets exceed one scan's limit", async () => {
      const many = Array.from({ length: 150 }, (_, i) => `10.0.${Math.floor(i / 250)}.${i}`);
      mockUseScans.mockReturnValue(
        makeUseScansResult({
          data: {
            data: [{ ...mockScans[0], targets: many }],
            pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
          },
        }),
      );
      render(<ScansPage />);
      await userEvent.click(scanCheckboxes()[0]);
      const btn = screen.getByRole("button", { name: "Scan selected targets (1)" });
      expect(btn).toBeDisabled();
      expect(btn).toHaveAttribute(
        "title",
        "This scan has 150 targets; a scan takes at most 100. Scan the network from the Networks page instead.",
      );
    });

    it("ignores empty targets of a legacy scan", async () => {
      mockUseScans.mockReturnValue(
        makeUseScansResult({
          data: {
            data: [{ ...mockScans[0], targets: [""] }],
            pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
          },
        }),
      );
      render(<ScansPage />);
      await userEvent.click(scanCheckboxes()[0]);
      expect(
        screen.queryByRole("button", { name: /scan selected targets/i }),
      ).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "New scan" })).toBeInTheDocument();
    });

    it("clears the selection with Clear selection", async () => {
      render(<ScansPage />);
      expect(
        screen.queryByRole("button", { name: "Clear selection" }),
      ).not.toBeInTheDocument();
      await userEvent.click(scanCheckboxes()[0]);
      await userEvent.click(screen.getByRole("button", { name: "Clear selection" }));
      expect(screen.getByRole("button", { name: "New scan" })).toBeInTheDocument();
      expect(
        screen.queryByRole("button", { name: "Clear selection" }),
      ).not.toBeInTheDocument();
      expect(scanCheckboxes()[0]).not.toBeChecked();
    });

    it("opens a blank dialog after closing a prefilled one", async () => {
      render(<ScansPage />);
      await userEvent.click(scanCheckboxes()[0]);
      await userEvent.click(
        screen.getByRole("button", { name: "Scan selected targets (1)" }),
      );
      await userEvent.click(
        screen.getByRole("button", { name: "Close scan dialog" }),
      );
      await userEvent.click(screen.getByRole("button", { name: "Clear selection" }));
      await userEvent.click(screen.getByRole("button", { name: "New scan" }));
      expect(screen.getByTestId("run-scan-target")).toHaveTextContent(/^$/);
    });

    it("drops a scan from the selection when it is deleted from the panel", async () => {
      mockUseDeleteScan.mockReturnValue({
        mutateAsync: vi.fn().mockResolvedValue(undefined),
        isPending: false,
      } as unknown as ReturnType<typeof useDeleteScan>);
      url.reset({ scan: "scan-1" });
      try {
        render(<ScansPage />);
        await userEvent.click(scanCheckboxes()[0]);
        expect(
          screen.getByRole("button", { name: "Scan selected targets (1)" }),
        ).toBeInTheDocument();
        const dialog = screen.getByRole("dialog", { name: /scan details/i });
        await userEvent.click(within(dialog).getByRole("button", { name: /delete/i }));
        await userEvent.click(within(dialog).getByRole("button", { name: /confirm|yes/i }));
        expect(
          await screen.findByRole("button", { name: "New scan" }),
        ).toBeInTheDocument();
      } finally {
        url.reset();
      }
    });

    it("offers Rescan targets on a finished scan, prefilled with its targets", async () => {
      url.reset({ scan: "scan-1" });
      try {
        render(<ScansPage />);
        const dialog = screen.getByRole("dialog", { name: /scan details/i });
        await userEvent.click(
          within(dialog).getByRole("button", { name: /rescan targets/i }),
        );
        expect(screen.getByTestId("run-scan-target")).toHaveTextContent(
          "192.168.1.0/24",
        );
      } finally {
        url.reset();
      }
    });
  });

  describe("Compare button", () => {
    beforeEach(() => {
      mockNavigate.mockClear();
    });

    it("lets the filter bar's buttons wrap", async () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      await userEvent.click(checkboxes[0]);
      await userEvent.click(checkboxes[3]);
      // The row's width sets the width of the whole bar below sm. jsdom has no
      // layout, so this pins the classes and not the result.
      expect(
        screen.getByRole("button", { name: "Compare" }).parentElement,
      ).toHaveClass("flex-wrap", "justify-end");
    });

    it("does not show Compare button initially", () => {
      render(<ScansPage />);
      expect(screen.queryByRole("button", { name: /compare/i })).not.toBeInTheDocument();
    });

    it("shows Compare button when exactly 2 completed scans are checked", async () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      // scan-1 (idx 0) and scan-4 (idx 3) are completed; scan-2 (idx 1) and scan-3 (idx 2) are disabled
      await userEvent.click(checkboxes[0]); // scan-1
      expect(screen.queryByRole("button", { name: /compare/i })).not.toBeInTheDocument();
      await userEvent.click(checkboxes[3]); // scan-4
      expect(screen.getByRole("button", { name: /compare/i })).toBeInTheDocument();
    });

    it("shows a pending check and blocks Compare until the result arrives", async () => {
      vi.mocked(useScanDiff).mockReturnValue({
        isPending: true,
        isSuccess: false,
      } as ReturnType<typeof useScanDiff>);
      render(<ScansPage />);
      const boxes = scanCheckboxes();
      await userEvent.click(boxes[0]);
      expect(screen.queryByText("Checking comparison…")).not.toBeInTheDocument();
      await userEvent.click(boxes[3]);
      expect(screen.getByText("Checking comparison…")).toHaveAttribute("role", "status");
      expect(screen.getByRole("button", { name: "Compare" })).toBeDisabled();
    });

    it("retries a transient error without losing either selected scan", async () => {
      const refetch = vi.fn();
      vi.mocked(useScanDiff).mockReturnValue({
        isError: true,
        error: new ApiError(503, {}),
        refetch,
      } as unknown as ReturnType<typeof useScanDiff>);
      render(<ScansPage />);
      const boxes = scanCheckboxes();
      await userEvent.click(boxes[0]);
      await userEvent.click(boxes[3]);
      expect(screen.getByRole("alert")).toHaveTextContent("Unable to load the comparison.");
      await userEvent.click(screen.getByRole("button", { name: "Retry" }));
      expect(refetch).toHaveBeenCalledOnce();
      expect(boxes[0]).toBeChecked();
      expect(boxes[3]).toBeChecked();
      expect(mockNavigate).not.toHaveBeenCalled();
    });

    it("keeps the baseline and blocks navigation for incompatible scans", async () => {
      vi.mocked(useScanDiff).mockImplementation((a, b) => ({
        isError: !!(a && b),
        error: new ApiError(400, { message: "scans belong to different hosts" }),
      }) as unknown as ReturnType<typeof useScanDiff>);
      render(<ScansPage />);
      const boxes = scanCheckboxes();
      await userEvent.click(boxes[0]);
      await userEvent.click(boxes[3]);
      expect(useScanDiff).toHaveBeenCalledWith("scan-1", "scan-4");
      expect(screen.getByRole("alert")).toHaveTextContent("scans belong to different hosts");
      expect(screen.getByRole("button", { name: "Compare" })).toBeDisabled();
      await userEvent.click(screen.getByRole("button", { name: "Choose another scan" }));
      expect(boxes[0]).toBeChecked();
      expect(boxes[0]).toHaveFocus();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(boxes[3]).not.toBeChecked();
      expect(mockNavigate).not.toHaveBeenCalled();
    });

    it("navigates to /scans/diff with correct a and b params on Compare click", async () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      await userEvent.click(checkboxes[0]); // scan-1
      await userEvent.click(checkboxes[3]); // scan-4
      await userEvent.click(screen.getByRole("button", { name: /compare/i }));
      expect(mockNavigate).toHaveBeenCalledWith({
        to: "/scans/diff",
        search: { a: "scan-1", b: "scan-4" },
      });
    });

    it("disables checkboxes for non-completed scans", () => {
      render(<ScansPage />);
      const checkboxes = scanCheckboxes();
      // scan-2 is running, scan-3 is failed — both disabled
      const disabled = checkboxes.filter(
        (cb) => (cb as HTMLInputElement).disabled,
      );
      expect(disabled).toHaveLength(2);
    });
  });
});

describe("ScansPage per role", () => {
  afterEach(() => {
    url.reset();
  });

  it("shows a reader no New scan and no write actions on a scan", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    url.reset({ scan: "scan-1" });
    render(<ScansPage />);
    expect(
      screen.queryByRole("button", { name: "New scan" }),
    ).not.toBeInTheDocument();
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(
      within(dialog).queryByRole("button", { name: /rescan targets/i }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: /delete/i }),
    ).not.toBeInTheDocument();
  });

  it("ignores the n shortcut for a reader", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    render(<ScansPage />);
    act(() => {
      document.dispatchEvent(new Event("new-scan-requested"));
    });
    expect(screen.queryByTestId("run-scan-target")).not.toBeInTheDocument();
  });

  it("opens the new-scan dialog on the n shortcut for an operator", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    render(<ScansPage />);
    act(() => {
      document.dispatchEvent(new Event("new-scan-requested"));
    });
    expect(screen.getByTestId("run-scan-target")).toBeInTheDocument();
  });

  it("shows an operator New scan, Rescan targets and Delete", () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    url.reset({ scan: "scan-1" });
    render(<ScansPage />);
    expect(screen.getByRole("button", { name: "New scan" })).toBeInTheDocument();
    const dialog = screen.getByRole("dialog", { name: /scan details/i });
    expect(
      within(dialog).getByRole("button", { name: /rescan targets/i }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("button", { name: /delete/i }),
    ).toBeInTheDocument();
  });
});

describe("ScansPage — long port lists", () => {
  it("truncates the ports cell and keeps the list in the tooltip", async () => {
    const ports = Array.from({ length: 80 }, (_, i) => i + 1).join(",");
    mockUseScans.mockReturnValue(
      makeUseScansResult({
        data: {
          data: [{ ...mockScans[0], ports_scanned: ports }],
          pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<ScansPage />);
    await openMore("Choose columns");
    await userEvent.click(screen.getByRole("checkbox", { name: "Ports" }));
    expect(screen.getByTitle(ports)).toHaveClass("truncate", "max-w-28");
  });
});

describe("ScansPage keyboard", () => {
  it("marks the row the arrow keys highlight and names it on the table", async () => {
    const user = userEvent.setup();
    render(<ScansPage />);
    const table = screen.getByRole("group", { name: "Scans table" });
    await tabTo(user, table);

    await user.keyboard("{ArrowDown}{ArrowDown}");

    expectHighlighted(table, 1);
  });
});

it("leaves focus on the table after a delete from the drawer", async () => {
  const user = userEvent.setup();
  const list = refetchable(
    makeUseScansResult(),
    makeUseScansResult({
      data: { data: mockScans.slice(1), pagination: { page: 1, page_size: 25, total_items: 2, total_pages: 1 } },
    }),
  );
  vi.mocked(useScans).mockImplementation(list.useList);
  vi.mocked(useDeleteScan).mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useDeleteScan>);
  render(<ScansPage />);
  await user.click(screen.getAllByRole("row")[1]!);
  const drawer = screen.getByRole("dialog", { name: /scan details/i });
  await user.click(within(drawer).getByRole("button", { name: /delete/i }));

  await user.click(within(drawer).getByRole("button", { name: /confirm|yes/i }));

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  list.arrive();
  expect(screen.getByRole("group", { name: "Scans table" })).toHaveFocus();
});
