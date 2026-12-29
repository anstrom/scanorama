import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { SchedulesSection as SchedulesPage } from "./networks/schedules-section";
import { formatAbsoluteTime } from "../lib/utils";
import { markSignedIn, resetAuthForTests } from "../lib/auth";
import { refetchable } from "../test/utils";

// ── Mock hooks ────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-schedules", () => ({
  useSchedules: vi.fn(),
  useEnableSchedule: vi.fn(),
  useDisableSchedule: vi.fn(),
  useDeleteSchedule: vi.fn(),
  useUpdateSchedule: vi.fn(),
  useRunSchedule: vi.fn(),
}));

const toastSuccess = vi.fn();
const toastError = vi.fn();
vi.mock("../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: toastSuccess, error: toastError } }),
}));

vi.mock("../components/create-schedule-modal", () => ({
  CreateScheduleModal: ({
    onClose,
  }: {
    onClose: () => void;
    onCreated?: () => void;
  }) => (
    <div role="dialog" aria-label="Create Schedule">
      <button type="button" onClick={onClose}>
        Close modal
      </button>
    </div>
  ),
  ScheduleFormModal: ({ onClose }: { onClose: () => void; mode?: string }) => (
    <div role="dialog" aria-label="Schedule Form">
      <button type="button" onClick={onClose}>
        Close modal
      </button>
    </div>
  ),
}));

vi.mock("../components/column-toggle", () => ({
  ColumnToggle: ({
    columns,
    onToggle,
  }: {
    columns: Array<{ key: string; label: string; alwaysVisible?: boolean }>;
    onToggle: (key: string) => void;
  }) => (
    <div aria-label="column-toggle">
      {columns
        .filter((c) => !c.alwaysVisible)
        .map((c) => (
          <button key={c.key} type="button" onClick={() => onToggle(c.key)}>
            Toggle {c.label}
          </button>
        ))}
    </div>
  ),
}));

import {
  useSchedules,
  useEnableSchedule,
  useDisableSchedule,
  useDeleteSchedule,
  useUpdateSchedule,
  useRunSchedule,
} from "../api/hooks/use-schedules";

const mockUseSchedules = vi.mocked(useSchedules);
const mockUseEnableSchedule = vi.mocked(useEnableSchedule);
const mockUseDisableSchedule = vi.mocked(useDisableSchedule);
const mockUseDeleteSchedule = vi.mocked(useDeleteSchedule);
const mockUseUpdateSchedule = vi.mocked(useUpdateSchedule);
const mockUseRunSchedule = vi.mocked(useRunSchedule);
const mockRunAsync = vi.fn();

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockSchedules = [
  {
    id: "sched-1",
    name: "Daily Scan",
    cron_expr: "0 2 * * *",
    enabled: true,
    network_name: "Office LAN",
    next_run: new Date(Date.now() + 3_600_000).toISOString(),
    last_run: new Date(Date.now() - 3_600_000).toISOString(),
    created_at: "2024-01-01T00:00:00Z",
    updated_at: "2024-06-01T00:00:00Z",
    profile_id: "profile-1",
    type: "scan",
    discover_first: true,
  },
  {
    id: "sched-2",
    name: "Weekly Recon",
    cron_expr: "0 0 * * 1",
    enabled: false,
    network_name: "DMZ Network",
    next_run: undefined,
    last_run: undefined,
    created_at: "2024-02-01T00:00:00Z",
    updated_at: "2024-06-02T00:00:00Z",
    profile_id: undefined,
  },
  {
    id: "sched-3",
    name: "Hourly Check",
    cron_expr: "0 * * * *",
    enabled: true,
    network_name: undefined,
    next_run: undefined,
    last_run: undefined,
    created_at: "2024-03-01T00:00:00Z",
    updated_at: undefined,
    profile_id: undefined,
  },
];

const mockPagination = {
  page: 1,
  page_size: 25,
  total_items: 3,
  total_pages: 1,
};

const idleMutation = {
  mutateAsync: vi.fn(),
  mutate: vi.fn(),
  isPending: false,
  isSuccess: false,
  isError: false,
};

