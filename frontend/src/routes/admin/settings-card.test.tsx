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

  it("renders Smart Scan full TCP settings in the Scanning tab", () => {
    render(<SettingsCard />);
    expect(screen.getByText("auto full tcp")).toBeInTheDocument();
    expect(screen.getByText("full tcp max ms per port")).toBeInTheDocument();
  });

  it("rejects fractional and negative integer values without calling updateSetting", async () => {
    render(<SettingsCard />);
    const input = screen.getByDisplayValue("20");

    await userEvent.clear(input);
    await userEvent.type(input, "12.5");
    await userEvent.click(screen.getAllByRole("button", { name: /save/i })[1]!);

    expect(mockUpdateSetting).not.toHaveBeenCalled();
    expect(toastError).toHaveBeenCalledWith(
      "Please enter a non-negative whole number.",
    );

    await userEvent.clear(input);
    await userEvent.type(input, "-5");
    await userEvent.click(screen.getAllByRole("button", { name: /save/i })[1]!);

    expect(mockUpdateSetting).not.toHaveBeenCalled();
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
