import { act, fireEvent, render, screen } from "@testing-library/react";
import { RouterContextProvider } from "@tanstack/react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { router } from "../router";
import { CommandPalette } from "./command-palette";
import { useSearch, type SearchResults } from "../api/hooks/use-search";

vi.mock("../api/hooks/use-search", () => ({ useSearch: vi.fn() }));

const ID = "00000000-0000-4000-8000-000000000001";

// The links the API returns, as TestSearchService_ResultURLs checks them.
const RESULTS: SearchResults = {
  results: {
    host: [{ id: ID, label: "a host", url: `/hosts?hostId=${ID}`, type: "host" }],
    network: [{ id: ID, label: "a network", url: `/networks?network=${ID}`, type: "network" }],
    scan: [{ id: ID, label: "a scan", url: `/scans?scan=${ID}`, type: "scan" }],
    profile: [
      { id: "lab-r&d", label: "a profile", url: "/profiles?profile=lab-r%26d", type: "profile" },
      { id: "2024", label: "a numeric profile", url: "/profiles?profile=2024", type: "profile" },
    ],
  },
  total: 5,
};

describe("CommandPalette links in the app's routes", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.mocked(useSearch).mockReturnValue({
      data: RESULTS,
      isLoading: false,
    } as ReturnType<typeof useSearch>);
  });

  it("does not search for one character outside the BMP", () => {
    render(
      <RouterContextProvider router={router}>
        <CommandPalette onClose={vi.fn()} />
      </RouterContextProvider>,
    );
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "😀" } });
    expect(screen.queryByText("a host")).not.toBeInTheDocument();
    expect(screen.getByText("Type to search…")).toBeInTheDocument();
  });

  it.each([
    ["a host", "/hosts", { hostId: ID }],
    ["a network", "/networks", { network: ID }],
    ["a scan", "/scans", { scan: ID }],
    ["a profile", "/profiles", { profile: "lab-r&d" }],
    ["a numeric profile", "/profiles", { profile: "2024" }],
  ])("opens %s", async (label, routeId, search) => {
    render(
      <RouterContextProvider router={router}>
        <CommandPalette onClose={vi.fn()} />
      </RouterContextProvider>,
    );
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "a " } });
    fireEvent.click(screen.getByText(label));
    await act(() => router.load());

    const match = router.state.matches.at(-1);
    expect(match?.routeId).toBe(routeId);
    expect(match?.search).toEqual(search);
  });
});