function makeUseSchedulesResult(overrides = {}) {
  return {
    data: {
      data: mockSchedules,
      pagination: mockPagination,
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useSchedules>;
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  mockUseSchedules.mockReturnValue(makeUseSchedulesResult());
  mockUseEnableSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useEnableSchedule>,
  );
  mockUseDisableSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDisableSchedule>,
  );
  mockUseDeleteSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDeleteSchedule>,
  );
  mockUseUpdateSchedule.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useUpdateSchedule>,
  );
  mockRunAsync.mockResolvedValue({ status: "started" });
  mockUseRunSchedule.mockReturnValue({
    ...idleMutation,
    mutateAsync: mockRunAsync,
  } as unknown as ReturnType<typeof useRunSchedule>);
});

// ── Toolbar ───────────────────────────────────────────────────────────────────

describe("SchedulesPage — toolbar", () => {
  it("renders status filter select", () => {
    render(<SchedulesPage />);
    expect(
      screen.getByRole("combobox", { name: /filter by status/i }),
    ).toBeInTheDocument();
  });

  it("status filter has All, Enabled, Disabled options", () => {
    render(<SchedulesPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    expect(within(select).getByText("All")).toBeInTheDocument();
    expect(within(select).getByText("Enabled")).toBeInTheDocument();
    expect(within(select).getByText("Disabled")).toBeInTheDocument();
  });

  it("renders Create schedule button", () => {
    render(<SchedulesPage />);
    expect(
      screen.getByRole("button", { name: /create schedule/i }),
    ).toBeInTheDocument();
  });
});

// ── Loading ───────────────────────────────────────────────────────────────────

describe("SchedulesPage — loading", () => {
  it("renders skeleton rows when loading", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<SchedulesPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThan(0);
  });

  it("does not show 'No schedules found.' while loading", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({ isLoading: true, data: undefined }),
    );
    render(<SchedulesPage />);
    expect(screen.queryByText("No schedules found.")).not.toBeInTheDocument();
  });
});

// ── Empty state ───────────────────────────────────────────────────────────────

describe("SchedulesPage — empty state", () => {
  it("shows 'No schedules found.' when the list is empty", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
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
    render(<SchedulesPage />);
    expect(screen.getByText("No schedules found.")).toBeInTheDocument();
  });
});

// ── Table structure ───────────────────────────────────────────────────────────

describe("SchedulesPage — table structure", () => {
  it("renders the schedules table", () => {
    render(<SchedulesPage />);
    expect(screen.getByRole("table")).toBeInTheDocument();
  });

  it("keeps the hidden Actions label inside the table's scroll wrapper", () => {
    render(<SchedulesPage />);
    expect(screen.getByText("Actions").closest(".overflow-x-auto")).toHaveClass("relative");
  });

  it("renders all column headers", () => {
    render(<SchedulesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Name" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Cron" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Next Run" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Last Run" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Status" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Network" }),
    ).toBeInTheDocument();
  });

  it("renders one data row per schedule", () => {
    render(<SchedulesPage />);
    const rows = screen.getAllByRole("row");
    // 1 header + 3 data rows
    expect(rows.length).toBe(4);
  });
});

// ── Row data ──────────────────────────────────────────────────────────────────

