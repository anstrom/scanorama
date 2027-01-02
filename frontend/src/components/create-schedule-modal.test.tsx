vi.mock("../api/hooks/use-cron-preview", () => ({
  useCronPreview: (expression: string) => expression === "invalid"
    ? { error: "Invalid schedule" }
    : {
      next: "02:00 UTC",
      timezone: "UTC",
      runs: [
        { scheduler: "02:00 UTC", local: "03:00 CET" },
        { scheduler: "02:00 UTC next day", local: null },
      ],
    },
}));
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { ScheduleFormModal } from "./create-schedule-modal";

// ── Mocks ─────────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-schedules", () => ({
  useCreateSchedule: vi.fn(),
  useUpdateSchedule: vi.fn(),
  useCreateSmartScanSchedule: vi.fn(),
  useUpdateSmartScanSchedule: vi.fn(),
}));

vi.mock("../api/hooks/use-networks", () => ({
  useNetworks: vi.fn(),
  useNetwork: vi.fn(),
}));

vi.mock("../api/hooks/use-profiles", () => ({
  useProfiles: vi.fn(),
}));

vi.mock("../api/hooks/use-dashboard", () => ({
  useStatsSummary: vi.fn(),
}));

import {
  useCreateSchedule,
  useUpdateSchedule,
  useCreateSmartScanSchedule,
  useUpdateSmartScanSchedule,
} from "../api/hooks/use-schedules";
import { useNetwork, useNetworks } from "../api/hooks/use-networks";
import { useProfiles } from "../api/hooks/use-profiles";
import { useStatsSummary } from "../api/hooks/use-dashboard";

const mockUseCreateSchedule = vi.mocked(useCreateSchedule);
const mockUseUpdateSchedule = vi.mocked(useUpdateSchedule);
const mockUseCreateSmart = vi.mocked(useCreateSmartScanSchedule);
const mockUseUpdateSmart = vi.mocked(useUpdateSmartScanSchedule);
const mockUseNetworks = vi.mocked(useNetworks);
const mockUseNetwork = vi.mocked(useNetwork);
const mockUseProfiles = vi.mocked(useProfiles);
const mockUseStatsSummary = vi.mocked(useStatsSummary);

function mutation(mutateAsync = vi.fn().mockResolvedValue({})) {
  return { mutateAsync, isPending: false } as never;
}

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockNetworksList = [
  { id: "net-1", name: "Office LAN", cidr: "192.168.1.0/24", discovery_method: "arp" },
];

function setupDefaultMocks() {
  mockUseCreateSchedule.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue({}),
    isPending: false,
  } as unknown as ReturnType<typeof useCreateSchedule>);

  mockUseUpdateSchedule.mockReturnValue({
    mutateAsync: vi.fn().mockResolvedValue({}),
    isPending: false,
  } as unknown as ReturnType<typeof useUpdateSchedule>);

  mockUseNetworks.mockReturnValue({
    data: {
      data: mockNetworksList,
      pagination: { page: 1, page_size: 100, total_items: 1, total_pages: 1 },
    },
    isLoading: false,
  } as unknown as ReturnType<typeof useNetworks>);

  mockUseNetwork.mockReturnValue({ data: undefined } as ReturnType<typeof useNetwork>);

  mockUseCreateSmart.mockReturnValue(mutation());
  mockUseUpdateSmart.mockReturnValue(mutation());

  mockUseProfiles.mockReturnValue({
    data: { data: [{ id: "linux-server", name: "Linux" }] },
    isLoading: false,
  } as unknown as ReturnType<typeof useProfiles>);

  mockUseStatsSummary.mockReturnValue({
    data: {
      hosts_by_os_family: [
        { family: "Linux", count: 24 },
        { family: "embedded", count: 20 },
        { family: "DSM", count: 3 },
        { family: "unknown", count: 9 },
      ],
    },
  } as unknown as ReturnType<typeof useStatsSummary>);
}

