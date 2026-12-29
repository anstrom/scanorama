import { expectTablePagination } from "../test/pagination";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderWithRouter } from "../test/utils";
import { ScanDiffPage } from "./scan-diff";
import type { ScanDiff } from "../api/hooks/use-scan-diff";

vi.mock("../api/hooks/use-scan-diff", () => ({
  useScanDiff: vi.fn(),
}));

vi.mock("../api/hooks/use-scans", () => ({
  useScan: vi.fn(),
}));

// TanStack Router's useSearch returns an empty object by default in test.
// The page reads optional `a` and `b` params, so missing params renders the
// missing-params notice without crashing.
vi.mock("@tanstack/react-router", async (importOriginal) => {
  const original = await importOriginal<typeof import("@tanstack/react-router")>();
  return {
    ...original,
    useSearch: vi.fn(() => ({})),
    Link: ({ children, ...rest }: { children: React.ReactNode; [key: string]: unknown }) => (
      <a {...rest}>{children}</a>
    ),
  };
});

import { useScanDiff } from "../api/hooks/use-scan-diff";
import { useSearch } from "@tanstack/react-router";
import { useScan } from "../api/hooks/use-scans";
import userEvent from "@testing-library/user-event";
import { screen } from "@testing-library/react";

const mockUseScanDiff = vi.mocked(useScanDiff);
const mockUseSearch = vi.mocked(useSearch);

const idA = "aaaaaaaa-0000-0000-0000-000000000001";
const idB = "bbbbbbbb-0000-0000-0000-000000000002";

const mockDiff: ScanDiff = {
  scan_a_id: idA,
  scan_b_id: idB,
  host_id: "cccccccc-0000-0000-0000-000000000003",
  ports: [
    {
      port: 443,
      protocol: "tcp",
      state: "open",
      service_name: "https",
      status: "new",
    },
    {
      port: 80,
      protocol: "tcp",
      state: "open",
      service_name: "http",
      status: "unchanged",
    },
    {
      port: 22,
      protocol: "tcp",
      state: "open",
      service_name: "ssh",
      status: "changed",
      prev_state: "filtered",
      prev_service_name: "ssh-old",
    },
  ],
  os_changed: false,
  new_count: 1,
  closed_count: 0,
  changed_count: 1,
  unchanged_count: 1,
};

type ScanQuery = ReturnType<typeof useScan>;

/** Answers useScan by ID; an ID with no entry has failed to load. */
function mockScans(scans: Record<string, Record<string, unknown>>) {
  vi.mocked(useScan).mockImplementation(
    (id: string) =>
      ({ data: scans[id], isLoading: false, isError: !scans[id] }) as unknown as ScanQuery,
  );
}

const older = { name: "Monday sweep", targets: ["10.0.0.5"], started_at: "2026-01-05T10:00:00Z" };
const newer = { name: "", targets: ["10.0.0.5"], started_at: "2026-02-09T10:00:00Z" };

function setupDefaultMocks() {
  mockScans({ [idA]: older, [idB]: newer });
  mockUseScanDiff.mockReturnValue({
    data: undefined,
    isLoading: false,
    isError: false,
    error: null,
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
  } as any);
}

