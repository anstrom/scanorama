import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";

// The real session check, sign-in prompt, onboarding wizard and top bar run
// against a stubbed API, so the test sees every request the layout causes.
vi.mock("../../api/client", () => ({
  API_BASE_URL: "/api/v1",
  api: { GET: vi.fn(), POST: vi.fn(), DELETE: vi.fn() },
  apiFetch: vi.fn(),
}));
vi.mock("../theme-toggle", () => ({ ThemeToggle: () => null }));

import { api, apiFetch } from "../../api/client";
import { createQueryClient } from "../../api/query-client";
import { useGroups } from "../../api/hooks/use-groups";
import { markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { RootLayout } from "./root-layout";

const mockGet = vi.mocked(api.GET);
const mockApiFetch = vi.mocked(apiFetch);

const SESSION = "/auth/session";
// Reachable without credentials, so they run even when signed out.
const PUBLIC_PATHS = [SESSION, "/health", "/version"];

const page = (items: unknown[] = []) => ({
  data: { data: items, pagination: { page: 1, page_size: 25, total_items: 0, total_pages: 0 } },
  error: undefined,
  response: new Response(null, { status: 200 }),
});

function stubApi(session: Record<string, unknown>) {
  mockGet.mockImplementation(((path: string) => {
    if (path === SESSION) {
      return Promise.resolve({
        data: session,
        error: undefined,
        response: new Response(null, { status: 200 }),
      });
    }
    if (path === "/health") {
      return Promise.resolve({ ...page(), data: { status: "healthy" } });
    }
    return Promise.resolve(page());
  }) as never);
  mockApiFetch.mockImplementation(() =>
    Promise.resolve(new Response("[]", { status: 200 })),
  );
}

function requestedPaths(): string[] {
  const typed = mockGet.mock.calls.map((c) => c[0] as string);
  const raw = mockApiFetch.mock.calls.map((c) => c[0] as string);
  return [...typed, ...raw];
}

function requestedGroups(): boolean {
  return requestedPaths().some((p) => p.endsWith("/groups"));
}

function protectedRequests(): string[] {
  return requestedPaths().filter((p) => !PUBLIC_PATHS.includes(p));
}

// A page that queries as soon as it mounts, like the dashboard does.
function Probe() {
  useGroups();
  return <p>probe page</p>;
}

function renderLayout() {
  const rootRoute = createRootRoute({ component: RootLayout });
  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/",
    component: Probe,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([indexRoute]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  render(
    <QueryClientProvider client={createQueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
}

// Node's experimental global localStorage shadows jsdom's and is unusable; the
// onboarding wizard reads it, so give it a working in-memory one.
function memoryStorage(): Storage {
  const store = new Map<string, string>();
  return {
    getItem: (k) => store.get(k) ?? null,
    setItem: (k, v) => void store.set(k, v),
    removeItem: (k) => void store.delete(k),
    clear: () => store.clear(),
    get length() {
      return store.size;
    },
    key: (i) => [...store.keys()][i] ?? null,
  };
}

describe("RootLayout authentication gate", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetAuthForTests();
    vi.stubGlobal("localStorage", memoryStorage());
  });

  it("fires no protected request while signed out behind the sign-in prompt", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    renderLayout();

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    // Let any effect that was going to fire a query do so.
    await new Promise((r) => setTimeout(r, 50));

    expect(screen.queryByText("probe page")).not.toBeInTheDocument();
    expect(protectedRequests()).toEqual([]);
  });

  it("shows sign-in required, not Offline, in the header while signed out", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    renderLayout();

    await screen.findByRole("dialog");
    expect(screen.getByText("Sign-in required")).toBeInTheDocument();
    expect(screen.queryByText("Offline")).not.toBeInTheDocument();
  });

  it("runs the page's queries once the user is signed in", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    renderLayout();
    await screen.findByRole("dialog");
    expect(protectedRequests()).toEqual([]);

    markSignedIn({ display_name: "ada" });

    expect(await screen.findByText("probe page")).toBeInTheDocument();
    await waitFor(() => expect(requestedGroups()).toBe(true));
    expect(screen.queryByLabelText(/api key/i)).not.toBeInTheDocument();
  });

  it("runs the page's queries right away when this browser already has a session", async () => {
    stubApi({
      auth_enabled: true,
      authenticated: true,
      user: { display_name: "ada", auth_method: "api_key" },
    });
    renderLayout();

    expect(await screen.findByText("probe page")).toBeInTheDocument();
    await waitFor(() => expect(requestedGroups()).toBe(true));
    expect(screen.queryByLabelText(/api key/i)).not.toBeInTheDocument();
  });

  it("runs the page's queries when auth is disabled", async () => {
    stubApi({ auth_enabled: false, authenticated: false });
    renderLayout();

    expect(await screen.findByText("probe page")).toBeInTheDocument();
    await waitFor(() => expect(requestedGroups()).toBe(true));
    expect(screen.queryByLabelText(/api key/i)).not.toBeInTheDocument();
    expect(screen.queryByText("Sign-in required")).not.toBeInTheDocument();
  });

  it("keeps the page mounted when a later 401 opens the sign-in prompt", async () => {
    stubApi({ auth_enabled: true, authenticated: true, user: { display_name: "ada" } });
    renderLayout();
    expect(await screen.findByText("probe page")).toBeInTheDocument();

    markAuthRequired();

    expect(await screen.findByLabelText(/api key/i)).toBeInTheDocument();
    expect(screen.getByText("probe page")).toBeInTheDocument();
  });

  it("still shows the page when the session check cannot reach the server", async () => {
    mockGet.mockRejectedValue(new TypeError("Failed to fetch"));
    mockApiFetch.mockResolvedValue(new Response("[]", { status: 200 }));
    renderLayout();

    // Errors from the page's own requests are more useful than a blank screen.
    expect(await screen.findByText("probe page")).toBeInTheDocument();
  });
});
