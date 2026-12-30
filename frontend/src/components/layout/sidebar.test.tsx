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

vi.mock("../../api/client", () => ({
  API_BASE_URL: "/api/v1",
  api: { DELETE: vi.fn() },
}));

const mockToastError = vi.fn();
vi.mock("../toast-provider", () => ({
  useToast: () => ({ toast: { success: vi.fn(), error: mockToastError } }),
}));

import { api } from "../../api/client";
import { useSessionCache } from "../../api/query-client";
import { Sidebar } from "./sidebar";
import { authGeneration, getAuthState, markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { createTestQueryClient } from "../../test/utils";

const mockDelete = vi.mocked(api.DELETE);
const reply = (status: number) => ({ response: new Response(null, { status }) }) as never;

function holdDelete() {
  let finish!: (value: unknown) => void;
  mockDelete.mockReturnValueOnce(new Promise((resolve) => (finish = resolve)) as never);
  return () => act(async () => finish(reply(204)));
}

// The sidebar reads the router's location, so it renders inside a memory
// router with stub routes for the pages it links to.
async function renderSidebar(url = "/") {
  const queryClient = createTestQueryClient();
  const clear = vi.spyOn(queryClient, "clear");
  const rootRoute = createRootRoute({
    component: function Layout() {
      useSessionCache();
      return (<>
        <Sidebar />
        <Outlet />
      </>);
    },
  });
  const paths = ["/", "/hosts", "/scans", "/scans/diff", "/networks", "/discovery", "/schedules", "/services",
    "/services/web", "/services/ssh", "/services/certificates"];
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
  return { clear, router, queryClient };
}

describe("Sidebar sign-out", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockDelete.mockResolvedValue(reply(204));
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
    expect(mockDelete).toHaveBeenCalledWith("/auth/session");
  });

  it("warns and still clears data when the server could not end the session", async () => {
    mockDelete.mockResolvedValue(reply(500));
    act(() => markSignedIn());
    const { clear } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith(expect.stringContaining("Signed out")));
    expect(clear).toHaveBeenCalled();
  });

  it("warns and keeps data when the server is unreachable", async () => {
    mockDelete.mockRejectedValue(new TypeError("unreachable"));
    act(() => markSignedIn());
    const { clear } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith(expect.stringContaining("still signed in")));
    expect(clear).not.toHaveBeenCalled();
  });

  it("security fix: clears the cache when a poll gets 401 before DELETE finishes", async () => {
    const finish = holdDelete();
    markSignedIn();
    const { queryClient, clear } = await renderSidebar();
    queryClient.setQueryData(["hosts"], ["test-a"]);
    fireEvent.click(screen.getByText("Sign out"));
    act(() => markAuthRequired(authGeneration()));
    expect(getAuthState().authRequired).toBe(true);
    expect(queryClient.getQueryData(["hosts"])).toBeUndefined();
    act(() => markSignedIn({ display_name: "test-b" }));
    queryClient.setQueryData(["hosts"], ["test-b"]);
    await finish();
    expect(queryClient.getQueryData(["hosts"])).toEqual(["test-b"]);
    expect(clear).toHaveBeenCalledTimes(1);
    expect(mockToastError).not.toHaveBeenCalled();
  });

  it("security fix: keeps the new session's cache when an earlier sign-out finishes", async () => {
    const finish = holdDelete();
    markSignedIn();
    const { queryClient } = await renderSidebar();
    fireEvent.click(screen.getByText("Sign out"));
    act(() => markSignedIn({ display_name: "test-b" }));
    queryClient.setQueryData(["hosts"], ["test-b"]);
    await finish();
    expect(queryClient.getQueryData(["hosts"])).toEqual(["test-b"]);
    expect(mockToastError).not.toHaveBeenCalled();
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

it("keeps the report links accessible when collapsed and marks only the current page", async () => {
  const { router } = await renderSidebar("/services");
  expect(screen.getByRole("link", { name: "Services" })).toHaveAttribute("aria-current", "page");
  fireEvent.click(screen.getByRole("button", { name: "Collapse" }));
  for (const [label, path] of [["Web servers", "web"], ["SSH", "ssh"], ["Certificates", "certificates"]]) {
    expect(screen.getByRole("link", { name: label })).toHaveAttribute("href", "#/services/" + path);
  }
  await act(async () => { await router.navigate({ to: "/services/ssh" }); });
  expect(screen.getByRole("link", { current: "page" })).toHaveAccessibleName("SSH");
  await act(async () => { await router.navigate({ to: "/hosts" }); });
  expect(screen.queryByRole("group", { name: "Service reports" })).toBeNull();
});
