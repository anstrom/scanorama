import { createQueryWrapper } from "../../test/utils";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { beforeEach, expect, it, vi } from "vitest";
import { router } from "../../router";
import { MAIN_SCROLL_ID } from "../../lib/scroll";
import { markAuthRequired, markSessionKnown, resetAuthForTests } from "../../lib/auth";

const ws = vi.hoisted(() => ({
  manager: null as null | { on: (type: string, fn: (msg: unknown) => void) => () => void },
}));
vi.mock("../../lib/use-ws", () => ({
  useWs: () => ({ manager: ws.manager }),
  useWsStatus: () => "connected",
}));
vi.mock("../../api/hooks/use-system", () => ({ useHealth: () => ({}) }));
vi.mock("../../api/hooks/use-groups", () => ({
  useGroups: () => ({ data: [] }),
  useCreateGroup: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateGroup: () => ({ mutateAsync: vi.fn(), isPending: false }),
}));
vi.mock("../../api/hooks/use-search", () => ({
  useSearch: () => ({ data: undefined, isLoading: false, isError: false }),
}));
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
  ws.manager = null;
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

it.each(["/hosts", "/scans", "/services", "/products"] as const)(
  "restores supported page sizes from %s links and ignores other sizes",
  async (path) => {
    async function readSearch(url: string) {
      const testRouter = createRouter({
        routeTree: router.routeTree,
        history: createMemoryHistory({ initialEntries: [url] }),
      });
      await testRouter.load();
      return testRouter.state.matches.at(-1)?.search;
    }

    expect(await readSearch(`${path}?page=2&size=100`)).toEqual({ page: 2, size: 100 });
    expect(await readSearch(`${path}?page=2&size=75`)).toEqual({ page: 2 });
  },
);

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
  let modal = false;
  drawer.showModal = () => { drawer.open = true; modal = true; };
  drawer.close = () => { drawer.open = false; modal = false; };
  drawer.matches = ((selector: string) =>
    selector === ":modal" ? modal : Element.prototype.matches.call(drawer, selector)) as typeof drawer.matches;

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

it("offers no Collapse in the menu, where the close button would cover the logo", async () => {
  const { menu, drawer } = await renderNavigation();
  fireEvent.click(menu);
  expect(within(drawer).getByText("Scanorama")).toBeInTheDocument();
  expect(within(drawer).queryByRole("button", { name: "Collapse" })).toBeNull();
});

async function renderGroups() {
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/groups"] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  await screen.findByRole("button", { name: "Create group" });
  return { user: userEvent.setup(), location: () => testRouter.state.location.pathname };
}

it("keeps a form and its input when shortcut keys are pressed", async () => {
  const { user, location } = await renderGroups();
  await user.click(screen.getByRole("button", { name: "Create group" }));
  const form = screen.getByRole("dialog");
  const name = within(form).getByPlaceholderText("e.g. Production servers");
  await user.type(name, "Printers");
  act(() => within(form).getByRole("button", { name: "Cancel" }).focus());

  await user.keyboard("gnn?{Control>}k{/Control}");

  expect(location()).toBe("/groups");
  expect(screen.getAllByRole("dialog")).toEqual([form]);
  expect(name).toHaveValue("Printers");
});

it("opens and closes the help and search overlays from the keyboard", async () => {
  const { user, location } = await renderGroups();

  await user.keyboard("?");
  expect(screen.getByRole("dialog", { name: "Keyboard shortcuts" })).toBeInTheDocument();
  await user.keyboard("gn");
  expect(location()).toBe("/groups");
  await user.keyboard("?");
  expect(screen.queryByRole("dialog")).toBeNull();

  await user.keyboard("{Control>}k{/Control}");
  expect(screen.getByRole("dialog", { name: "Search" })).toBeInTheDocument();
  await user.keyboard("{Control>}k{/Control}");
  expect(screen.queryByRole("dialog")).toBeNull();

  await user.keyboard("gn");
  expect(await screen.findByText("Add network")).toBeVisible();
  expect(location()).toBe("/networks");
});

it("keeps focus in the search dialog and returns it on close", async () => {
  const { user } = await renderGroups();
  const opener = screen.getByRole("button", { name: "Create group" });
  act(() => opener.focus());
  await user.keyboard("{Control>}k{/Control}");
  const search = screen.getByRole("dialog", { name: "Search" });

  for (let presses = 0; presses < 6; presses++) {
    await user.tab();
    expect(search).toContainElement(document.activeElement as HTMLElement);
  }
  // Escape works with focus off the search field too.
  act(() => search.focus());
  await user.keyboard("{Escape}");

  expect(screen.queryByRole("dialog")).toBeNull();
  expect(opener).toHaveFocus();
});

// The same button at every width: an icon below lg, a wide field from lg.
it("returns focus from the search dialog to the top bar's search button", async () => {
  const { user } = await renderGroups();
  const button = screen.getByRole("button", { name: "Search hosts, networks, scans" });
  await user.click(button);
  expect(screen.getByRole("dialog", { name: "Search" })).toContainElement(
    document.activeElement as HTMLElement,
  );

  await user.keyboard("{Escape}");

  expect(screen.queryByRole("dialog")).toBeNull();
  expect(button).toHaveFocus();
});

// The API sends a stopped discovery as failed, which is not announced (#2010).
it("announces a completed discovery but not a stopped one", async () => {
  const handlers: ((msg: unknown) => void)[] = [];
  ws.manager = {
    on: (type, fn) => {
      if (type === "discovery_update") handlers.push(fn);
      return () => {};
    },
  };
  const testRouter = createRouter({
    routeTree: router.routeTree,
    history: createMemoryHistory({ initialEntries: ["/groups"] }),
  });
  render(<RouterProvider router={testRouter} />, { wrapper: createQueryWrapper().Wrapper });
  await screen.findByText("Create group");
  const send = (data: object) => act(() => handlers.forEach((fn) => fn({ data })));

  send({ job_id: "a", status: "failed", error: "stopped by user" });
  expect(screen.queryByText(/Discovery completed/)).not.toBeInTheDocument();
  send({ job_id: "b", status: "completed" });
  expect(await screen.findByText(/Discovery completed: no changes/)).toBeInTheDocument();
});