beforeEach(() => {
  vi.clearAllMocks();
  setupDefaultMocks();
});

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("ScheduleFormModal — create mode", () => {
  it("keeps its buttons out of the fields that scroll", () => {
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    const fields = screen.getByLabelText("Name").closest(".overflow-y-auto");
    expect(fields).not.toBeNull();
    expect(fields).not.toContainElement(screen.getByRole("button", { name: "Create schedule" }));
    expect(fields).not.toContainElement(screen.getByRole("button", { name: "Cancel" }));
  });

  it("shows an error instead of 'no networks' when they fail to load", () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isError: true,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    expect(screen.queryByText(/No networks configured yet/)).not.toBeInTheDocument();
  });

  it("shows an error beside a prefilled network when the list fails to load", () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isError: true,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<ScheduleFormModal mode="create" initial={{ network_id: "net-1" }} onClose={vi.fn()} />);
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    expect(screen.getByLabelText("Network")).toHaveValue("net-1");
  });

  it("shows that networks are loading instead of 'no networks'", () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    expect(screen.getByText("Loading networks…")).toBeInTheDocument();
    expect(screen.queryByText(/No networks configured yet/)).not.toBeInTheDocument();
  });

  it("shows the network list error for a smart scan too", async () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isError: true,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    await userEvent.selectOptions(screen.getByLabelText("Type"), "smart_scan");
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
  });

  it("says a smart scan needs no network when none are configured", async () => {
    mockUseNetworks.mockReturnValue({
      data: { data: [] },
      isLoading: false,
    } as unknown as ReturnType<typeof useNetworks>);
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    await userEvent.selectOptions(screen.getByLabelText("Type"), "smart_scan");
    expect(
      screen.getByText("No networks configured yet. A smart scan does not need one."),
    ).toBeInTheDocument();
  });

  it("shows the disabled network prefilled from its Schedules tab", () => {
    mockUseNetwork.mockReturnValue({
      data: { id: "disabled-net", name: "Lab", cidr: "192.0.2.0/24", is_active: false },
    } as ReturnType<typeof useNetwork>);
    render(<ScheduleFormModal mode="create" initial={{ network_id: "disabled-net" }} onClose={vi.fn()} />);
    expect(screen.getByRole("combobox", { name: "Network" })).toHaveDisplayValue(/Lab.*disabled/i);
    expect(mockUseNetwork).toHaveBeenCalledWith("disabled-net");
  });
  it("shows 'Create Schedule' title and 'Create schedule' submit button", () => {
    render(
      <ScheduleFormModal mode="create" onClose={vi.fn()} />,
    );
    expect(
      screen.getByRole("heading", { name: "Create Schedule" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Create schedule" }),
    ).toBeInTheDocument();
  });
});

