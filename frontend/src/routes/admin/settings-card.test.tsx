import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { SettingsCard } from "./settings-card";

const mockUpdateSetting = vi.fn();
const mockUseSettings = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock("../../api/hooks/use-dashboard", () => ({
  useSettings: () => mockUseSettings(),
  useUpdateSetting: () => ({
    mutateAsync: mockUpdateSetting,
    isPending: false,
  }),
}));

vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: toastSuccess, error: toastError } }),
}));

vi.mock("../../lib/permissions", () => ({
  useCan: () => true,
}));

const sampleSettings = [
  {
    key: "smartscan.auto_full_tcp",
    value: "false",
    type: "bool",
    description: "Automatically queue a Full TCP scan for fast hosts",
  },
  {
    key: "smartscan.full_tcp_max_ms_per_port",
    value: "20",
    type: "int",
    description: "Maximum ms/port for Full TCP",
  },
];

describe("SettingsCard", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockUpdateSetting.mockResolvedValue(undefined);
    mockUseSettings.mockReturnValue({ data: sampleSettings, isLoading: false });
  });

  it("shows an error instead of 'no settings' when they fail to load", () => {
    mockUseSettings.mockReturnValue({ data: undefined, isLoading: false, isError: true });
    render(<SettingsCard />);
    expect(screen.getByText("Failed to load settings.")).toBeInTheDocument();
    expect(screen.queryByText(/No settings available/)).not.toBeInTheDocument();
  });

  it("renders Smart Scan full TCP settings in the Scanning tab", () => {
    render(<SettingsCard />);
    expect(screen.getByText("Auto full TCP")).toBeInTheDocument();
    expect(screen.getByText("Full TCP max ms per port")).toBeInTheDocument();
  });

  it.each(["12.5", "-5", "", "99999999999999999999"])(
    "shows an inline error and disables Save for %j",
    async (text) => {
      render(<SettingsCard />);
      const input = screen.getByLabelText("Full TCP max ms per port");

      await userEvent.clear(input);
      if (text) await userEvent.type(input, text);

      expect(input).toHaveAttribute("aria-invalid", "true");
      expect(input).toHaveAccessibleDescription(
        "Enter a whole number of at least 0.",
      );
      expect(screen.getAllByRole("button", { name: /save/i })[1]).toBeDisabled();
    },
  );

  it.each([
    ["3650", true],
    ["3651", false],
  ])("caps the Full TCP cooldown: %s", async (text, valid) => {
    mockUseSettings.mockReturnValue({
      data: [
        {
          key: "smartscan.full_tcp_cooldown_days",
          value: "30",
          type: "int",
          description: "",
        },
      ],
      isLoading: false,
    });
    render(<SettingsCard />);
    const input = screen.getByRole("spinbutton");

    await userEvent.clear(input);
    await userEvent.type(input, text);

    const save = screen.getByRole("button", { name: /save/i });
    if (valid) {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(save).toBeEnabled();
    } else {
      expect(screen.getByRole("alert")).toHaveTextContent(
        "Enter a whole number from 0 to 3650.",
      );
      expect(save).toBeDisabled();
    }
  });

  it("hides retired settings even if an older server returns them", async () => {
    const retired = [
      "scan.default_timing",
      "scan.max_concurrent",
      "discovery.ping_timeout_ms",
      "discovery.methods",
      "notifications.scan_complete",
      "notifications.host_down",
      "notifications.new_host",
    ];
    mockUseSettings.mockReturnValue({
      data: retired.map((key) => ({ key, value: "1", type: "int", description: "" })),
      isLoading: false,
    });
    render(<SettingsCard />);
    expect(screen.queryByRole("button", { name: "Notifications" })).toBeNull();
    expect(screen.queryByRole("spinbutton")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Discovery" }));
    expect(screen.queryByRole("spinbutton")).toBeNull();
  });

  it("labels every input, selects included", () => {
    render(<SettingsCard />);
    expect(screen.getByRole("combobox", { name: "Auto full TCP" })).toBeVisible();
    expect(
      screen.getByRole("spinbutton", { name: "Full TCP max ms per port" }),
    ).toBeVisible();
  });

  it("saves a valid non-negative integer setting", async () => {
    render(<SettingsCard />);
    const input = screen.getByDisplayValue("20");

    await userEvent.clear(input);
    await userEvent.type(input, "15");
    await userEvent.click(screen.getAllByRole("button", { name: /save/i })[1]!);

    expect(mockUpdateSetting).toHaveBeenCalledWith({
      key: "smartscan.full_tcp_max_ms_per_port",
      value: "15",
    });
    expect(toastSuccess).toHaveBeenCalledWith("Setting saved.");
  });

  it("explains what data retention removes and keeps in the Data Retention tab", async () => {
    mockUseSettings.mockReturnValue({
      data: [
        {
          key: "retention.auto_purge_days",
          value: "365",
          type: "int",
          description:
            "Delete finished scan results, discovery runs, evaluated host status events, host timeout events, and webhook delivery logs older than this many days. Zero turns off the age limit. Set both this and max_scan_history to 0 to keep everything.",
        },
        {
          key: "retention.max_scan_history",
          value: "0",
          type: "int",
          description:
            "Keep results from this many recent finished scans per host. This limit leaves discovery runs and event logs alone. Zero turns off the per-host limit. Set both this and auto_purge_days to 0 to keep everything.",
        },
      ],
      isLoading: false,
    });

    render(<SettingsCard />);
    await userEvent.click(screen.getByRole("button", { name: "Data Retention" }));

    expect(screen.getByText(/Cleanup runs at startup and every hour/i)).toBeVisible();
    expect(screen.getByText(/set both to 0 to keep everything/i)).toBeVisible();
    expect(screen.getByRole("spinbutton", { name: "Auto purge days" })).toHaveValue(365);
    expect(screen.getByRole("spinbutton", { name: "Max scan history" })).toHaveValue(0);
  });
});
