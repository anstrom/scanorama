import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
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
vi.mock("../../api/client", () => import("../../test/api"));
vi.mock("../theme-toggle", () => ({ ThemeToggle: () => null }));

import { apiFetch } from "../../api/client";
import { api } from "../../test/api";
import { SESSION_CHECK_RETRY_MS, signIn, signOut } from "../../api/session";
import { RATE_LIMIT_RETRY_MS, createQueryClient } from "../../api/query-client";
import { useGroups } from "../../api/hooks/use-groups";
import { getAuthState, markAuthRequired, markSignedIn, resetAuthForTests } from "../../lib/auth";
import { useCan } from "../../lib/permissions";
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
  mockApiFetch.mockImplementation(() => groupsResponse());
}

// Makes the first /auth/session request fail like an unreachable server; every
// later request gets whatever stubApi() set up.
function failSessionCheckOnce() {
  const stubbed = mockGet.getMockImplementation()!;
  let failed = false;
  mockGet.mockImplementation(((path: string, ...rest: unknown[]) => {
    if (path === SESSION && !failed) {
      failed = true;
      return Promise.reject(new TypeError("Failed to fetch"));
    }
    return (stubbed as (...a: unknown[]) => unknown)(path, ...rest);
  }) as never);
}

// useGroups() reads { groups, total } from the raw fetch.
function groupsResponse() {
  return Promise.resolve(
    new Response(JSON.stringify({ groups: [], total: 0 }), { status: 200 }),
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

// A page that queries as soon as it mounts, like the home page does.
function Probe() {
  useGroups();
  const canScan = useCan("POST", "/scans");
  return (
    <>
      <p>probe page</p>
      {canScan && <button>Start scan</button>}
    </>
  );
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
  const client = createQueryClient();
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return client;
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
    // Flush pending effects and timers, so a query that was going to fire has.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 0));
    });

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

  it("security fix: shows only the current API key name in the top bar", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    vi.mocked(api.POST).mockResolvedValue({ response: new Response() } as never);
    vi.mocked(api.DELETE).mockResolvedValue({ response: new Response() } as never);
    renderLayout();
    await screen.findByRole("dialog");

    const session = (name: string) => ({
      data: { auth_enabled: true, authenticated: true, user: { display_name: name, auth_method: "api_key" } },
      response: new Response(),
    });
    let answerA!: (value: unknown) => void;
    mockGet.mockReturnValueOnce(new Promise((r) => (answerA = r)) as never);
    await act(async () => { await signIn("test-key-a", false); });
    await act(async () => { await signOut(); });
    expect(screen.getByText("Sign-in required")).toBeInTheDocument();

    mockGet.mockResolvedValueOnce(session("test-b") as never);
    await act(async () => { await signIn("test-key-b", false); });
    expect(screen.getByText("test-b")).toBeInTheDocument();
    await act(async () => answerA(session("test-a")));
    expect(screen.queryByText("test-a")).not.toBeInTheDocument();
    expect(screen.getByText("test-b")).toBeInTheDocument();

    let finish!: (value: unknown) => void;
    vi.mocked(api.DELETE).mockReturnValueOnce(new Promise((r) => (finish = r)) as never);
    let pending!: ReturnType<typeof signOut>;
    act(() => { pending = signOut(); });
    expect(screen.queryByText("test-b")).not.toBeInTheDocument();
    await act(async () => {
      finish({ response: new Response(null, { status: 204 }) });
      await pending;
    });
    expect(screen.queryByText("test-b")).not.toBeInTheDocument();
    expect(screen.getByText("Sign-in required")).toBeInTheDocument();
  });

  it("security fix: keeps a role returned during sign-out if DELETE cannot reach the server", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    vi.mocked(api.POST).mockResolvedValueOnce({ response: new Response() } as never);
    renderLayout();
    await screen.findByRole("dialog");

    let answer!: (value: unknown) => void;
    mockGet.mockReturnValueOnce(new Promise((r) => (answer = r)) as never);
    await act(async () => { await signIn("test-key-a", false); });
    expect(screen.queryByText("Start scan")).not.toBeInTheDocument();

    let fail!: (error: Error) => void;
    vi.mocked(api.DELETE).mockReturnValueOnce(new Promise((_, reject) => (fail = reject)) as never);
    let pending!: ReturnType<typeof signOut>;
    act(() => { pending = signOut(); });
    const user = { display_name: "test-reader", auth_method: "oidc", role: "readonly" };
    await act(async () => answer({
      data: { auth_enabled: true, authenticated: true, user },
      response: new Response(),
    }));
    expect(getAuthState().user).toBeUndefined();
    expect(screen.queryByText("test-reader")).not.toBeInTheDocument();
    expect(screen.queryByText("Start scan")).not.toBeInTheDocument();

    await act(async () => {
      fail(new TypeError("unreachable"));
      expect(await pending).toMatchObject({ ok: false, signedOut: false });
    });
    expect(getAuthState()).toMatchObject({ signedIn: true, authRequired: false, user });
    expect(screen.getByText("test-reader")).toBeInTheDocument();
    expect(screen.getByText("Reader")).toBeInTheDocument();
    expect(screen.queryByText("Start scan")).not.toBeInTheDocument();
  });

  it("runs the page's queries once the user is signed in", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    renderLayout();
    await screen.findByRole("dialog");
    expect(protectedRequests()).toEqual([]);

    act(() => markSignedIn({ display_name: "ada" }));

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

  it.each(["401", "sign-out", "user change"])("clears private queries on %s outside the sidebar", async (event) => {
    stubApi({ auth_enabled: true, authenticated: true });
    const client = renderLayout();
    await screen.findByText("probe page");
    client.setQueryData(["local-rules"], { revision: "sample-revision" });
    if (event === "user change") act(() => markSignedIn());
    else if (event === "401") act(() => markAuthRequired());
    else {
      vi.mocked(api.DELETE).mockResolvedValueOnce({ response: new Response() } as never);
      await act(async () => { await signOut(); });
    }
    expect(getAuthState().authRequired).toBe(event !== "user change");
    expect(client.getQueryData(["local-rules"])).toBeUndefined();
  });

  it("keeps the page mounted when a later 401 opens the sign-in prompt", async () => {
    stubApi({ auth_enabled: true, authenticated: true, user: { display_name: "ada" } });
    renderLayout();
    expect(await screen.findByText("probe page")).toBeInTheDocument();

    act(() => markAuthRequired());

    expect(await screen.findByLabelText(/api key/i)).toBeInTheDocument();
    expect(screen.getByText("probe page")).toBeInTheDocument();
  });

  it("holds the page back and offers a retry when the session check cannot reach the server", async () => {
    mockGet.mockRejectedValue(new TypeError("Failed to fetch"));
    mockApiFetch.mockImplementation(() => groupsResponse());
    renderLayout();

    expect(
      await screen.findByText(/unable to reach the server to verify your session/i),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByText("probe page")).not.toBeInTheDocument();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(protectedRequests()).toEqual([]);
  });

  it("shows the same recoverable message when the session check answers with a server error", async () => {
    mockGet.mockResolvedValue({
      data: undefined,
      error: { message: "boom" },
      response: new Response(null, { status: 500 }),
    } as never);
    mockApiFetch.mockImplementation(() => groupsResponse());
    renderLayout();

    expect(await screen.findByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(protectedRequests()).toEqual([]);
  });

  it("says that it is waiting while the session check is rate limited, then opens the page", async () => {
    stubApi({ auth_enabled: false, authenticated: false });
    const answer = mockGet.getMockImplementation()!;
    let limited = true;
    mockGet.mockImplementation(((path: string) =>
      path === SESSION && limited
        ? Promise.resolve({ error: {}, response: new Response(null, { status: 429 }) })
        : (answer as (p: string) => unknown)(path)) as never);
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      renderLayout();
      expect(await screen.findByText("Waiting for the server")).toBeInTheDocument();
      expect(protectedRequests()).toEqual([]);

      limited = false;
      await act(() => vi.advanceTimersByTimeAsync(RATE_LIMIT_RETRY_MS));
      expect(await screen.findByText("probe page")).toBeInTheDocument();
      expect(screen.queryByText("Waiting for the server")).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  describe("when the server's database is down on load", () => {
    beforeEach(() => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("keeps checking and shows the page without a sign-in once it is back", async () => {
      stubApi({ auth_enabled: true, authenticated: true, user: { display_name: "ada" } });
      const stubbed = mockGet.getMockImplementation()!;
      let down = true;
      mockGet.mockImplementation(((path: string, ...rest: unknown[]) => {
        if (path === SESSION && down) {
          return Promise.resolve({
            data: undefined,
            error: { message: "the database is not available" },
            response: new Response(null, { status: 503 }),
          });
        }
        return (stubbed as (...a: unknown[]) => unknown)(path, ...rest);
      }) as never);
      renderLayout();
      await screen.findByRole("button", { name: "Retry" });

      // Still down at the first repeat: neither the page nor the prompt opens.
      const checks = () => requestedPaths().filter((p) => p === SESSION).length;
      const before = checks();
      await act(() => vi.advanceTimersByTimeAsync(SESSION_CHECK_RETRY_MS));
      expect(checks()).toBeGreaterThan(before);
      expect(screen.queryByText("probe page")).not.toBeInTheDocument();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

      down = false;
      await act(() => vi.advanceTimersByTimeAsync(SESSION_CHECK_RETRY_MS));
      expect(await screen.findByText("probe page")).toBeInTheDocument();
      expect(screen.queryByLabelText(/api key/i)).not.toBeInTheDocument();

      // Answered: the check stops repeating.
      const after = checks();
      await act(() => vi.advanceTimersByTimeAsync(3 * SESSION_CHECK_RETRY_MS));
      expect(checks()).toBe(after);
    });

    it("does not start a second check when Retry is clicked during one", async () => {
      stubApi({ auth_enabled: true, authenticated: true, user: { display_name: "ada" } });
      const stubbed = mockGet.getMockImplementation()!;
      failSessionCheckOnce();
      renderLayout();
      const button = await screen.findByRole("button", { name: "Retry" });

      // The automatic check starts and stays unanswered.
      let answer!: () => void;
      mockGet.mockImplementation(((path: string, ...rest: unknown[]) => {
        const reply = () => (stubbed as (...a: unknown[]) => unknown)(path, ...rest);
        if (path !== SESSION) return reply();
        return new Promise((resolve) => (answer = () => resolve(reply())));
      }) as never);
      const checks = () => requestedPaths().filter((p) => p === SESSION).length;
      const before = checks();
      await act(() => vi.advanceTimersByTimeAsync(SESSION_CHECK_RETRY_MS));
      expect(checks()).toBe(before + 1);

      fireEvent.click(button);
      await act(() => vi.advanceTimersByTimeAsync(0));
      expect(checks()).toBe(before + 1);

      await act(async () => answer());
      expect(await screen.findByText("probe page")).toBeInTheDocument();
    });
  });

  it("recovers when Retry reaches the server and auth is disabled", async () => {
    stubApi({ auth_enabled: false, authenticated: false });
    failSessionCheckOnce();
    renderLayout();

    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));

    expect(await screen.findByText("probe page")).toBeInTheDocument();
    expect(
      screen.queryByText(/unable to reach the server/i),
    ).not.toBeInTheDocument();
    await waitFor(() => expect(requestedGroups()).toBe(true));
  });

  it("opens the sign-in prompt when Retry finds auth on and no session", async () => {
    stubApi({ auth_enabled: true, authenticated: false });
    failSessionCheckOnce();
    renderLayout();

    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));

    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByText("probe page")).not.toBeInTheDocument();
    expect(protectedRequests()).toEqual([]);
  });
});
