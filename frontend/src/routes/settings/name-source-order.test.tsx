import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { SettingsCards } from "./settings-cards";

const mockUpdateSetting = vi.fn();
const mockUseSettings = vi.fn();
const mockCanEdit = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock("../../api/hooks/use-dashboard", () => ({
  useSettings: () => mockUseSettings(),
  useUpdateSetting: () => ({ mutateAsync: mockUpdateSetting, isPending: false }),
}));

vi.mock("../../components/toast-provider", () => ({
  useToast: () => ({ toast: { success: toastSuccess, error: toastError } }),
}));

vi.mock("../../lib/permissions", () => ({ useCan: () => mockCanEdit() }));

function savedOrder(value: string) {
  mockUseSettings.mockReturnValue({
    data: [{ key: "identity.rank_order", value, type: "string[]", description: "" }],
    isLoading: false,
  });
}

const shownOrder = () =>
  within(screen.getByRole("list", { name: "Name source order" }))
    .getAllByRole("listitem")
    .map((item) => item.querySelector("div > span")?.textContent);

const openSettings = () => render(<SettingsCards />);

const button = (name: string) => screen.getByRole("button", { name });

describe("NameSourceOrder", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockCanEdit.mockReturnValue(true);
    mockUpdateSetting.mockResolvedValue(undefined);
    savedOrder('["cert", "mdns", "snmp", "dns_zone", "ptr"]');
  });

  it("shows the saved order, with nothing to save", async () => {
    savedOrder('["ptr", "snmp"]');
    openSettings();
    expect(shownOrder()).toEqual(["PTR", "SNMP", "Cert", "mDNS", "DNS Zone"]);
    expect(button("Save")).toBeDisabled();
    expect(button("Move PTR up")).toBeDisabled();
    expect(button("Move DNS Zone down")).toBeDisabled();
  });

  it("saves the order the sources were moved to", async () => {
    const { rerender } = openSettings();
    await userEvent.click(button("Move mDNS up"));
    await userEvent.click(button("Move SNMP down"));
    expect(shownOrder()).toEqual(["mDNS", "Cert", "DNS Zone", "SNMP", "PTR"]);

    await userEvent.click(button("Save"));
    const value = '["mdns","cert","dns_zone","snmp","ptr"]';
    expect(mockUpdateSetting).toHaveBeenCalledWith({ key: "identity.rank_order", value });
    expect(toastSuccess).toHaveBeenCalledWith("Setting saved.");

    savedOrder(value);
    rerender(<SettingsCards />);
    expect(shownOrder()).toEqual(["mDNS", "Cert", "DNS Zone", "SNMP", "PTR"]);
    expect(button("Save")).toBeDisabled();
  });

  it("goes back to the default order", async () => {
    savedOrder('["ptr","dns_zone","snmp","mdns","cert"]');
    openSettings();
    await userEvent.click(button("Use default order"));
    expect(shownOrder()).toEqual(["Cert", "mDNS", "SNMP", "DNS Zone", "PTR"]);
    expect(button("Use default order")).toBeDisabled();
    await userEvent.click(button("Save"));
    expect(mockUpdateSetting).toHaveBeenCalledWith({
      key: "identity.rank_order",
      value: '["cert","mdns","snmp","dns_zone","ptr"]',
    });
  });

  it("keeps the draft and shows why it was not saved", async () => {
    mockUpdateSetting.mockRejectedValue(new Error("connection lost"));
    openSettings();
    await userEvent.click(button("Move PTR up"));
    await userEvent.click(button("Save"));
    expect(toastError).toHaveBeenCalledWith("connection lost");
    expect(shownOrder()).toEqual(["Cert", "mDNS", "SNMP", "PTR", "DNS Zone"]);
    expect(button("Save")).toBeEnabled();
  });

  it("only shows the order to those who may not edit it", async () => {
    mockCanEdit.mockReturnValue(false);
    openSettings();
    expect(shownOrder()).toHaveLength(5);
    expect(screen.queryByRole("button", { name: /move|save|default/i })).toBeNull();
  });
});