describe("SchedulesPage — row data", () => {
  it("renders schedule names", () => {
    render(<SchedulesPage />);
    expect(screen.getByText("Daily Scan")).toBeInTheDocument();
    expect(screen.getByText("Weekly Recon")).toBeInTheDocument();
    expect(screen.getByText("Hourly Check")).toBeInTheDocument();
  });

  it("renders describeCron output for cron expressions", () => {
    render(<SchedulesPage />);
    // "0 2 * * *" => "Every day at 02:00"
    expect(screen.getByText("Every day at 02:00")).toBeInTheDocument();
    // "0 0 * * 1" => "Every Monday at 00:00"
    expect(screen.getByText("Every Monday at 00:00")).toBeInTheDocument();
  });

  it("renders 'enabled' badge for enabled schedules", () => {
    render(<SchedulesPage />);
    const badges = screen.getAllByText("enabled");
    expect(badges.length).toBeGreaterThan(0);
  });

  it("renders 'disabled' badge for disabled schedules", () => {
    render(<SchedulesPage />);
    expect(screen.getByText("disabled")).toBeInTheDocument();
  });

  it("shows network_name for schedules with a linked network", () => {
    render(<SchedulesPage />);
    expect(screen.getByText("Office LAN")).toBeInTheDocument();
    expect(screen.getByText("DMZ Network")).toBeInTheDocument();
  });

  it("shows em-dash for schedules with no network_name", () => {
    render(<SchedulesPage />);
    // "Hourly Check" has no network_name — should show em-dash in Network column
    const rows = screen.getAllByRole("row");
    const hourlyRow = rows.find((r) => within(r).queryByText("Hourly Check"));
    expect(hourlyRow).toBeTruthy();
    // The network cell should contain an em-dash
    const cells = within(hourlyRow!).getAllByRole("cell");
    // Network is the last column (index 5)
    expect(cells[5].textContent).toBe("—");
  });

  it("shows a future next_run as 'in …' with the exact time as title", () => {
    render(<SchedulesPage />);
    const rows = screen.getAllByRole("row");
    const row = rows.find((r) => within(r).queryByText(/^in (59m|1h)$/));
    expect(row).toBeTruthy();
    const cell = within(row!).getByText(/^in (59m|1h)$/).closest("td");
    expect(cell?.getAttribute("title")).toContain(
      formatAbsoluteTime(mockSchedules[0].next_run as string).split(",")[0],
    );
    expect(cell?.getAttribute("title")).toMatch(/^Scheduler time: /);
  });

  it("shows em-dash for missing next_run and last_run", () => {
    render(<SchedulesPage />);
    const rows = screen.getAllByRole("row");
    const weeklyRow = rows.find((r) => within(r).queryByText("Weekly Recon"));
    expect(weeklyRow).toBeTruthy();
    const cells = within(weeklyRow!).getAllByRole("cell");
    // Next Run is index 2, Last Run is index 3
    expect(cells[2].textContent).toBe("—");
    expect(cells[3].textContent).toBe("—");
  });
});

// ── Filter ────────────────────────────────────────────────────────────────────

describe("SchedulesPage — pagination", () => {
  it("requests the new size from page one and keeps the selector on a single page", async () => {
    mockUseSchedules.mockImplementation((params) => makeUseSchedulesResult({
      data: {
        data: mockSchedules,
        pagination: { total_items: 40, total_pages: params?.page_size === 25 ? 2 : 1 },
      },
    }));
    render(<SchedulesPage />);
    await userEvent.click(screen.getByLabelText("Next page"));
    expect(mockUseSchedules.mock.lastCall?.[0]).toMatchObject({ page: 2, page_size: 25 });
    await userEvent.selectOptions(screen.getByLabelText("Rows per page"), "100");
    expect(mockUseSchedules.mock.lastCall?.[0]).toMatchObject({ page: 1, page_size: 100 });
    expect(screen.getByLabelText("Rows per page")).toHaveValue("100");
  });

  it("falls back to the last page when the open page is gone", async () => {
    let totalPages = 2;
    mockUseSchedules.mockImplementation((params) => {
      const page = params?.page ?? 1;
      return makeUseSchedulesResult({
        data: {
          data: page <= totalPages ? mockSchedules : [],
          pagination: { page, page_size: 25, total_items: totalPages * 25, total_pages: totalPages },
        },
      });
    });
    const { rerender } = render(<SchedulesPage />);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();

    // The only row of page 2 was deleted.
    totalPages = 1;
    rerender(<SchedulesPage />);
    expect(mockUseSchedules.mock.lastCall?.[0]).toMatchObject({ page: 1 });
    expect(screen.getByText(mockSchedules[0].name)).toBeInTheDocument();
  });
});

describe("SchedulesPage — filter", () => {
  it("selecting 'enabled' passes enabled: true to useSchedules", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await user.selectOptions(select, "enabled");
    const lastCall = mockUseSchedules.mock.lastCall?.[0];
    expect(lastCall).toMatchObject({ enabled: true });
  });

  it("selecting 'disabled' passes enabled: false to useSchedules", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    await user.selectOptions(select, "disabled");
    const lastCall = mockUseSchedules.mock.lastCall?.[0];
    expect(lastCall).toMatchObject({ enabled: false });
  });

  it("selecting 'all' does not include enabled in params", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);
    const select = screen.getByRole("combobox", { name: /filter by status/i });
    // Switch to enabled then back to all
    await user.selectOptions(select, "enabled");
    await user.selectOptions(select, "all");
    const lastCall = mockUseSchedules.mock.lastCall?.[0];
    expect(lastCall).not.toHaveProperty("enabled");
  });
});

// ── Detail panel ──────────────────────────────────────────────────────────────

