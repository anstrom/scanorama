import { render, act, type RenderOptions } from "@testing-library/react";
import { ToastProvider } from "../components/toast-provider";
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  createRoute,
  RouterProvider,
  Outlet,
} from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, act as actHook } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { useSyncExternalStore, type ReactNode } from "react";
import { expect } from "vitest";

export function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => { resolve = res; });
  return { promise, resolve };
}

/**
 * Creates a fresh QueryClient for each test — no retries, no caching,
 * so tests are isolated and failures surface immediately.
 */
export function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0 },
      mutations: { retry: false },
    },
  });
}

/**
 * Wrapper that provides a QueryClient context. Pass to renderHook's `wrapper`
 * option, or use renderHookWithQuery below.
 */
export function createQueryWrapper() {
  const queryClient = createTestQueryClient();
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
  }
  return { Wrapper, queryClient };
}

/**
 * Renders a hook inside a QueryClientProvider. Returns the renderHook result
 * plus the queryClient so tests can inspect cache state if needed.
 */
export function renderHookWithQuery<T>(hook: () => T) {
  const { Wrapper, queryClient } = createQueryWrapper();
  const result = renderHook(hook, { wrapper: Wrapper });
  return { ...result, queryClient, actHook };
}

/**
 * Wraps the given UI in a minimal TanStack Router context so that any
 * component that calls useRouter / Link / etc. does not throw
 * "useRouter must be used inside a RouterProvider".
 *
 * The UI is the page at `path`, for a component that navigates to its own route.
 *
 * Returns a promise so callers can await the fully-rendered output after
 * the router's async initialisation (Transitioner) has completed.
 */
export async function renderWithRouter(
  ui: ReactNode,
  { path = "/", ...options }: Omit<RenderOptions, "wrapper"> & { path?: string } = {},
) {
  const rootRoute = createRootRoute({ component: Outlet });
  const indexRoute = createRoute({
    getParentRoute: () => rootRoute,
    path,
    component: () => <>{ui}</>,
  });

  const router = createRouter({
    routeTree: rootRoute.addChildren([indexRoute]),
    history: createMemoryHistory({ initialEntries: [path] }),
  });

  let result!: ReturnType<typeof render>;

  await act(async () => {
    result = render(
      <ToastProvider>
        <RouterProvider router={router} />
      </ToastProvider>,
      options,
    );
  });

  return result;
}

/**
 * A mocked list hook whose refetch arrives when the test calls arrive(), such
 * as after the drawer that started a delete has closed.
 */
export function refetchable<T>(before: T, after: T) {
  let current = before;
  const listeners = new Set<() => void>();
  function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  }
  return {
    useList: () => useSyncExternalStore(subscribe, () => current),
    arrive: () =>
      act(() => {
        current = after;
        listeners.forEach((listener) => listener());
      }),
  };
}

/** Presses Tab until `element` has focus, which shows the keyboard can reach it. */
export async function tabTo(user: UserEvent, element: Element) {
  for (let presses = 0; presses < 200 && document.activeElement !== element; presses++) {
    await user.tab();
  }
  expect(element).toHaveFocus();
}

/** Asserts the keyboard highlight is on body row `index`, as a screen reader is told. */
export function expectHighlighted(table: HTMLElement, index: number) {
  const row = table.querySelectorAll("tbody tr")[index]!;
  expect(row).toHaveAttribute("aria-current", "true");
  expect(table).toHaveAttribute("aria-activedescendant", row.id);
}
