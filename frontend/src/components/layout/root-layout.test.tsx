import { createQueryWrapper } from "../../test/utils";
import { render, screen } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";
import { expect, it, vi } from "vitest";
import { router } from "../../router";
import { MAIN_SCROLL_ID } from "../../lib/scroll";

vi.mock("../../lib/use-ws", () => ({
  useWs: () => ({ manager: null }),
  useWsStatus: () => "connected",
}));
vi.mock("../../api/hooks/use-system", () => ({ useHealth: () => ({}) }));
vi.mock("../../api/hooks/use-groups", () => ({ useGroups: () => ({ data: [] }) }));
vi.mock("../../api/hooks/use-networks", () => ({
  useGlobalExclusions: () => ({ data: [] }),
  useDeleteExclusion: () => ({}),
}));
vi.mock("../../api/hooks/use-scan-diff", () => ({
  useScanDiff: () => ({ data: { entries: [] } }),
}));
vi.mock("../onboarding-wizard", () => ({ OnboardingWizard: () => null }));
vi.mock("../sign-in-modal", () => ({ SignInModal: () => null }));
vi.mock("../theme-toggle", () => ({ ThemeToggle: () => null }));

it.each([
  ["/groups", "Groups", "Create group"],
  ["/exclusions", "Exclusions", "Add exclusion"],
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