describe("SchedulesPage — scheduler time", () => {
  function withTimezone(timezone: string) {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: mockSchedules.map((s) => ({ ...s, timezone })),
          pagination: mockPagination,
        },
      }),
    );
  }

  it("shows scheduler time and your time in the detail panel", async () => {
    withTimezone("Pacific/Kiritimati");
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(panel).toHaveTextContent(/Scheduler time: .*GMT\+14/);
    expect(panel).toHaveTextContent("Your time:");
  });

  it.each(["CEST", "posix/Europe/Oslo", "Not/AZone"])(
    "falls back to UTC instead of crashing for the zone %s",
    async (zone) => {
      withTimezone(zone);
      render(<SchedulesPage />);
      const row = screen.getByText("Daily Scan").closest("tr")!;
      expect(row.querySelector('td[title^="Scheduler time"]')?.getAttribute("title")).toMatch(/UTC/);
      await userEvent.click(row);
      const panel = screen.getByRole("dialog", { name: /schedule details/i });
      expect(panel).toHaveTextContent(/Scheduler time: .*UTC/);
    },
  );
});

describe("SchedulesPage — detail panel", () => {
  it("opens the detail panel when a row is clicked", async () => {
    render(<SchedulesPage />);
    const row = screen.getByText("Daily Scan").closest("tr")!;
    await userEvent.click(row);
    expect(
      screen.getByRole("dialog", { name: /schedule details/i }),
    ).toBeInTheDocument();
  });

  it("shows the next run relative and absolute in the detail panel", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    const next = mockSchedules[0].next_run as string;
    expect(panel).toHaveTextContent(/in (59m|1h)/);
    expect(panel).toHaveTextContent(formatAbsoluteTime(next));
  });

  it("shows the schedule name in the detail panel", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(within(panel).getByText("Daily Scan")).toBeInTheDocument();
  });

  it("shows the close button in the detail panel", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(
      within(panel).getByRole("button", { name: /close panel/i }),
    ).toBeInTheDocument();
  });

  it("closes the detail panel when the close button is clicked", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    await userEvent.click(
      within(panel).getByRole("button", { name: /close panel/i }),
    );
    expect(
      screen.queryByRole("dialog", { name: /schedule details/i }),
    ).not.toBeInTheDocument();
  });

  it("shows Disable button for enabled schedule", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(
      within(panel).getByRole("button", { name: /^disable$/i }),
    ).toBeInTheDocument();
  });

  it("shows Enable button for disabled schedule", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Weekly Recon").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(
      within(panel).getByRole("button", { name: /^enable$/i }),
    ).toBeInTheDocument();
  });

  it("shows Delete button in the detail panel", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    expect(
      within(panel).getByRole("button", { name: /^delete$/i }),
    ).toBeInTheDocument();
  });

  it("shows delete confirm prompt after clicking Delete", async () => {
    render(<SchedulesPage />);
    await userEvent.click(screen.getByText("Daily Scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /schedule details/i });
    const deleteBtn = within(panel).getByRole("button", { name: /^delete$/i });
    await userEvent.click(deleteBtn);
    expect(within(panel).getByText(/confirm delete/i)).toBeInTheDocument();
  });
});

// ── Add modal ─────────────────────────────────────────────────────────────────

describe("SchedulesPage — add modal", () => {
  it("opens ScheduleFormModal when Create schedule is clicked", async () => {
    render(<SchedulesPage />);
    await userEvent.click(
      screen.getByRole("button", { name: /create schedule/i }),
    );
    expect(
      screen.getByRole("dialog", { name: /schedule form/i }),
    ).toBeInTheDocument();
  });

  it("closes ScheduleFormModal when its close button is clicked", async () => {
    render(<SchedulesPage />);
    await userEvent.click(
      screen.getByRole("button", { name: /create schedule/i }),
    );
    const modal = screen.getByRole("dialog", { name: /schedule form/i });
    await userEvent.click(
      within(modal).getByRole("button", { name: /close modal/i }),
    );
    expect(
      screen.queryByRole("dialog", { name: /schedule form/i }),
    ).not.toBeInTheDocument();
  });
});

// ── Column visibility ─────────────────────────────────────────────────────────

describe("SchedulesPage — column visibility", () => {
  it("renders optional columns visible by default", () => {
    render(<SchedulesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Next Run" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Last Run" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Network" }),
    ).toBeInTheDocument();
  });

  it("hides the Next Run column when its toggle is clicked", async () => {
    render(<SchedulesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Next Run" }),
    ).toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "Toggle Next Run" }),
    );
    expect(
      screen.queryByRole("columnheader", { name: "Next Run" }),
    ).not.toBeInTheDocument();
  });
});