describe("ScheduleFormModal — edit mode", () => {
  const editInitial = {
    id: "sched-1",
    name: "My Schedule",
    cron_expr: "0 * * * *",
    network_id: "net-1",
    type: "scan" as const,
    enabled: true,
  };

  it("shows and retains the selected disabled network when it is absent from the list", async () => {
    mockUseNetwork.mockReturnValue({
      data: { id: "disabled-net", name: "Lab", cidr: "192.0.2.0/24", is_active: false },
    } as ReturnType<typeof useNetwork>);
    const update = vi.fn().mockResolvedValue({});
    mockUseUpdateSchedule.mockReturnValue(mutation(update));
    render(<ScheduleFormModal mode="edit" initial={{ ...editInitial, network_id: "disabled-net" }} onClose={vi.fn()} />);
    const select = screen.getByRole("combobox", { name: "Network" });
    expect(select).toHaveDisplayValue(/Lab.*disabled/i);
    expect(mockUseNetwork).toHaveBeenCalledWith("disabled-net");
    await userEvent.selectOptions(select, "net-1");
    await userEvent.selectOptions(select, "disabled-net");
    await userEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith(expect.objectContaining({
      body: expect.objectContaining({ network_id: "disabled-net" }),
    }));
  });

  it("keeps the saved network and profile when both lists fail to load", async () => {
    mockUseNetworks.mockReturnValue({
      data: undefined,
      isError: true,
    } as unknown as ReturnType<typeof useNetworks>);
    mockUseProfiles.mockReturnValue({
      data: undefined,
      isLoading: false,
      isError: true,
    } as unknown as ReturnType<typeof useProfiles>);
    const update = vi.fn().mockResolvedValue({});
    mockUseUpdateSchedule.mockReturnValue(mutation(update));
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{ ...editInitial, settings: { profile_id: "linux-server" } }}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByText("Failed to load networks.")).toBeInTheDocument();
    const profile = screen.getByLabelText("Profile");
    expect(profile).toHaveAccessibleDescription("Failed to load profiles.");
    expect(profile).toHaveDisplayValue("linux-server");
    expect(screen.queryByText(/no longer exists/)).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(update).toHaveBeenCalledWith(expect.objectContaining({
      body: expect.objectContaining({ network_id: "net-1", profile_id: "linux-server" }),
    }));
  });

  it.each([
    ["gone", "Failed to load profiles."],
    ["linux-server", "Ports, scan type and timing come from the profile."],
  ])("describes saved profile %s after a failed refetch", (profileID, hint) => {
    mockUseProfiles.mockReturnValue({
      data: { data: [{ id: "linux-server", name: "Linux" }] },
      isLoading: false,
      isError: true,
    } as unknown as ReturnType<typeof useProfiles>);
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{ ...editInitial, settings: { profile_id: profileID } }}
        onClose={vi.fn()}
      />,
    );
    const profile = screen.getByLabelText("Profile");
    expect(profile).toHaveValue(profileID);
    expect(profile).toHaveAccessibleDescription(hint);
    expect(screen.getByRole("option", { name: "Linux" })).toBeInTheDocument();
  });

  it("does not call a saved profile missing while the list is loading", () => {
    mockUseProfiles.mockReturnValue({
      data: undefined,
      isLoading: true,
    } as unknown as ReturnType<typeof useProfiles>);
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{ ...editInitial, settings: { profile_id: "linux-server" } }}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByLabelText("Profile")).toHaveValue("linux-server");
    expect(screen.queryByText(/no longer exists/)).not.toBeInTheDocument();
  });

  it("shows 'Edit Schedule' title, 'Save changes' button, and pre-populated name", () => {
    render(
      <ScheduleFormModal
        mode="edit"
        initial={editInitial}
        onClose={vi.fn()}
      />,
    );
    expect(
      screen.getByRole("heading", { name: "Edit Schedule" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Save changes" }),
    ).toBeInTheDocument();
    expect(screen.getByDisplayValue("My Schedule")).toBeInTheDocument();
  });

  it("shows a scan schedule's stored settings and sends them back", async () => {
    const user = userEvent.setup();
    const mockUpdateAsync = vi.fn().mockResolvedValue({});
    mockUseUpdateSchedule.mockReturnValue({
      mutateAsync: mockUpdateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateSchedule>);

    render(
      <ScheduleFormModal
        mode="edit"
        initial={{
          ...editInitial,
          settings: {
            live_hosts_only: true,
            profile_id: "linux-server",
            os_family: ["Linux"],
            max_age_hours: 48,
            discover_first: true,
          },
        }}
        onClose={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(mockUpdateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          body: expect.objectContaining({
            name: "My Schedule",
            type: "scan",
            live_hosts_only: true,
            profile_id: "linux-server",
            os_family: ["Linux"],
            max_age_hours: 48,
            discover_first: true,
          }),
        }),
      );
    });
  });

  it("calls useUpdateSchedule (not useCreateSchedule) on submit", async () => {
    const user = userEvent.setup();
    const mockUpdateAsync = vi.fn().mockResolvedValue({});
    mockUseUpdateSchedule.mockReturnValue({
      mutateAsync: mockUpdateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateSchedule>);

    render(
      <ScheduleFormModal
        mode="edit"
        initial={editInitial}
        onClose={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => {
      expect(mockUpdateAsync).toHaveBeenCalledWith(
        expect.objectContaining({
          id: "sched-1",
          body: expect.objectContaining({
            name: "My Schedule",
            cron_expr: "0 * * * *",
            network_id: "net-1",
          }),
        }),
      );
    });

    // Ensure create was not called
    const createMock = vi.mocked(useCreateSchedule)().mutateAsync;
    expect(createMock).not.toHaveBeenCalled();
  });
});

it("blocks invalid cron input and shows the next run after correction", async () => {
  render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
  const field = screen.getByLabelText("Cron expression");
  const submit = screen.getByRole("button", { name: "Create schedule" });
  await userEvent.clear(field);
  await userEvent.type(field, "invalid");
  expect(field).toHaveAccessibleDescription("Invalid schedule");
  expect(submit).toBeDisabled();
  await userEvent.clear(field);
  await userEvent.type(field, "0 2 * * *");
  expect(field).toHaveAccessibleDescription(
    expect.stringContaining("Next run: 02:00 UTC"),
  );
  expect(submit).toBeEnabled();
});

it("labels preview times as scheduler time, lists the runs and announces updates", async () => {
  render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
  const field = screen.getByLabelText("Cron expression");
  await userEvent.clear(field);
  await userEvent.type(field, "0 2 * * *");
  const region = screen.getByRole("status");
  expect(region).toHaveAttribute("aria-live", "polite");
  expect(region).toHaveTextContent("Every day at 02:00 · scheduler time (UTC)");
  expect(screen.getAllByRole("listitem")).toHaveLength(2);
  expect(region).toHaveTextContent("your time: 03:00 CET");
});

// ── Per-type fields ───────────────────────────────────────────────────────────

describe("ScheduleFormModal — scan settings", () => {
  it("defaults to the Auto profile and offers the families hosts report", () => {
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);
    expect(screen.getByLabelText("Profile")).toHaveValue("auto");
    expect(screen.getByLabelText("Linux")).not.toBeChecked();
    expect(screen.getByLabelText("embedded")).toBeInTheDocument();
    expect(screen.queryByLabelText("DSM")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("unknown")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Method")).not.toBeInTheDocument();
  });

  it("creates a scan schedule that discovers first, without a profile_id for Auto", async () => {
    const user = userEvent.setup();
    const create = vi.fn().mockResolvedValue({});
    mockUseCreateSchedule.mockReturnValue(mutation(create));
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "Nightly");
    await user.selectOptions(screen.getByLabelText("Network"), "net-1");
    await user.click(screen.getByLabelText("Discover new hosts first"));
    await user.click(screen.getByLabelText("embedded"));
    await user.click(screen.getByRole("button", { name: "Create schedule" }));

    await waitFor(() => expect(create).toHaveBeenCalled());
    const body = create.mock.calls[0][0];
    expect(body).toMatchObject({
      type: "scan",
      network_id: "net-1",
      discover_first: true,
      os_family: ["embedded"],
      live_hosts_only: false,
    });
    expect(body).not.toHaveProperty("profile_id");
    expect(body).not.toHaveProperty("max_age_hours");
  });

  it("flags a stored profile that no longer exists", () => {
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{ id: "s", name: "x", network_id: "net-1", type: "scan", settings: { profile_id: "gone" } }}
        onClose={vi.fn()}
      />,
    );
    expect(screen.getByLabelText("Profile")).toHaveValue("gone");
    expect(screen.getByLabelText("Profile")).toHaveAccessibleDescription(
      "This profile no longer exists. Choose another, or Auto.",
    );
  });

  it("rejects a negative max host age", async () => {
    const user = userEvent.setup();
    const create = vi.fn();
    mockUseCreateSchedule.mockReturnValue(mutation(create));
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);

    await user.type(screen.getByLabelText("Name"), "Nightly");
    await user.selectOptions(screen.getByLabelText("Network"), "net-1");
    await user.type(screen.getByLabelText("Max host age (hours)"), "-3");
    await user.click(screen.getByRole("button", { name: "Create schedule" }));

    expect(screen.getByRole("alert")).toHaveTextContent("Max host age must be a whole number of hours.");
    expect(create).not.toHaveBeenCalled();
  });
});

