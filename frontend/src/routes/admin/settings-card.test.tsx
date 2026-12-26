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
    expect(screen.getByText("auto full tcp")).toBeInTheDocument();
    expect(screen.getByText("full tcp max ms per port")).toBeInTheDocument();
  });

  it.each(["12.5", "-5", "", "99999999999999999999"])(
    "shows an inline error and disables Save for %j",
    async (text) => {
      render(<SettingsCard />);
      const input = screen.getByLabelText("full tcp max ms per port");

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
    ["scan.default_timing", "3", "int", "99", "from 0 to 5"],
    ["scan.default_timing", "3", "int", "-1", "from 0 to 5"],
    ["scan.max_concurrent", "5", "int", "0", "of at least 1"],
    ["discovery.ping_timeout_ms", "1000", "int", "0", "of at least 1"],
  ])("bounds %s", async (key, value, type, text, bound) => {
    mockUseSettings.mockReturnValue({
      data: [{ key, value, type, description: "" }],
      isLoading: false,
    });
    render(<SettingsCard />);
    if (key.startsWith("discovery.")) {
      await userEvent.click(screen.getByRole("button", { name: "Discovery" }));
    }
    const input = screen.getByRole("spinbutton");

    await userEvent.clear(input);
    await userEvent.type(input, text);

    expect(screen.getByRole("alert")).toHaveTextContent(
      `Enter a whole number ${bound}.`,
    );
    expect(screen.getByRole("button", { name: /save/i })).toBeDisabled();
  });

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

  it.each(["", "[]", '["pigeon"]', "icmp"])(
    "rejects discovery methods %j",
    async (text) => {
      mockUseSettings.mockReturnValue({
        data: [
          {
            key: "discovery.methods",
            value: '["icmp", "arp"]',
            type: "string[]",
            description: "",
          },
        ],
        isLoading: false,
      });
      render(<SettingsCard />);
      await userEvent.click(screen.getByRole("button", { name: "Discovery" }));
      const input = screen.getByLabelText("methods");

      await userEvent.clear(input);
      // "[" opens a key descriptor in userEvent.type; doubling types it.
      if (text) await userEvent.type(input, text.replaceAll("[", "[["));

      expect(screen.getByRole("alert")).toHaveTextContent(
        "Enter a non-empty list of: ping, tcp, arp, icmp, dns",
      );
      expect(screen.getByRole("button", { name: /save/i })).toBeDisabled();
    },
  );

  it("labels every input, selects included", () => {
    render(<SettingsCard />);
    expect(screen.getByRole("combobox", { name: "auto full tcp" })).toBeVisible();
    expect(
      screen.getByRole("spinbutton", { name: "full tcp max ms per port" }),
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
});