// ── Settings ──────────────────────────────────────────────────────────────────

describe("SchedulesPage — settings", () => {
  it("shows what a scan schedule's run does in the detail panel", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);
    await user.click(screen.getByText("Daily Scan"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });

    expect(within(panel).getByText("Settings")).toBeInTheDocument();
    expect(within(panel).getByText("profile-1")).toBeInTheDocument();
    expect(within(panel).getByText("Discover first").nextSibling).toHaveTextContent("Yes");
  });
});

describe("SchedulesPage — smart scan rows", () => {
  it("shows a smart scan's CIDR, or All networks, in the Network column", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            { id: "s1", name: "Gaps", cron_expr: "0 4 * * *", enabled: true, type: "smart_scan", network_cidr: "10.0.0.0/23" },
            { id: "s2", name: "Everything", cron_expr: "0 5 * * *", enabled: true, type: "smart_scan" },
          ],
          pagination: mockPagination,
        },
      }),
    );
    render(<SchedulesPage />);
    expect(screen.getByText("10.0.0.0/23")).toBeInTheDocument();
    expect(screen.getByText("All networks")).toBeInTheDocument();
  });
});

// ── Run metrics ───────────────────────────────────────────────────────────────

describe("SchedulesPage — run metrics", () => {
  const withRuns = [
    {
      id: "ok",
      name: "Healthy",
      cron_expr: "0 2 * * *",
      enabled: true,
      run_count: 12,
      success_count: 12,
      error_count: 0,
      last_duration: 4_200_000_000, // 4.2 s in nanoseconds
    },
    {
      id: "bad",
      name: "Flaky",
      cron_expr: "0 3 * * *",
      enabled: true,
      run_count: 5,
      success_count: 3,
      error_count: 2,
      last_duration: 850_000_000, // 850 ms
      last_error: "nmap exited with status 1",
    },
    {
      id: "new",
      name: "Fresh",
      cron_expr: "0 4 * * *",
      enabled: true,
    },
  ];

  function renderWithRuns() {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({ data: { data: withRuns, pagination: mockPagination } }),
    );
    return render(<SchedulesPage />);
  }

  function rowOf(name: string) {
    return within(screen.getByText(name).closest("tr")!);
  }

  it("renders Runs and Last Duration column headers", () => {
    renderWithRuns();
    expect(screen.getByRole("columnheader", { name: "Runs" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Last Duration" })).toBeInTheDocument();
  });

  it("shows the run count and converts last_duration from nanoseconds", () => {
    renderWithRuns();
    const row = rowOf("Healthy");
    expect(row.getByText("12 runs")).toBeInTheDocument();
    expect(row.getByText("4.2 s")).toBeInTheDocument();
    expect(row.queryByText(/failed/)).not.toBeInTheDocument();
    expect(row.queryByLabelText(/last run failed/i)).not.toBeInTheDocument();
    expect(rowOf("Flaky").getByText("850 ms")).toBeInTheDocument();
  });

  it("flags failed runs and puts the last error in tooltip and accessible label", () => {
    renderWithRuns();
    const row = rowOf("Flaky");
    expect(row.getByText("5 runs")).toBeInTheDocument();
    expect(row.getByText(/2 failed/)).toHaveClass("text-danger");
    const icon = row.getByLabelText("Last run failed: nmap exited with status 1");
    expect(icon.closest("span[title]")).toHaveAttribute(
      "title",
      "Last error: nmap exited with status 1",
    );
  });

  it("shows 'No recorded runs' for migrated schedules with last_run and zero counts", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            {
              id: "migrated",
              name: "Legacy Job",
              cron_expr: "0 1 * * *",
              enabled: true,
              last_run: "2026-01-01T00:00:00Z",
              run_count: 0,
              success_count: 0,
              error_count: 0,
            },
          ],
          pagination: mockPagination,
        },
      }),
    );
    render(<SchedulesPage />);
    const row = rowOf("Legacy Job");
    expect(row.getByText("No recorded runs")).toBeInTheDocument();
    expect(row.queryByText("Never run")).not.toBeInTheDocument();
  });

  it("handles singular run, zero duration, skipped runs, and recovered schedules", () => {
    mockUseSchedules.mockReturnValue(
      makeUseSchedulesResult({
        data: {
          data: [
            {
              id: "single",
              name: "Single Run",
              cron_expr: "0 1 * * *",
              enabled: true,
              run_count: 1,
              success_count: 1,
              error_count: 0,
              last_duration: 0,
            },
            {
              id: "recovered",
              name: "Recovered Job",
              cron_expr: "0 2 * * *",
              enabled: true,
              run_count: 5,
              success_count: 2,
              error_count: 2,
              last_duration: 1_500_000_000,
            },
          ],
          pagination: mockPagination,
        },
      }),
    );
    render(<SchedulesPage />);
    const singleRow = rowOf("Single Run");
    expect(singleRow.getByText("1 run")).toBeInTheDocument();
    expect(singleRow.getByText("0 ms")).toBeInTheDocument();

    const recoveredRow = rowOf("Recovered Job");
    expect(recoveredRow.getByText("5 runs")).toBeInTheDocument();
    expect(recoveredRow.getByText(/2 failed/)).toBeInTheDocument();
    expect(recoveredRow.getByText(", 2 succeeded, 1 skipped")).toHaveClass("sr-only");
    expect(recoveredRow.queryByLabelText(/last run failed/i)).not.toBeInTheDocument();
  });

  it("opens the detail panel via keyboard on the schedule name button", async () => {
    const user = userEvent.setup();
    renderWithRuns();
    const btn = screen.getByRole("button", { name: /^Flaky/ });
    btn.focus();
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog", { name: "Schedule details" })).toBeInTheDocument();
  });

  it("shows 'Never run' and a dash for a schedule without runs", () => {
    renderWithRuns();
    const row = rowOf("Fresh");
    expect(row.getByText("Never run")).toBeInTheDocument();
    const headers = screen.getAllByRole("columnheader").map((h) => h.textContent);
    const cell = screen.getByText("Fresh").closest("tr")!.querySelectorAll("td")[
      headers.indexOf("Last Duration")
    ];
    expect(cell).toHaveTextContent("—");
  });

  it("hides the columns when toggled off", async () => {
    const user = userEvent.setup();
    renderWithRuns();
    await user.click(screen.getByRole("button", { name: "Toggle Runs" }));
    await user.click(screen.getByRole("button", { name: "Toggle Last Duration" }));
    expect(screen.queryByRole("columnheader", { name: "Runs" })).not.toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: "Last Duration" })).not.toBeInTheDocument();
    expect(screen.queryByText("12 runs")).not.toBeInTheDocument();
  });

  it("shows run history and the last error in the detail panel", async () => {
    const user = userEvent.setup();
    renderWithRuns();
    await user.click(screen.getByText("Flaky"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });

    expect(within(panel).getByText("Run history")).toBeInTheDocument();
    expect(within(panel).getByText("Runs").nextSibling).toHaveTextContent("5");
    expect(within(panel).getByText("Succeeded").nextSibling).toHaveTextContent("3");
    expect(within(panel).getByText("Failed").nextSibling).toHaveTextContent("2");
    expect(within(panel).getByText("Last duration").nextSibling).toHaveTextContent("850 ms");
    expect(within(panel).getByRole("alert")).toHaveTextContent("nmap exited with status 1");
  });

  it("shows no error block in the detail panel when the last run succeeded", async () => {
    const user = userEvent.setup();
    renderWithRuns();
    await user.click(screen.getByText("Healthy"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });

    expect(within(panel).getByText("Failed").nextSibling).toHaveTextContent("0");
    expect(within(panel).getByText("Last duration").nextSibling).toHaveTextContent("4.2 s");
    expect(within(panel).queryByRole("alert")).not.toBeInTheDocument();
    expect(within(panel).queryByText("Last error")).not.toBeInTheDocument();
  });

  it("shows zero counts and a dash for a schedule that never ran", async () => {
    const user = userEvent.setup();
    renderWithRuns();
    await user.click(screen.getByText("Fresh"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });

    expect(within(panel).getByText("Runs").nextSibling).toHaveTextContent("0");
    expect(within(panel).getByText("Last duration").nextSibling).toHaveTextContent("—");
  });
});

