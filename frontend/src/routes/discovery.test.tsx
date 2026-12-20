import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ApiError } from "../api/errors";
import { DiscoveryPage } from "./discovery";
import { markSignedIn, resetAuthForTests } from "../lib/auth";

vi.mock("../api/hooks/use-discovery", () => ({
  useDiscoveryJobs: vi.fn(),
  useDiscoveryJob: vi.fn(),
  useStartDiscovery: vi.fn(),
  useStopDiscovery: vi.fn(),
  useDiscoveryDiff: vi.fn(),
  useDiscoveryCompare: vi.fn(),
}));

vi.mock("../api/hooks/use-devices", () => ({
  useAcceptSuggestion: vi.fn(() => ({ mutateAsync: vi.fn().mockResolvedValue(undefined), isPending: false })),
  useDismissSuggestion: vi.fn(() => ({ mutateAsync: vi.fn().mockResolvedValue(undefined), isPending: false })),
}));

vi.mock("@tanstack/react-router", () => ({
  useSearch: vi.fn().mockReturnValue({}),
  Link: ({ to, params, children }: { to: string; params: { id: string }; children: React.ReactNode }) => (
    <a href={to.replace("$id", params.id)}>{children}</a>
  ),
}));

const mockToastSuccess = vi.fn();
const mockToastError = vi.fn();
vi.mock("../components/toast-provider", () => ({
  useToast: () => ({
    toast: { success: mockToastSuccess, error: mockToastError },
  }),
}));

vi.mock("../components/create-discovery-modal", () => ({
  CreateDiscoveryModal: ({ onClose }: { onClose: () => void }) => (
    <div data-testid="create-discovery-modal">
      <button type="button" onClick={onClose}>
        Close Modal
      </button>
    </div>
  ),
}));

import { useSearch } from "@tanstack/react-router";
import {
  useDiscoveryJobs,
  useDiscoveryJob,
  useStartDiscovery,
  useStopDiscovery,
  useDiscoveryDiff,
  useDiscoveryCompare,
  type DeviceSuggestion,
  type DiscoveryDiff,
  type DiscoveryDiffHost,
} from "../api/hooks/use-discovery";

import {
  useAcceptSuggestion,
  useDismissSuggestion,
} from "../api/hooks/use-devices";

const mockUseAcceptSuggestion = vi.mocked(useAcceptSuggestion);
const mockUseDismissSuggestion = vi.mocked(useDismissSuggestion);

const mockUseDiscoveryJobs = vi.mocked(useDiscoveryJobs);
const mockUseDiscoveryJob = vi.mocked(useDiscoveryJob);
const mockUseSearch = vi.mocked(useSearch);
const mockUseStartDiscovery = vi.mocked(useStartDiscovery);
const mockUseStopDiscovery = vi.mocked(useStopDiscovery);
const mockUseDiscoveryDiff = vi.mocked(useDiscoveryDiff);
const mockUseDiscoveryCompare = vi.mocked(useDiscoveryCompare);

const mockJobs = [
  {
    id: "job-1",
    name: "Office LAN Discovery",
    networks: ["192.168.1.0/24"],
    method: "tcp" as const,
    status: "completed" as const,
    progress: 100,
    started_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
  },
  {
    id: "job-2",
    name: "DMZ Discovery",
    networks: ["10.0.0.0/8"],
    method: "icmp" as const,
    status: "pending" as const,
    progress: 0,
    started_at: undefined,
    created_at: new Date().toISOString(),
  },
  {
    id: "job-3",
    name: undefined,
    networks: ["172.16.0.0/12"],
    method: "arp" as const,
    status: "running" as const,
    progress: 50,
    started_at: new Date().toISOString(),
    created_at: new Date().toISOString(),
  },
];

const startMutateMock = vi.fn();
const stopMutateMock = vi.fn();

function makeUseDiscoveryJobsResult(overrides = {}) {
  return {
    data: {
      data: mockJobs,
      pagination: { page: 1, page_size: 20, total_items: 3, total_pages: 1 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useDiscoveryJobs>;
}

function makeStartMutationResult(overrides = {}) {
  return {
    mutate: startMutateMock,
    mutateAsync: vi.fn(),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useStartDiscovery>;
}

function makeStopMutationResult(overrides = {}) {
  return {
    mutate: stopMutateMock,
    mutateAsync: vi.fn(),
    isPending: false,
    ...overrides,
  } as unknown as ReturnType<typeof useStopDiscovery>;
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  startMutateMock.mockReset();
  stopMutateMock.mockReset();
  mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult());
  mockUseSearch.mockReturnValue({});
  mockUseDiscoveryJob.mockReturnValue({
    data: undefined,
    isLoading: false,
  } as unknown as ReturnType<typeof useDiscoveryJob>);
  mockUseStartDiscovery.mockReturnValue(makeStartMutationResult());
  mockUseStopDiscovery.mockReturnValue(makeStopMutationResult());
  mockUseDiscoveryDiff.mockReturnValue({
    data: undefined,
    isLoading: false,
    isError: false,
  } as unknown as ReturnType<typeof useDiscoveryDiff>);
  mockUseDiscoveryCompare.mockReturnValue({
    data: undefined,
    isLoading: false,
    error: null,
  } as unknown as ReturnType<typeof useDiscoveryCompare>);
  mockUseAcceptSuggestion.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useAcceptSuggestion>);
  mockUseDismissSuggestion.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue(undefined),
    isPending: false,
  } as unknown as ReturnType<typeof useDismissSuggestion>);
});