describe("ScheduleFormModal — discovery settings", () => {
  it("shows the network's own method as the default and sends the chosen one", async () => {
    const user = userEvent.setup();
    const create = vi.fn().mockResolvedValue({});
    mockUseCreateSchedule.mockReturnValue(mutation(create));
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);

    await user.selectOptions(screen.getByLabelText("Type"), "discovery");
    await user.type(screen.getByLabelText("Name"), "Sweep");
    await user.selectOptions(screen.getByLabelText("Network"), "net-1");
    expect(screen.getByRole("option", { name: "Network default (ARP)" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Profile")).not.toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Method"), "tcp");
    expect(screen.queryByLabelText("Detect operating systems")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create schedule" }));

    await waitFor(() => expect(create).toHaveBeenCalled());
    expect(create.mock.calls[0][0]).toEqual({
      name: "Sweep",
      cron_expr: "0 2 * * *",
      type: "discovery",
      network_id: "net-1",
      enabled: true,
      method: "tcp",
    });
  });

  it("leaves method out for the network default", async () => {
    const user = userEvent.setup();
    const update = vi.fn().mockResolvedValue({});
    mockUseUpdateSchedule.mockReturnValue(mutation(update));
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{ id: "s", name: "Sweep", network_id: "net-1", type: "discovery", settings: { detect_os: true } }}
        onClose={vi.fn()}
      />,
    );

    expect(screen.queryByLabelText("Detect operating systems")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(update).toHaveBeenCalled());
    expect(update.mock.calls[0][0].body).not.toHaveProperty("method");
    expect(update.mock.calls[0][0].body).not.toHaveProperty("detect_os");
  });
});

