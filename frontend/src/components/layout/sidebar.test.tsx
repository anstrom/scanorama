import { describe, it, expect, beforeEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";

vi.mock("../../api/session", () => ({ signOut: vi.fn() }));

const mockToastError = vi.fn();
vi.mock("../toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: mockToastError } }),
}));

import { signOut } from "../../api/session";
import { Sidebar } from "./sidebar";
import { markSignedIn, resetAuthForTests } from "../../lib/auth";
import { createTestQueryClient } from "../../test/utils";

const mockSignOut = vi.mocked(signOut);

function renderSidebar() {
  const queryClient = createTestQueryClient();
  const clear = vi.spyOn(queryClient, "clear");
  render(
    <QueryClientProvider client={queryClient}>
      <Sidebar />
    </QueryClientProvider>,
  );
  return { clear };
}

describe("Sidebar sign-out", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockSignOut.mockResolvedValue({ ok: true });
    resetAuthForTests();
  });

  it("is hidden when not signed in (auth disabled)", () => {
    renderSidebar();
    expect(screen.queryByText("Sign out")).not.toBeInTheDocument();
  });

  it("ends the session and clears cached data", async () => {
    act(() => markSignedIn());
    const { clear } = renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(clear).toHaveBeenCalled());
    expect(mockSignOut).toHaveBeenCalledTimes(1);
  });

  it("warns and still clears data when the server could not end the session", async () => {
    mockSignOut.mockResolvedValue({ ok: false, signedOut: true, message: "server kept it" });
    act(() => markSignedIn());
    const { clear } = renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("server kept it"));
    expect(clear).toHaveBeenCalled();
  });

  it("warns and keeps data when the server is unreachable", async () => {
    mockSignOut.mockResolvedValue({ ok: false, signedOut: false, message: "unreachable" });
    act(() => markSignedIn());
    const { clear } = renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("unreachable"));
    expect(clear).not.toHaveBeenCalled();
  });
});

describe("Sidebar navigation", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("links the main pages", () => {
    renderSidebar();
    expect(screen.getByText("Networks & Discovery").closest("a")).toHaveAttribute("href", "#/networks");
    expect(screen.getByText("Hosts").closest("a")).toHaveAttribute("href", "#/hosts");
    expect(screen.getByText("Services").closest("a")).toHaveAttribute("href", "#/services");
  });

  it("keeps Networks active for a linked discovery job", () => {
    const original = window.location.href;
    try {
      window.history.replaceState(null, "", "#/discovery?job=example");
      renderSidebar();
      expect(screen.getByRole("link", { name: "Networks & Discovery" })).toHaveAttribute("aria-current", "page");
    } finally {
      window.history.replaceState(null, "", original);
    }
  });

  it("has no Discovery entry", () => {
    renderSidebar();
    expect(screen.queryByText("Discovery")).not.toBeInTheDocument();
    expect(document.querySelector('a[href="#/discovery"]')).toBeNull();
  });
});