describe("DiscoveryPage", () => {
  // ── Toolbar ───────────────────────────────────────────────────

  it("renders the 'New discovery job' button", () => {
    render(<DiscoveryPage />);
    expect(
      screen.getByRole("button", { name: /new discovery job/i }),
    ).toBeInTheDocument();
  });

  // ── Loading state ─────────────────────────────────────────────

  it("renders skeleton rows when loading", () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<DiscoveryPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("does not show empty message while loading", () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({ isLoading: true, data: undefined }),
    );
    render(<DiscoveryPage />);
    expect(
      screen.queryByText(/no discovery jobs found/i),
    ).not.toBeInTheDocument();
  });

  // ── Empty state ───────────────────────────────────────────────

  it("shows 'No discovery jobs found.' when the list is empty", () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: [],
          pagination: {
            page: 1,
            page_size: 20,
            total_items: 0,
            total_pages: 1,
          },
        },
      }),
    );
    render(<DiscoveryPage />);
    expect(screen.getByText("No discovery jobs found.")).toBeInTheDocument();
  });

  // ── Column headers ────────────────────────────────────────────

  it("renders all expected column headers", () => {
    render(<DiscoveryPage />);
    const headers = [
      "Name",
      "Network",
      "Method",
      "Status",
      "Progress",
      "Started",
      "Created",
    ];
    for (const header of headers) {
      expect(
        screen.getByRole("columnheader", { name: header }),
      ).toBeInTheDocument();
    }
  });

  // ── Row data ──────────────────────────────────────────────────

  it("renders a row for each job", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // 1 header + 3 data rows
    expect(rows).toHaveLength(4);
  });

  it("renders job names", () => {
    render(<DiscoveryPage />);
    expect(screen.getByText("Office LAN Discovery")).toBeInTheDocument();
    expect(screen.getByText("DMZ Discovery")).toBeInTheDocument();
  });

  it("renders em-dash for missing job name", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-3 has no name (rows[3])
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[0]).toHaveTextContent("—");
  });

  it("renders CIDRs in the network column", () => {
    render(<DiscoveryPage />);
    expect(screen.getByText("192.168.1.0/24")).toBeInTheDocument();
    expect(screen.getByText("10.0.0.0/8")).toBeInTheDocument();
    expect(screen.getByText("172.16.0.0/12")).toBeInTheDocument();
  });

  it("renders CIDRs with monospace font", () => {
    render(<DiscoveryPage />);
    const cidrCell = screen.getByText("192.168.1.0/24");
    expect(cidrCell).toHaveClass("font-mono");
  });

  it("renders method labels as uppercase strings", () => {
    render(<DiscoveryPage />);
    expect(screen.getByText("TCP")).toBeInTheDocument();
    expect(screen.getByText("ICMP")).toBeInTheDocument();
    expect(screen.getByText("ARP")).toBeInTheDocument();
  });

  it("renders StatusBadge for each job", () => {
    render(<DiscoveryPage />);
    expect(screen.getByText("completed")).toBeInTheDocument();
    expect(screen.getByText("pending")).toBeInTheDocument();
    expect(screen.getByText("running")).toBeInTheDocument();
  });

  it("shows em-dash in Progress column for non-running jobs", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-1 is completed (rows[1]) — progress should show "—"
    const cells = within(rows[1]).getAllByRole("cell");
    expect(cells[4]).toHaveTextContent("—");
  });

  it("shows a progress bar in the Progress column for running jobs", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-3 is running (rows[3])
    const cells = within(rows[3]).getAllByRole("cell");
    // Should contain a div with rounded-full (progress bar) instead of "—"
    expect(cells[4].querySelector(".rounded-full")).toBeInTheDocument();
    expect(cells[4]).not.toHaveTextContent("—");
  });

  it("shows relative time for started_at when present", () => {
    render(<DiscoveryPage />);
    // job-1 and job-3 have started_at; expect at least one relative time
    const justNow = screen.getAllByText("just now");
    expect(justNow.length).toBeGreaterThanOrEqual(1);
  });

  it("shows em-dash for missing started_at", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-2 (pending) has no started_at — rows[2], Started column (index 5)
    const cells = within(rows[2]).getAllByRole("cell");
    expect(cells[5]).toHaveTextContent("—");
  });

  it("shows relative time for created_at when present", () => {
    render(<DiscoveryPage />);
    // All jobs have created_at
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    expect(cells[6]).not.toHaveTextContent("—");
  });

  // ── Inline actions ────────────────────────────────────────────

  it("shows a Start button for pending jobs", () => {
    render(<DiscoveryPage />);
    expect(screen.getByRole("button", { name: /start/i })).toBeInTheDocument();
  });

  it("shows a Stop button for running jobs", () => {
    render(<DiscoveryPage />);
    expect(screen.getByRole("button", { name: /stop/i })).toBeInTheDocument();
  });

  it("does not show Start or Stop button for completed jobs", () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-1 is completed (rows[1])
    expect(
      within(rows[1]).queryByRole("button", { name: /start/i }),
    ).not.toBeInTheDocument();
    expect(
      within(rows[1]).queryByRole("button", { name: /stop/i }),
    ).not.toBeInTheDocument();
  });

  it("clicking Start calls startDiscovery with the job id", async () => {
    render(<DiscoveryPage />);
    const startButton = screen.getByRole("button", { name: /start/i });
    await userEvent.click(startButton);
    expect(startMutateMock).toHaveBeenCalledWith("job-2", expect.anything());
  });

  it("clicking Stop calls stopDiscovery with the job id", async () => {
    render(<DiscoveryPage />);
    const stopButton = screen.getByRole("button", { name: /stop/i });
    await userEvent.click(stopButton);
    expect(stopMutateMock).toHaveBeenCalledWith("job-3", expect.anything());
  });

  it("shows the API's message when Start is refused", async () => {
    startMutateMock.mockImplementation(
      (_id: string, opts: { onError: (e: Error) => void }) =>
        opts.onError(
          new Error(
            "network 10.0.0.0/8 already has a discovery job running; wait for it to finish or stop it",
          ),
        ),
    );
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /start/i }));
    expect(mockToastError).toHaveBeenCalledWith(
      "network 10.0.0.0/8 already has a discovery job running; wait for it to finish or stop it",
    );
  });

  it("shows the API's message when Stop is refused", async () => {
    stopMutateMock.mockImplementation(
      (_id: string, opts: { onError: (e: Error) => void }) =>
        opts.onError(new Error("discovery job has already completed")),
    );
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /stop/i }));
    expect(mockToastError).toHaveBeenCalledWith(
      "discovery job has already completed",
    );
  });

  it("shows a failed job's last_error in its row and details", async () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: [
            {
              ...mockJobs[0],
              status: "failed",
              last_error: "stopped by user",
            },
          ],
          pagination: { page: 1, page_size: 20, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<DiscoveryPage />);
    expect(screen.getByText("stopped by user")).toBeInTheDocument();

    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "stopped by user",
    );
  });

  it("shows no error for a job without last_error", () => {
    render(<DiscoveryPage />);
    expect(screen.queryByText("stopped by user")).not.toBeInTheDocument();
  });

  // #1376: a run without raw sockets sent no ICMP or ARP.
  it("marks an unprivileged run in its row and details", async () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: [{ ...mockJobs[0], unprivileged: true }],
          pagination: { page: 1, page_size: 20, total_items: 1, total_pages: 1 },
        },
      }),
    );
    render(<DiscoveryPage />);
    expect(screen.getByText("TCP probes only")).toHaveAttribute(
      "title",
      expect.stringContaining("no ICMP or ARP"),
    );

    await userEvent.click(screen.getAllByRole("row")[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    expect(
      within(dialog).getByText(/collected no MAC addresses/),
    ).toBeInTheDocument();
  });

  it("does not mark a privileged run", () => {
    render(<DiscoveryPage />);
    expect(screen.queryByText("TCP probes only")).not.toBeInTheDocument();
  });

  it("clicking Start does not open the detail panel", async () => {
    render(<DiscoveryPage />);
    const startButton = screen.getByRole("button", { name: /start/i });
    await userEvent.click(startButton);
    expect(
      screen.queryByRole("dialog", { name: /discovery job details/i }),
    ).not.toBeInTheDocument();
  });

  // ── Detail panel ──────────────────────────────────────────────

  it("opens the detail panel when a row is clicked", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /discovery job details/i }),
    ).toBeInTheDocument();
  });

  it("shows the job name in the detail panel header", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    expect(
      within(dialog).getByText("Office LAN Discovery"),
    ).toBeInTheDocument();
  });

  it("shows the network CIDR in the detail panel header", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    // CIDR appears in the panel header
    expect(
      within(dialog).getAllByText("192.168.1.0/24").length,
    ).toBeGreaterThanOrEqual(1);
  });

  it("shows the status badge in the detail panel", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const badges = within(dialog).getAllByText("completed");
    expect(badges.length).toBeGreaterThanOrEqual(1);
  });

  it("shows the job ID in the detail panel", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    expect(within(dialog).getByText("job-1")).toBeInTheDocument();
  });

  it("shows 'Discovery #ID' as title when job name is missing", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-3 has no name
    await userEvent.click(rows[3]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    expect(within(dialog).getByText("Discovery #job-3")).toBeInTheDocument();
  });

  it("closes the detail panel when the close button is clicked", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /discovery job details/i }),
    ).toBeInTheDocument();

    const closeButton = screen.getByRole("button", { name: /close panel/i });
    await userEvent.click(closeButton);
    expect(
      screen.queryByRole("dialog", { name: /discovery job details/i }),
    ).not.toBeInTheDocument();
  });

  it("closes the detail panel when the backdrop is clicked", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    expect(
      screen.getByRole("dialog", { name: /discovery job details/i }),
    ).toBeInTheDocument();

    const backdrop = document.querySelector(".fixed.inset-0.bg-black\\/40");
    expect(backdrop).not.toBeNull();
    await userEvent.click(backdrop!);
    expect(
      screen.queryByRole("dialog", { name: /discovery job details/i }),
    ).not.toBeInTheDocument();
  });

  // ── Pagination ────────────────────────────────────────────────

  it("shows pagination when there are multiple pages", () => {
    mockUseDiscoveryJobs.mockReturnValue(
      makeUseDiscoveryJobsResult({
        data: {
          data: mockJobs,
          pagination: {
            page: 1,
            page_size: 20,
            total_items: 45,
            total_pages: 3,
          },
        },
      }),
    );
    render(<DiscoveryPage />);
    expect(
      screen.getByRole("button", { name: /previous page/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /next page/i }),
    ).toBeInTheDocument();
  });

  it("does not show pagination when there is only one page", () => {
    render(<DiscoveryPage />);
    expect(
      screen.queryByRole("button", { name: /previous page/i }),
    ).not.toBeInTheDocument();
  });

  // ── Changes tab ───────────────────────────────────────────────

  it("Changes tab is disabled for non-completed jobs", async () => {
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-2 is pending (rows[2])
    await userEvent.click(rows[2]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const changesTab = within(dialog).getByRole("button", { name: /changes/i });
    expect(changesTab).toBeDisabled();
  });

  it("Changes tab shows loading skeleton while diff loads", async () => {
    mockUseDiscoveryDiff.mockReturnValue({
      data: undefined,
      isLoading: true,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-1 is completed (rows[1])
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const changesTab = within(dialog).getByRole("button", { name: /changes/i });
    await userEvent.click(changesTab);
    const skeletons = dialog.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("Changes tab renders new/gone/changed/unchanged sections", async () => {
    mockUseDiscoveryDiff.mockReturnValue({
      data: {
        job_id: "job-1",
        new_hosts: [
          {
            id: "h1",
            ip_address: "10.0.1.50",
            hostname: "router-1",
            status: "up",
            vendor: "Cisco Systems",
            last_seen: new Date().toISOString(),
            first_seen: new Date().toISOString(),
          },
        ],
        gone_hosts: [
          {
            id: "h2",
            ip_address: "10.0.1.10",
            hostname: "old-box",
            status: "down",
            last_seen: new Date(Date.now() - 3 * 86_400_000).toISOString(),
            first_seen: new Date().toISOString(),
          },
        ],
        changed_hosts: [
          {
            id: "h3",
            ip_address: "10.0.1.20",
            hostname: "server-1",
            status: "up",
            previous_status: "down",
            last_seen: new Date(Date.now() - 3_600_000).toISOString(),
          } satisfies DiscoveryDiffHost,
        ],
        unchanged_count: 42,
      },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const changesTab = within(dialog).getByRole("button", { name: /changes/i });
    await userEvent.click(changesTab);
    expect(within(dialog).getByText(/new \(1\)/i)).toBeInTheDocument();
    expect(within(dialog).getByText(/gone \(1\)/i)).toBeInTheDocument();
    expect(within(dialog).getByText(/changed \(1\)/i)).toBeInTheDocument();
    expect(within(dialog).getByText("10.0.1.50")).toBeInTheDocument();
    expect(within(dialog).getByText("42 hosts without a recorded change")).toBeInTheDocument();
    expect(within(dialog).getByText(/older runs may have incomplete records/i)).toBeInTheDocument();
    // status change arrow
    expect(within(dialog).getByText(/down → up/i)).toBeInTheDocument();
  });

  it("Changes tab shows empty state when no changes", async () => {
    mockUseDiscoveryDiff.mockReturnValue({
      data: {
        job_id: "job-1",
        new_hosts: [],
        gone_hosts: [],
        changed_hosts: [],
        unchanged_count: 0,
      },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const changesTab = within(dialog).getByRole("button", { name: /changes/i });
    await userEvent.click(changesTab);
    expect(
      within(dialog).getByText(/no changes recorded for this run/i),
    ).toBeInTheDocument();
  });

  // ── Compare panel ─────────────────────────────────────────────

  it("renders Compare runs button", () => {
    render(<DiscoveryPage />);
    expect(
      screen.getByRole("button", { name: /compare runs/i }),
    ).toBeInTheDocument();
  });

  it("shows compare panel when Compare runs clicked", async () => {
    render(<DiscoveryPage />);
    const compareButton = screen.getByRole("button", { name: /compare runs/i });
    await userEvent.click(compareButton);
    expect(screen.getByText("Compare Discovery Runs")).toBeInTheDocument();
  });

  it("shows run selectors in compare panel", async () => {
    render(<DiscoveryPage />);
    const compareButton = screen.getByRole("button", { name: /compare runs/i });
    await userEvent.click(compareButton);
    expect(
      screen.getByRole("combobox", { name: /baseline run a/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("combobox", { name: /current run b/i }),
    ).toBeInTheDocument();
  });

  it("distinguishes unnamed runs with identical times in both selectors", async () => {
    const started_at = "2026-01-02T12:34:56Z";
    const jobs = ["aaaaaaaa-1", "bbbbbbbb-2"].map((id) => ({
      ...mockJobs[0], id, name: "", networks: ["192.0.2.0/24"], method: "tcp", started_at,
    }));
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: { data: jobs } }));
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /compare runs/i }));
    for (const name of [/baseline run a/i, /current run b/i]) {
      const selector = within(screen.getByRole("combobox", { name }));
      const option = selector.getByRole("option", { name: /aaaaaaaa/ });
      expect(option).toHaveTextContent("192.0.2.0/24");
      expect(option).toHaveTextContent("TCP");
      expect(option).toHaveTextContent(new Date(started_at).toLocaleString());
      expect(selector.getByRole("option", { name: /bbbbbbbb/ })).toHaveValue("bbbbbbbb-2");
    }
  });

  it("disables current-run options from another network than the baseline", async () => {
    const jobs = [
      { ...mockJobs[0], id: "lan-1", name: "LAN one", networks: ["10.1.0.0/24"], status: "completed" },
      { ...mockJobs[0], id: "lan-2", name: "LAN two", networks: ["10.1.0.0/24"], status: "completed" },
      { ...mockJobs[0], id: "dmz-1", name: "DMZ one", networks: ["10.2.0.0/24"], status: "completed" },
    ];
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: { data: jobs } }));
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /compare runs/i }));
    const b = within(screen.getByRole("combobox", { name: /current run b/i }));
    // Nothing is disabled before a baseline is chosen.
    expect(b.getByRole("option", { name: /DMZ one/ })).not.toBeDisabled();

    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: /baseline run a/i }),
      "lan-1",
    );
    const dmz = b.getByRole("option", { name: /DMZ one/ });
    expect(dmz).toBeDisabled();
    expect(dmz).toHaveAttribute("title", expect.stringMatching(/different network/i));
    expect(b.getByRole("option", { name: /LAN two/ })).not.toBeDisabled();
  });

  it("does not disable anything when the baseline has no recorded network", async () => {
    const jobs = [
      { ...mockJobs[0], id: "none-1", name: "No net", networks: [], status: "completed" },
      { ...mockJobs[0], id: "lan-1", name: "LAN one", networks: ["10.1.0.0/24"], status: "completed" },
    ];
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: { data: jobs } }));
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /compare runs/i }));
    await userEvent.selectOptions(
      screen.getByRole("combobox", { name: /baseline run a/i }),
      "none-1",
    );
    const b = within(screen.getByRole("combobox", { name: /current run b/i }));
    expect(b.getByRole("option", { name: /LAN one/ })).not.toBeDisabled();
  });

  it("clears the current run when a new baseline is on another network", async () => {
    const jobs = [
      { ...mockJobs[0], id: "lan-1", name: "LAN one", networks: ["10.1.0.0/24"], status: "completed" },
      { ...mockJobs[0], id: "dmz-1", name: "DMZ one", networks: ["10.2.0.0/24"], status: "completed" },
    ];
    mockUseDiscoveryJobs.mockReturnValue(makeUseDiscoveryJobsResult({ data: { data: jobs } }));
    render(<DiscoveryPage />);
    await userEvent.click(screen.getByRole("button", { name: /compare runs/i }));
    const a = screen.getByRole("combobox", { name: /baseline run a/i });
    const b = screen.getByRole("combobox", { name: /current run b/i });
    await userEvent.selectOptions(a, "lan-1");
    await userEvent.selectOptions(b, "lan-1");
    await userEvent.selectOptions(a, "dmz-1");
    expect(b).toHaveValue("");
  });

  it("hides compare panel when close button clicked", async () => {
    render(<DiscoveryPage />);
    const compareButton = screen.getByRole("button", { name: /compare runs/i });
    await userEvent.click(compareButton);
    expect(screen.getByText("Compare Discovery Runs")).toBeInTheDocument();

    const closeButton = screen.getByRole("button", {
      name: /close compare panel/i,
    });
    await userEvent.click(closeButton);
    expect(
      screen.queryByText("Compare Discovery Runs"),
    ).not.toBeInTheDocument();
  });

  // ── Create modal ──────────────────────────────────────────────

  it("opens the create modal when 'New discovery job' is clicked", async () => {
    render(<DiscoveryPage />);
    const button = screen.getByRole("button", { name: /new discovery job/i });
    await userEvent.click(button);
    expect(screen.getByTestId("create-discovery-modal")).toBeInTheDocument();
  });

  it("closes the create modal when the modal's onClose is called", async () => {
    render(<DiscoveryPage />);
    const button = screen.getByRole("button", { name: /new discovery job/i });
    await userEvent.click(button);
    expect(screen.getByTestId("create-discovery-modal")).toBeInTheDocument();

    const closeButton = screen.getByRole("button", { name: /close modal/i });
    await userEvent.click(closeButton);
    expect(
      screen.queryByTestId("create-discovery-modal"),
    ).not.toBeInTheDocument();
  });

  // ── Suggestion cards ──────────────────────────────────────────

  async function openChangesTabWithDiff(suggestions: DeviceSuggestion[] = []) {
    const diffData: DiscoveryDiff = {
      job_id: "job-1",
      new_hosts: [{
        id: "h1", ip_address: "192.168.1.20", hostname: "laserjet", status: "up",
        first_seen: "2026-08-02T10:00:00Z", last_seen: "2026-08-02T10:00:00Z",
      }],
      gone_hosts: [],
      changed_hosts: [{
        id: "h2", ip_address: "192.168.1.21", status: "up",
        first_seen: "2026-08-01T10:00:00Z", last_seen: "2026-08-02T10:00:00Z",
      }],
      unchanged_count: 5,
      suggestions,
    };
    mockUseDiscoveryDiff.mockReturnValue({
      data: diffData,
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    const rows = screen.getAllByRole("row");
    // job-1 is completed
    await userEvent.click(rows[1]);
    const dialog = screen.getByRole("dialog", {
      name: /discovery job details/i,
    });
    const changesTab = within(dialog).getByRole("button", { name: /changes/i });
    await userEvent.click(changesTab);
    return dialog;
  }

  it("does not render suggestion cards when suggestions array is empty", async () => {
    const dialog = await openChangesTabWithDiff([]);
    expect(
      within(dialog).queryByTestId("suggestions-section"),
    ).not.toBeInTheDocument();
  });

  it("renders suggestion cards for active (non-dismissed) suggestions", async () => {
    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 85,
        confidence_reason: "MAC address matches known device",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
      {
        id: "s2",
        host_id: "h2",
        device_id: "d2",
        device_name: "Reception tablet",
        confidence_score: 45,
        confidence_reason: "IP in known subnet",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    expect(within(dialog).getByTestId("suggestions-section")).toBeInTheDocument();
    const cards = within(dialog).getAllByTestId("suggestion-card");
    expect(cards).toHaveLength(2);
    expect(within(cards[0]).getByText("192.168.1.20")).toBeInTheDocument();
    expect(within(cards[0]).getByText("laserjet")).toBeInTheDocument();
    expect(within(cards[0]).getByText("Office printer")).toBeInTheDocument();
    expect(within(cards[1]).getByText("192.168.1.21")).toBeInTheDocument();
    expect(within(cards[1]).getByText("Reception tablet")).toBeInTheDocument();
    expect(within(cards[1]).queryByText("laserjet")).not.toBeInTheDocument();
    expect(within(dialog).getByText("MAC address matches known device")).toBeInTheDocument();
    expect(within(dialog).getByText("IP in known subnet")).toBeInTheDocument();
  });

  it("distinguishes equally named devices and links to each record", async () => {
    const ids = ["03b026b1-7e85-40ab-91ea-70e9d1853dd7", "ad3322de-ac03-425b-a06c-a4850f3b5046"];
    const dialog = await openChangesTabWithDiff(ids.map((id) => ({
      id: `s-${id}`, host_id: "h1", device_id: id, device_name: "Printer",
      confidence_score: 70, dismissed: false, created_at: new Date().toISOString(),
    })));
    const cards = within(dialog).getAllByTestId("suggestion-card");
    ids.forEach((id, i) => {
      expect(within(cards[i]).getByRole("link", { name: "Printer" })).toHaveAttribute("href", `/devices/${id}`);
      expect(within(cards[i]).getByText(id.slice(0, 8))).toBeInTheDocument();
    });
  });

  it("identifies both records by ID if names and host details are unavailable", async () => {
    const dialog = await openChangesTabWithDiff([{
      id: "s3", host_id: "h3", device_id: "d3", device_name: "",
      confidence_score: 60, dismissed: false, created_at: new Date().toISOString(),
    }]);
    const card = within(dialog).getByTestId("suggestion-card");
    expect(within(card).getByText("h3")).toBeInTheDocument();
    expect(within(card).getByText("d3")).toBeInTheDocument();
  });

  it("filters out dismissed suggestions", async () => {
    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 80,
        confidence_reason: "High confidence",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
      {
        id: "s2",
        host_id: "h2",
        device_id: "d2",
        device_name: "Reception tablet",
        confidence_score: 60,
        confidence_reason: "Should be hidden",
        dismissed: true,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    const cards = within(dialog).getAllByTestId("suggestion-card");
    expect(cards).toHaveLength(1);
    expect(within(dialog).queryByText("Should be hidden")).not.toBeInTheDocument();
  });

  it("shows confidence score badge on suggestion card", async () => {
    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 75,
        confidence_reason: "Good match",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    expect(within(dialog).getByText("75%")).toBeInTheDocument();
  });

  it("calls acceptSuggestion when Merge is clicked", async () => {
    const acceptMutateAsync = vi.fn().mockResolvedValue(undefined);
    mockUseAcceptSuggestion.mockReturnValue({
      mutateAsync: acceptMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useAcceptSuggestion>);

    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 80,
        confidence_reason: "Good",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    const card = within(dialog).getByTestId("suggestion-card");
    await userEvent.click(within(card).getByRole("button", { name: /merge/i }));
    expect(acceptMutateAsync).toHaveBeenCalledWith("s1");
  });

  it("calls dismissSuggestion when Keep separate is clicked", async () => {
    const dismissMutateAsync = vi.fn().mockResolvedValue(undefined);
    mockUseDismissSuggestion.mockReturnValue({
      mutateAsync: dismissMutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useDismissSuggestion>);

    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 80,
        confidence_reason: "Good",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    const card = within(dialog).getByTestId("suggestion-card");
    await userEvent.click(within(card).getByRole("button", { name: /keep separate/i }));
    expect(dismissMutateAsync).toHaveBeenCalledWith("s1");
  });

  it.each([
    [404, "Keep separate", "This suggestion has changed or was already reviewed."],
    [409, "Keep separate", "The host link or review decision has changed. Check the latest details."],
    [409, "Merge", "The host link or review decision has changed. Check the latest details."],
  ] as const)("explains a stale review (%s, %s)", async (status, action, message) => {
    const mutation = {
      mutateAsync: vi.fn().mockRejectedValue(new ApiError(status, {})),
      isPending: false,
    };
    mockUseAcceptSuggestion.mockReturnValue(mutation as unknown as ReturnType<typeof useAcceptSuggestion>);
    mockUseDismissSuggestion.mockReturnValue(mutation as unknown as ReturnType<typeof useDismissSuggestion>);
    const dialog = await openChangesTabWithDiff([{
      id: "s1", host_id: "h1", device_id: "d1", device_name: "Office printer",
      confidence_score: 80, dismissed: false, created_at: new Date().toISOString(),
    }]);
    await userEvent.click(within(dialog).getByRole("button", { name: action }));
    expect(mockToastError).toHaveBeenCalledWith(message);
  });

  it("shows error toast when accept fails", async () => {
    mockUseAcceptSuggestion.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue(new Error("Server error")),
      isPending: false,
    } as unknown as ReturnType<typeof useAcceptSuggestion>);

    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 80,
        confidence_reason: "Good",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    const card = within(dialog).getByTestId("suggestion-card");
    await userEvent.click(within(card).getByRole("button", { name: /merge/i }));
    expect(mockToastError).toHaveBeenCalledWith("Failed to merge the host with the device.");
  });

  it("shows error toast when dismiss fails", async () => {
    mockUseDismissSuggestion.mockReturnValue({
      mutateAsync: vi.fn().mockRejectedValue(new Error("Server error")),
      isPending: false,
    } as unknown as ReturnType<typeof useDismissSuggestion>);

    const suggestions = [
      {
        id: "s1",
        host_id: "h1",
        device_id: "d1",
        device_name: "Office printer",
        confidence_score: 80,
        confidence_reason: "Good",
        dismissed: false,
        created_at: new Date().toISOString(),
      },
    ];
    const dialog = await openChangesTabWithDiff(suggestions);
    const card = within(dialog).getByTestId("suggestion-card");
    await userEvent.click(within(card).getByRole("button", { name: /keep separate/i }));
    expect(mockToastError).toHaveBeenCalledWith("Failed to keep the host separate.");
  });
});

// ── ?job= deep link ───────────────────────────────────────────────────────────

describe("DiscoveryPage — ?job= deep link", () => {
  it("opens the details of a job on the loaded page without fetching it", () => {
    const id = mockJobs[0].id as string;
    mockUseSearch.mockReturnValue({ job: id });
    render(<DiscoveryPage />);
    expect(
      screen.getByRole("dialog", { name: "Discovery job details" }),
    ).toBeInTheDocument();
    expect(mockUseDiscoveryJob).toHaveBeenLastCalledWith("");
  });

  it("fetches and opens a job that is not on the loaded page", () => {
    const older = { ...mockJobs[0], id: "older-job", name: "Old sweep" };
    mockUseSearch.mockReturnValue({ job: "older-job" });
    mockUseDiscoveryJob.mockReturnValue({
      data: older,
      isLoading: false,
    } as unknown as ReturnType<typeof useDiscoveryJob>);
    render(<DiscoveryPage />);
    expect(mockUseDiscoveryJob).toHaveBeenLastCalledWith("older-job");
    const panel = screen.getByRole("dialog", { name: "Discovery job details" });
    expect(within(panel).getByText("Old sweep")).toBeInTheDocument();
  });

  it("opens a completed job on the Changes tab when ?tab=changes", () => {
    mockUseSearch.mockReturnValue({ job: "job-1", tab: "changes" });
    mockUseDiscoveryDiff.mockReturnValue({
      data: { job_id: "job-1", new_hosts: [], gone_hosts: [], changed_hosts: [],
        unchanged_count: 5 },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    const panel = screen.getByRole("dialog", { name: "Discovery job details" });
    expect(within(panel).getByText("5 hosts without a recorded change")).toBeInTheDocument();
  });

  it("opens a job that has not completed on the Overview tab", () => {
    mockUseSearch.mockReturnValue({ job: "job-2", tab: "changes" });
    render(<DiscoveryPage />);
    const panel = screen.getByRole("dialog", { name: "Discovery job details" });
    expect(within(panel).queryByText(/hosts without a recorded change/)).not.toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Changes" })).toBeDisabled();
  });

  it("shows no details while the linked job has not loaded", () => {
    mockUseSearch.mockReturnValue({ job: "older-job" });
    render(<DiscoveryPage />);
    expect(
      screen.queryByRole("dialog", { name: "Discovery job details" }),
    ).not.toBeInTheDocument();
  });
});

// ── Role-aware write controls ─────────────────────────────────────────────────

describe("DiscoveryPage — role-aware write controls", () => {
  function signInAs(role: "admin" | "operator" | "readonly") {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
  }

  function openChangesWithSuggestion() {
    mockUseSearch.mockReturnValue({ job: "job-1", tab: "changes" });
    mockUseDiscoveryDiff.mockReturnValue({
      data: {
        job_id: "job-1",
        new_hosts: [],
        gone_hosts: [],
        changed_hosts: [],
        unchanged_count: 5,
        suggestions: [
          {
            id: "s1",
            host_id: "h1",
            device_id: "d1",
            device_name: "Office printer",
            confidence_score: 80,
            confidence_reason: "Same MAC",
            dismissed: false,
            created_at: new Date().toISOString(),
          },
        ],
      },
      isLoading: false,
      isError: false,
    } as unknown as ReturnType<typeof useDiscoveryDiff>);
    render(<DiscoveryPage />);
    return within(screen.getByTestId("suggestion-card"));
  }

  it("lets an admin decide device suggestions", () => {
    signInAs("admin");
    const card = openChangesWithSuggestion();
    expect(card.getByRole("button", { name: "Merge" })).toBeEnabled();
    expect(card.getByRole("button", { name: "Keep separate" })).toBeEnabled();
    expect(screen.getByText(/Merge links the host to the device/)).toHaveTextContent(
      "Keep separate leaves the host unlinked and hides this match until the reason for it changes.",
    );
  });

  it("shows a reader no write controls", () => {
    signInAs("readonly");
    const card = openChangesWithSuggestion();
    expect(card.getByText("Same MAC")).toBeInTheDocument();
    expect(card.getByRole("link", { name: "Office printer" })).toBeInTheDocument();
    expect(screen.queryByText(/Merge links the host to the device/)).not.toBeInTheDocument();
    expect(card.queryByRole("button", { name: "Merge" })).not.toBeInTheDocument();
    expect(card.queryByRole("button", { name: "Keep separate" })).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /new discovery job/i }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /start/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /stop/i })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /compare runs/i })).toBeInTheDocument();
  });

  it("lets an operator run discovery jobs but not decide device suggestions", () => {
    signInAs("operator");
    const card = openChangesWithSuggestion();
    expect(card.getByRole("link", { name: "Office printer" })).toBeInTheDocument();
    expect(screen.queryByText(/Merge links the host to the device/)).not.toBeInTheDocument();
    expect(card.queryByRole("button", { name: "Merge" })).not.toBeInTheDocument();
    expect(card.queryByRole("button", { name: "Keep separate" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /new discovery job/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /start/i })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /stop/i })).toBeInTheDocument();
  });
});