describe("ScheduleFormModal — smart scan", () => {
  it("creates through the smart scan endpoint, without a network_id", async () => {
    const user = userEvent.setup();
    const createSmart = vi.fn().mockResolvedValue({});
    const create = vi.fn();
    mockUseCreateSmart.mockReturnValue(mutation(createSmart));
    mockUseCreateSchedule.mockReturnValue(mutation(create));
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);

    await user.selectOptions(screen.getByLabelText("Type"), "smart_scan");
    await user.type(screen.getByLabelText("Name"), "Gaps");
    await user.selectOptions(screen.getByLabelText("Network"), "192.168.1.0/24");
    await user.type(screen.getByLabelText("Score threshold"), "70");
    await user.type(screen.getByLabelText("Scans per run"), "25");
    await user.click(screen.getByRole("button", { name: "Create schedule" }));

    await waitFor(() => expect(createSmart).toHaveBeenCalled());
    expect(createSmart.mock.calls[0][0]).toEqual({
      name: "Gaps",
      cron_expr: "0 2 * * *",
      enabled: true,
      score_threshold: 70,
      max_staleness_hours: 0,
      network_cidr: "192.168.1.0/24",
      limit: 25,
    });
    expect(create).not.toHaveBeenCalled();
  });

  it("rejects a score threshold over 100", async () => {
    const user = userEvent.setup();
    const createSmart = vi.fn();
    mockUseCreateSmart.mockReturnValue(mutation(createSmart));
    render(<ScheduleFormModal mode="create" onClose={vi.fn()} />);

    await user.selectOptions(screen.getByLabelText("Type"), "smart_scan");
    await user.type(screen.getByLabelText("Name"), "Gaps");
    await user.type(screen.getByLabelText("Score threshold"), "101");
    await user.click(screen.getByRole("button", { name: "Create schedule" }));

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Score threshold must be a whole number from 0 to 100.",
    );
    expect(createSmart).not.toHaveBeenCalled();
  });

  it("edits a smart scan schedule in place and keeps its type", async () => {
    const user = userEvent.setup();
    const updateSmart = vi.fn().mockResolvedValue({});
    mockUseUpdateSmart.mockReturnValue(mutation(updateSmart));
    render(
      <ScheduleFormModal
        mode="edit"
        initial={{
          id: "smart-1",
          name: "Gaps",
          cron_expr: "0 4 * * *",
          type: "smart_scan",
          enabled: false,
          settings: { score_threshold: 60, max_staleness_hours: 12, network_cidr: "10.9.0.0/16", limit: 5 },
        }}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByLabelText("Type")).toBeDisabled();
    expect(screen.getByLabelText("Score threshold")).toHaveValue(60);
    expect(screen.getByLabelText("Network")).toHaveValue("10.9.0.0/16");
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    await waitFor(() => expect(updateSmart).toHaveBeenCalled());
    expect(updateSmart.mock.calls[0][0]).toEqual({
      id: "smart-1",
      body: {
        name: "Gaps",
        cron_expr: "0 4 * * *",
        enabled: false,
        score_threshold: 60,
        max_staleness_hours: 12,
        network_cidr: "10.9.0.0/16",
        limit: 5,
      },
    });
  });

  it("does not offer smart scan when editing another type", () => {
    render(
      <ScheduleFormModal mode="edit" initial={{ id: "s", name: "x", type: "scan" }} onClose={vi.fn()} />,
    );
    expect(screen.getByRole("option", { name: "Smart scan" })).toBeDisabled();
  });
});
