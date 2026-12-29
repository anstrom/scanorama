import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

const can = vi.hoisted(() => vi.fn());
vi.mock("../lib/permissions", () => ({ useCan: can }));
vi.mock("../api/hooks/use-hosts", () => ({
  useUpdateCustomName: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useRefreshIdentity: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));
vi.mock("./toast-provider", () => ({
  ToastProvider: ({ children }: { children: ReactNode }) => children,
  useToast: () => ({ toast: { success: vi.fn(), error: vi.fn() } }),
}));

import { HostIdentityPanel } from "./host-identity-panel";

function renderPanel(ipVacated: boolean) {
  const host = { id: "h1", ip_address: "192.0.2.10", ip_vacated: ipVacated };
  render(<HostIdentityPanel host={host} />);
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

describe("certificate evidence", () => {
  const host = {
    display_name: "HPI123ABC", display_name_source: "ptr" as const,
    name_candidates: [
      { name: "HPI123ABC", source: "ptr" as const, usable: true },
      { name: "HPI123ABC", source: "cert" as const, usable: false, not_usable_reason: "not looked up in DNS yet" },
    ],
  };

  it("keeps pending DNS secondary", async () => {
    can.mockReturnValue(true);
    render(<HostIdentityPanel host={host} />);
    const details = screen.getByLabelText("Certificate name details for HPI123ABC");
    const explanation = screen.getByText(/DNS hasn’t been checked/);
    expect(explanation).not.toBeVisible();
    expect(screen.queryByRole("button", { name: "use" })).toBeNull();
    expect(screen.getByText("selected")).toBeVisible();
    await userEvent.click(details);
    expect(explanation).toBeVisible();
    expect(explanation).toHaveTextContent("Other certificate details");
  });

  it("keeps an actual DNS mismatch visible", () => {
    const reason = "does not resolve to the host's address";
    render(<HostIdentityPanel host={{ ...host, name_candidates: [
      { ...host.name_candidates[1], not_usable_reason: reason },
    ] }} />);
    expect(screen.getByText(reason)).toBeVisible();
  });
});