// ── Run now ───────────────────────────────────────────────────────────────────

describe("SchedulesPage — run now", () => {
  it("runs an enabled schedule from its row without opening the panel", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);

    await user.click(screen.getByRole("button", { name: "Run Daily Scan now" }));

    expect(mockRunAsync).toHaveBeenCalledWith("sched-1");
    expect(toastSuccess).toHaveBeenCalledWith('Started "Daily Scan"');
    expect(screen.queryByRole("dialog", { name: "Schedule details" })).not.toBeInTheDocument();
  });

  it("disables the play button of a disabled schedule and says why", () => {
    render(<SchedulesPage />);
    const button = screen.getByRole("button", { name: "Run Weekly Recon now" });
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("title", "Enable the schedule to run it");
  });

  it("shows the server's reason when the run is refused", async () => {
    const user = userEvent.setup();
    mockRunAsync.mockRejectedValue(new Error("schedule is already running"));
    render(<SchedulesPage />);

    await user.click(screen.getByRole("button", { name: "Run Daily Scan now" }));

    expect(toastError).toHaveBeenCalledWith("schedule is already running");
  });

  it("offers Run now in the detail panel", async () => {
    const user = userEvent.setup();
    render(<SchedulesPage />);
    await user.click(screen.getByText("Daily Scan"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });

    await user.click(within(panel).getByRole("button", { name: /run now/i }));

    expect(mockRunAsync).toHaveBeenCalledWith("sched-1");
  });
});

