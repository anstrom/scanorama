import { createQueryWrapper } from "../../test/utils";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { router } from "../../router";
import { MAIN_SCROLL_ID } from "../../lib/scroll";
import { markAuthRequired, markSessionKnown, resetAuthForTests } from "../../lib/auth";

vi.mock("../../lib/use-ws", () => ({
  useWs: () => ({ manager: null }),
  useWsStatus: () => "connected",
}));
vi.mock("../../api/hooks/use-system", () => ({ useHealth: () => ({}) }));
vi.mock("../../api/hooks/use-groups", () => ({ useGroups: () => ({ data: [] }) }));
vi.mock("../../api/hooks/use-networks", () => ({
  useAllNetworks: () => ({ data: [], isLoading: false }),
  useNetworks: () => ({ data: { data: [], pagination: { page: 1, page_size: 25, total_items: 0, total_pages: 1 } } }),
  useNetwork: () => ({ data: undefined }),
  useGlobalExclusions: () => ({ data: [] }),
  useDeleteExclusion: () => ({}),
}));
vi.mock("../../api/hooks/use-discovery", () => ({
  useDiscoveryJobs: () => ({ data: { data: [], pagination: { page: 1, page_size: 10, total_items: 0, total_pages: 0 } } }),
  useStartDiscovery: () => ({ mutate: vi.fn() }),
  useStopDiscovery: () => ({ mutate: vi.fn() }),
  useRerunDiscovery: () => ({ mutate: vi.fn(), isPending: false }),
}));
vi.mock("../../api/hooks/use-schedules", () => ({
  useSchedules: () => ({ data: { data: [], pagination: { page: 1, page_size: 25, total_items: 0, total_pages: 1 } } }),
  useEnableSchedule: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDisableSchedule: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useDeleteSchedule: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useRunSchedule: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("../../api/hooks/use-scan-diff", () => ({
  useScanDiff: () => ({ data: { entries: [] } }),
}));
vi.mock("../onboarding-wizard", () => ({ OnboardingWizard: () => null }));
vi.mock("../sign-in-modal", () => ({ SignInModal: () => null }));
vi.mock("../theme-toggle", () => ({ ThemeToggle: () => null }));

// SignInModal is mocked, so the session check never runs: say it has answered
// (auth disabled), otherwise the layout holds the page back.
beforeEach(() => {
  resetAuthForTests();
  markSessionKnown();
});

it.each([
  ["/groups", "Groups", "Create group"],
  ["/exclusions", "Exclusions", "Add exclusion"],
  ["/networks", "Networks", "Add network"],
  ["/scans/diff?a=baseline&b=current", "Scan Comparison", "Back to scans"],
])("renders one primary heading on %s", async (url, title, pageText) => {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  // Wait for the real page to mount before counting layout and page headings.
  expect(await screen.findByText(pageText)).toBeVisible();
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(title);
});

it("redirects /schedules to /networks", async () => {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/schedules"] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  expect(await screen.findByText("Add network")).toBeVisible();
  expect(testRouter.state.location.pathname).toBe("/networks");
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Networks");
});

it("keeps hidden text inside the content area's scroll box", async () => {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/groups"] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  // sr-only is absolutely positioned: without a positioned <main> it is laid
  // out against the page, which then scrolls past its content.
  expect(await screen.findByRole("main")).toHaveClass("relative", "overflow-y-auto");
});

it("restores the scroll position of the content area on Back and Forward", async () => {
  // <main> is the element that scrolls, so the router tracks it by id and
  // sends a new page back to its top.
  expect(router.options.scrollRestoration).toBe(true);
  expect(router.options.scrollToTopSelectors).toEqual([
    `[data-scroll-restoration-id="${MAIN_SCROLL_ID}"]`,
  ]);

  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/groups"] }),
  });
  const { container } = render(<RouterProvider router={testRouter} />, {
    wrapper: createQueryWrapper().Wrapper,
  });
  await screen.findByText("Create group");
  expect(container.querySelector("main")).toHaveAttribute(
    "data-scroll-restoration-id",
    MAIN_SCROLL_ID,
  );
});

async function renderNavigation() {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/groups"] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  const menu = await screen.findByRole("button", { name: "Open navigation" });
  // jsdom lacks native dialog methods.
  const drawer = document.querySelector("dialog")!;
  drawer.showModal = () => { drawer.open = true; };
  drawer.close = () => { drawer.open = false; };

  return { menu, drawer };
}

it("opens mobile navigation and dismisses it on backdrop or link clicks", async () => {
  const { menu, drawer } = await renderNavigation();
  expect(drawer.open).toBe(false);
  fireEvent.click(menu);
  expect(screen.getByRole("dialog", { name: "Navigation" })).toBe(drawer);
  fireEvent.click(drawer);
  expect(drawer.open).toBe(false);
  fireEvent.click(menu);
  fireEvent.click(within(drawer).getByRole("link", { name: "Networks" }));
  expect(drawer.open).toBe(false);
});

it("dismisses navigation when sign-in becomes required without navigation", async () => {
  const { menu, drawer } = await renderNavigation();
  fireEvent.click(menu);
  expect(drawer.open).toBe(true);
  act(() => markAuthRequired());
  expect(drawer.open).toBe(false);
});

it("keeps global shortcuts out of the drawer and closes on Escape", async () => {
  const { menu, drawer } = await renderNavigation();
  fireEvent.click(menu);
  const link = within(drawer).getByRole("link", { name: "Networks" });
  for (const keys of [{ key: "?" }, { key: "k", ctrlKey: true }, { key: "k", metaKey: true }]) {
    fireEvent.keyDown(link, keys);
    expect(screen.getAllByRole("dialog")).toEqual([drawer]);
  }
  fireEvent.keyDown(link, { key: "Escape" });
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("offers a keyboard-accessible close button", async () => {
  const { menu, drawer } = await renderNavigation();
  fireEvent.click(menu);
  fireEvent.click(within(drawer).getByRole("button", { name: "Close navigation" }));
  expect(drawer.open).toBe(false);
});
