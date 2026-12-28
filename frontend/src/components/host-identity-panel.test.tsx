import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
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
import { useKeyboardShortcuts } from "../hooks/use-keyboard-shortcuts";
import { renderWithRouter } from "../test/utils";

function renderPanel(ipVacated: boolean) {
  const host = { id: "h1", ip_address: "192.0.2.10", ip_vacated: ipVacated, products: [] };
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

describe("HostIdentityPanel custom name draft and the global shortcuts", () => {
  function Page() {
    useKeyboardShortcuts();
    const host = { id: "h1", ip_address: "192.0.2.10", custom_name: "router", products: [] };
    return <HostIdentityPanel host={host} mode="full" />;
  }
  const input = () => screen.getByRole("textbox", { name: "Custom name" });
  const search = vi.fn();

  beforeEach(async () => {
    search.mockClear();
    can.mockReturnValue(true);
    document.addEventListener("search-requested", search);
    await renderWithRouter(<Page />);
  });
  afterEach(() => document.removeEventListener("search-requested", search));

  it.each([
    ["changed", "router-2"],
    ["over its limit", "x".repeat(256)],
  ])("holds the shortcuts back while the name is %s", async (_name, value) => {
    const user = userEvent.setup();
    await user.click(input());
    fireEvent.change(input(), { target: { value } });

    await user.keyboard("{Control>}k{/Control}{Meta>}k{/Meta}");
    act(() => screen.getByRole("button", { name: "Clear" }).focus());
    await user.keyboard("{Control>}k{/Control}");

    expect(search).not.toHaveBeenCalled();
    expect(input()).toHaveValue(value);
  });

  // Saving trims the name, so whitespace at the ends changes nothing.
  it.each(["router", "  router  "])("opens search from a name that is unchanged (%j)", async (value) => {
    const user = userEvent.setup();
    await user.click(input());
    fireEvent.change(input(), { target: { value } });

    await user.keyboard("{Control>}k{/Control}");

    expect(search).toHaveBeenCalledTimes(1);
  });
});

describe("certificate evidence", () => {
  const host = {
    products: [], display_name: "HPI123ABC", display_name_source: "ptr" as const,
    name_candidates: [
      { name: "HPI123ABC", source: "ptr" as const, usable: true },
      { name: "HPI123ABC", source: "cert" as const, usable: false, not_usable_reason: "not looked up in DNS yet" },
    ],
  };

  it.each(["full", "compact"] as const)("keeps pending DNS secondary in %s mode", async (mode) => {
    can.mockReturnValue(true);
    render(<HostIdentityPanel host={host} mode={mode} />);
    const details = screen.getByLabelText("Certificate name details for HPI123ABC");
    const explanation = screen.getByText(/DNS hasn’t been checked/);
    expect(explanation).not.toBeVisible();
    expect(screen.queryByRole("button", { name: "use" })).toBeNull();
    if (mode === "full") expect(screen.getByText("selected")).toBeVisible();
    await userEvent.click(details);
    expect(explanation).toBeVisible();
    expect(explanation).toHaveTextContent("Other certificate details");
  });

  it.each(["full", "compact"] as const)("keeps an actual DNS mismatch visible in %s mode", (mode) => {
    const reason = "does not resolve to the host's address";
    render(<HostIdentityPanel mode={mode} host={{ ...host, name_candidates: [
      { ...host.name_candidates[1], not_usable_reason: reason },
    ] }} />);
    expect(screen.getByText(mode === "compact" ? `(${reason})` : reason)).toBeVisible();
  });
});