describe("ScanDiffPage", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
    mockUseSearch.mockReturnValue({ a: idA, b: idB });
  });

  it("pages the visible comparison rows", async () => {
    const ports = Array.from({ length: 32 }, (_, i) => ({
      port: i + 1, protocol: "tcp", state: "open", status: "new",
    }));
    mockUseScanDiff.mockReturnValue({
      data: { ...mockDiff, ports },
    } as unknown as ReturnType<typeof useScanDiff>);
    await renderWithRouter(<ScanDiffPage />);
    await expectTablePagination(ports.length);
  });

  it("shows missing-params notice when no IDs in URL", async () => {
    mockUseSearch.mockReturnValue({});
    const { getByText } = await renderWithRouter(<ScanDiffPage />);
    expect(getByText(/Two scan IDs are required/i)).toBeTruthy();
  });

  it("shows loading skeleton when isLoading is true", async () => {
    mockUseScanDiff.mockReturnValue({
      data: undefined,
      isLoading: true,
      isError: false,
      error: null,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
    const { container } = await renderWithRouter(<ScanDiffPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("shows error message when isError is true", async () => {
    mockUseScanDiff.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
      error: new Error("scan not found"),
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
    const { getByText } = await renderWithRouter(<ScanDiffPage />);
    expect(getByText(/Failed to load diff/i)).toBeTruthy();
    expect(getByText(/scan not found/i)).toBeTruthy();
  });

  it("renders port table with correct status badges on success", async () => {
    mockUseScanDiff.mockReturnValue({
      data: mockDiff,
      isLoading: false,
      isError: false,
      error: null,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
    const { getAllByText, getByText } = await renderWithRouter(<ScanDiffPage />);

    // Summary counts (check badge labels are rendered)
    expect(getByText("new")).toBeTruthy();

    // Status badges
    expect(getAllByText("NEW").length).toBeGreaterThan(0);
    expect(getAllByText("CHANGED").length).toBeGreaterThan(0);

    // Port numbers appear
    expect(getByText("443/tcp")).toBeTruthy();
    expect(getByText("80/tcp")).toBeTruthy();
    expect(getByText("22/tcp")).toBeTruthy();
  });

  it("shows OS changed banner when os_changed is true", async () => {
    mockUseScanDiff.mockReturnValue({
      data: {
        ...mockDiff,
        os_changed: true,
        prev_os_name: "Ubuntu 20.04",
        curr_os_name: "Ubuntu 22.04",
      },
      isLoading: false,
      isError: false,
      error: null,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
    const { getByText } = await renderWithRouter(<ScanDiffPage />);
    expect(getByText(/OS changed/i)).toBeTruthy();
    expect(getByText("Ubuntu 22.04")).toBeTruthy();
  });

  it("shows no-changes notice when all counts are zero", async () => {
    mockUseScanDiff.mockReturnValue({
      data: {
        ...mockDiff,
        ports: [],
        new_count: 0,
        closed_count: 0,
        changed_count: 0,
        unchanged_count: 0,
      },
      isLoading: false,
      isError: false,
      error: null,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
    const { getByText } = await renderWithRouter(<ScanDiffPage />);
    expect(getByText(/No changes detected/i)).toBeTruthy();
  });

  const lastDiffArgs = () => mockUseScanDiff.mock.lastCall;

  it("takes the older scan as baseline whichever order the URL has", async () => {
    mockUseSearch.mockReturnValue({ a: idB, b: idA });
    await renderWithRouter(<ScanDiffPage />);
    expect(lastDiffArgs()).toEqual([idA, idB, undefined]);
  });

  it("swaps baseline and current on request", async () => {
    await renderWithRouter(<ScanDiffPage />);
    await userEvent.click(screen.getByRole("button", { name: /swap/i }));
    expect(lastDiffArgs()).toEqual([idB, idA, undefined]);
    expect(screen.getByTestId("baseline")).toHaveTextContent("10.0.0.5");
    expect(screen.getByTestId("current")).toHaveTextContent("Monday sweep");
  });

  it("names each scan by name or target and time instead of its ID", async () => {
    await renderWithRouter(<ScanDiffPage />);
    const baseline = screen.getByTestId("baseline");
    expect(baseline).toHaveTextContent("Monday sweep");
    expect(baseline).toHaveTextContent("10.0.0.5");
    expect(baseline).toHaveTextContent(new Date(older.started_at).toLocaleString());
    expect(screen.queryByText(idA)).not.toBeInTheDocument();
  });

  it("waits for the scan timestamps before requesting the diff", async () => {
    vi.mocked(useScan).mockReturnValue({ data: undefined, isLoading: true } as ScanQuery);
    const { container } = await renderWithRouter(<ScanDiffPage />);
    expect(lastDiffArgs()).toEqual([undefined, undefined, undefined]);
    expect(container.querySelector(".animate-pulse")).not.toBeNull();
  });

  it("keeps the URL order and shows IDs when the scans cannot be loaded", async () => {
    mockUseSearch.mockReturnValue({ a: idB, b: idA });
    mockScans({});
    await renderWithRouter(<ScanDiffPage />);
    expect(lastDiffArgs()).toEqual([idB, idA, undefined]);
    expect(screen.getByText(idB)).toBeInTheDocument();
  });

  it("requests the selected host from the scan history link", async () => {
    mockUseSearch.mockReturnValue({ a: idA, b: idB, host_id: "selected-host" });
    await renderWithRouter(<ScanDiffPage />);
    expect(lastDiffArgs()).toEqual([idA, idB, "selected-host"]);
  });
});

describe("ScanDiffPage closed-only ports", () => {
  const port = (n: number, status: string, state: string, prev_state?: string) => ({
    port: n,
    protocol: "tcp",
    state,
    status: status as "new",
    prev_state,
  });

  beforeEach(() => {
    vi.clearAllMocks();
    setupDefaultMocks();
    mockUseSearch.mockReturnValue({ a: idA, b: idB });
  });

  function mockPorts(ports: ReturnType<typeof port>[], counts: Partial<ScanDiff>) {
    mockUseScanDiff.mockReturnValue({
      data: { ...mockDiff, ports, ...counts },
      isLoading: false,
      isError: false,
      error: null,
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
    } as any);
  }

  it("hides ports only ever seen closed and leaves them out of the counts", async () => {
    mockPorts(
      [
        port(443, "new", "open"),
        port(8080, "new", "closed"),
        port(8081, "closed", "closed", "closed"),
        port(8082, "unchanged", "closed"),
        port(22, "changed", "closed", "open"),
      ],
      { new_count: 2, closed_count: 1, changed_count: 1, unchanged_count: 1 },
    );
    await renderWithRouter(<ScanDiffPage />);

    expect(screen.getByText("443/tcp")).toBeInTheDocument();
    expect(screen.getByText("22/tcp")).toBeInTheDocument();
    expect(screen.queryByText("8080/tcp")).not.toBeInTheDocument();
    expect(screen.queryByText("8081/tcp")).not.toBeInTheDocument();
    expect(screen.queryByText("8082/tcp")).not.toBeInTheDocument();
    expect(screen.getByText("new").parentElement).toHaveTextContent("1 new");
    expect(screen.queryByText("closed", { selector: "span.rounded-full" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("checkbox", { name: "Show closed-only ports (3)" }));
    expect(screen.getByText("8080/tcp")).toBeInTheDocument();
    expect(screen.getByText("new").parentElement).toHaveTextContent("2 new");
  });

  it("says so when every port was only ever seen closed", async () => {
    mockPorts([port(8080, "new", "closed")], {
      new_count: 1,
      closed_count: 0,
      changed_count: 0,
      unchanged_count: 0,
    });
    await renderWithRouter(<ScanDiffPage />);
    expect(screen.getByText("Only closed ports were observed.")).toBeInTheDocument();
  });
});
