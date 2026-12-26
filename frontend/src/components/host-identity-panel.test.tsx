import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const can = vi.hoisted(() => vi.fn());
vi.mock("../lib/permissions", () => ({ useCan: can }));
vi.mock("../api/hooks/use-hosts", () => ({
  useUpdateCustomName: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useRefreshIdentity: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));
vi.mock("./toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

import { HostIdentityPanel } from "./host-identity-panel";

function renderPanel(ipVacated: boolean) {
  const host = { id: "h1", ip_address: "192.0.2.10", ip_vacated: ipVacated };
  render(<HostIdentityPanel host={host} mode="full" />);
}

const refreshButton = () => screen.queryByRole("button", { name: "Refresh identity now" });

describe("HostIdentityPanel refresh button", () => {
  beforeEach(() => {
    can.mockReturnValue(true);
  });

  it("is offered for a host that holds its address", () => {
    renderPanel(false);
    expect(refreshButton()).toBeInTheDocument();
  });

  it("is hidden for a host whose address another host holds", () => {
    renderPanel(true);
    expect(refreshButton()).not.toBeInTheDocument();
    expect(screen.getByText(/Auto-runs via SmartScan/)).toBeInTheDocument();
  });

  it("is hidden without permission", () => {
    can.mockReturnValue(false);
    renderPanel(false);
    expect(refreshButton()).not.toBeInTheDocument();
  });
});

describe("HostIdentityPanel custom name length", () => {
  const input = () => screen.getByRole<HTMLInputElement>("textbox", { name: "Custom name" });
  const save = () => screen.getByRole("button", { name: "Save" });

  beforeEach(() => {
    can.mockReturnValue(true);
    renderPanel(false);
  });

  it("keeps exactly what was pasted and reports the overflow", async () => {
    const user = userEvent.setup();
    const before = "x".repeat(251);
    fireEvent.change(input(), { target: { value: `${before}cde` } });
    await user.click(input());
    input().setSelectionRange(before.length, before.length);
    await user.paste("cX");

    expect(input().value).toBe(`${before}cXcde`);
    expect(input().selectionStart).toBe(before.length + 2);
    expect(screen.getByRole("alert")).toHaveTextContent("256 of 255 characters");
    expect(save()).toBeDisabled();
  });

  it.each(["😀", "界"])("accepts 255 of %s", (char) => {
    fireEvent.change(input(), { target: { value: char.repeat(255) } });
    expect(input().value).toBe(char.repeat(255));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(save()).toBeEnabled();
  });
});