// ── Per role ──────────────────────────────────────────────────────────────────

describe("SchedulesPage per role", () => {
  it("shows a reader no Create schedule, Run now, Enable, Edit or Delete", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    const user = userEvent.setup();
    render(<SchedulesPage />);

    expect(
      screen.queryByRole("button", { name: /create schedule/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Run Daily Scan now" }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByText("Daily Scan"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });
    // The panel still says whether the schedule is enabled.
    expect(within(panel).getByText("enabled")).toBeInTheDocument();
    for (const name of [/run now/i, /^disable$/i, /^edit$/i, /^delete$/i]) {
      expect(
        within(panel).queryByRole("button", { name }),
      ).not.toBeInTheDocument();
    }
  });

  it("shows an operator every schedule control", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    const user = userEvent.setup();
    render(<SchedulesPage />);

    expect(
      screen.getByRole("button", { name: /create schedule/i }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Run Daily Scan now" }),
    ).toBeInTheDocument();

    await user.click(screen.getByText("Daily Scan"));
    const panel = screen.getByRole("dialog", { name: "Schedule details" });
    for (const name of [/run now/i, /^disable$/i, /^edit$/i, /^delete$/i]) {
      expect(within(panel).getByRole("button", { name })).toBeInTheDocument();
    }
  });
});

describe("SchedulesPage — focus after the drawer's row is gone", () => {
  it("goes to the table after a delete, before and after the list refetches", async () => {
    const user = userEvent.setup();
    const list = refetchable(
      makeUseSchedulesResult(),
      makeUseSchedulesResult({ data: { data: mockSchedules.slice(1), pagination: mockPagination } }),
    );
    mockUseSchedules.mockImplementation(list.useList);
    render(<SchedulesPage />);
    await user.click(screen.getByRole("button", { name: "Daily Scan" }));
    const drawer = screen.getByRole("dialog", { name: /schedule details/i });
    await user.click(within(drawer).getByRole("button", { name: /^delete$/i }));

    await user.click(within(drawer).getByRole("button", { name: "Yes, delete" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    const table = screen.getByRole("group", { name: "Schedules table" });
    expect(table).toHaveFocus();
    list.arrive();
    expect(screen.queryByRole("button", { name: "Daily Scan" })).not.toBeInTheDocument();
    expect(table).toHaveFocus();
  });

  it("goes to the table when disabling filters the schedule out", async () => {
    const user = userEvent.setup();
    let rerender = () => {};
    mockUseDisableSchedule.mockReturnValue({
      ...idleMutation,
      // The refetch of a list filtered to Enabled no longer has the schedule.
      mutateAsync: vi.fn(async () => {
        mockUseSchedules.mockReturnValue(
          makeUseSchedulesResult({ data: { data: mockSchedules.slice(1), pagination: mockPagination } }),
        );
        rerender();
      }),
    } as unknown as ReturnType<typeof useDisableSchedule>);
    const view = render(<SchedulesPage />);
    rerender = () => view.rerender(<SchedulesPage />);
    await user.click(screen.getByRole("button", { name: "Daily Scan" }));
    const drawer = screen.getByRole("dialog", { name: /schedule details/i });

    await user.click(within(drawer).getByRole("button", { name: /^disable$/i }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Schedules table" })).toHaveFocus();
  });
});
