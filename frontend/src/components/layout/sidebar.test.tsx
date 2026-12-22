import { describe, it, expect, beforeEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
} from "@tanstack/react-router";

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

// The sidebar reads the router's location, so it renders inside a memory
// router with stub routes for the pages it links to.
async function renderSidebar(url = "/") {
  const queryClient = createTestQueryClient();
  const clear = vi.spyOn(queryClient, "clear");
  const rootRoute = createRootRoute({
    component: () => (
      <>
        <Sidebar />
        <Outlet />
      </>
    ),
  });
  const paths = ["/", "/hosts", "/scans", "/scans/diff", "/networks", "/discovery", "/schedules", "/services"];
  const router = createRouter({
    routeTree: rootRoute.addChildren(
      paths.map((path) =>
        createRoute({ getParentRoute: () => rootRoute, path, component: () => null }),
      ),
    ),
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  // The router mounts asynchronously; wait for the sidebar.
  await screen.findByText("Hosts");
  return { clear, router };
}

describe("Sidebar sign-out", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockSignOut.mockResolvedValue({ ok: true });
    resetAuthForTests();
  });

  it("is hidden when not signed in (auth disabled)", async () => {
    await renderSidebar();
    expect(screen.queryByText("Sign out")).not.toBeInTheDocument();
  });

  it("ends the session and clears cached data", async () => {
    act(() => markSignedIn());
    const { clear } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(clear).toHaveBeenCalled());
    expect(mockSignOut).toHaveBeenCalledTimes(1);
  });

  it("warns and still clears data when the server could not end the session", async () => {
    mockSignOut.mockResolvedValue({ ok: false, signedOut: true, message: "server kept it" });
    act(() => markSignedIn());
    const { clear } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("server kept it"));
    expect(clear).toHaveBeenCalled();
  });

  it("warns and keeps data when the server is unreachable", async () => {
    mockSignOut.mockResolvedValue({ ok: false, signedOut: false, message: "unreachable" });
    act(() => markSignedIn());
    const { clear } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("unreachable"));
    expect(clear).not.toHaveBeenCalled();
  });
});

describe("Sidebar navigation", () => {
  beforeEach(() => {
    resetAuthForTests();
  });

  it("links the main pages", async () => {
    await renderSidebar();
    expect(screen.getByText("Networks").closest("a")).toHaveAttribute("href", "#/networks");
    expect(screen.getByText("Hosts").closest("a")).toHaveAttribute("href", "#/hosts");
    expect(screen.getByText("Services").closest("a")).toHaveAttribute("href", "#/services");
  });

  it.each(["/discovery", "/discovery?job=example"])("keeps Networks active on %s", async (url) => {
    await renderSidebar(url);
    expect(
      await screen.findByRole("link", { name: "Networks" }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("keeps Networks active for the legacy /schedules path", async () => {
    await renderSidebar("/schedules");
    expect(
      await screen.findByRole("link", { name: "Networks" }),
    ).toHaveAttribute("aria-current", "page");
  });

  it("follows in-app navigation, which fires no hashchange", async () => {
    const { router } = await renderSidebar("/hosts");
    expect(await screen.findByRole("link", { name: "Hosts" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    await act(() => router.navigate({ to: "/scans" }));

    await waitFor(() =>
      expect(screen.getByRole("link", { name: "Scans" })).toHaveAttribute(
        "aria-current",
        "page",
      ),
    );
    expect(screen.getByRole("link", { name: "Hosts" })).not.toHaveAttribute(
      "aria-current",
    );
  });

  it("keeps a section active on its nested pages", async () => {
    await renderSidebar("/scans/diff");
    expect(screen.getByRole("link", { name: "Scans" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("has no Discovery or Schedules entries", async () => {
    await renderSidebar();
    expect(screen.queryByText("Discovery")).not.toBeInTheDocument();
    expect(document.querySelector('a[href="#/discovery"]')).toBeNull();
    expect(screen.queryByText("Schedules")).not.toBeInTheDocument();
    expect(document.querySelector('a[href="#/schedules"]')).toBeNull();
  });
});
