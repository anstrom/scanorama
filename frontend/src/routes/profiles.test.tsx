import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { createUrlState } from "../test/url-state";
import { ProfilesPage } from "./profiles";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { expectHighlighted, refetchable, tabTo } from "../test/utils";

// ── Mock hooks ────────────────────────────────────────────────────────────────

const url = createUrlState();
vi.mock("@tanstack/react-router", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-router")>();
  return {
    ...actual,
    useNavigate: () => url.useNavigate(),
    useSearch: () => url.useSearch(),
  };
});

vi.mock("../api/hooks/use-profiles", () => ({
  useProfile: vi.fn(() => ({ data: undefined })),
  useProfiles: vi.fn(),
  useDeleteProfile: vi.fn(),
  useCloneProfile: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useProfileStats: vi.fn(() => ({ data: undefined, isLoading: false })),
}));

vi.mock("../components/profile-form-modal", () => ({
  ProfileFormModal: ({
    onClose,
    initial,
  }: {
    onClose: () => void;
    initial?: { udp_scan?: boolean };
  }) => (
    <div
      role="dialog"
      aria-label="Profile Form"
      data-udp-scan={String(initial?.udp_scan)}
    >
      <button type="button" onClick={onClose}>
        Close profile form
      </button>
    </div>
  ),
}));

vi.mock("../components/column-toggle", () => ({
  ColumnToggle: ({
    columns,
    onToggle,
  }: {
    columns: Array<{ key: string; label: string; alwaysVisible?: boolean }>;
    onToggle: (key: string) => void;
  }) => (
    <div aria-label="column-toggle">
      {columns
        .filter((c) => !c.alwaysVisible)
        .map((c) => (
          <button key={c.key} type="button" onClick={() => onToggle(c.key)}>
            Toggle {c.label}
          </button>
        ))}
    </div>
  ),
}));

import { useCloneProfile, useProfile, useProfiles, useDeleteProfile, useProfileStats } from "../api/hooks/use-profiles";

const mockUseProfiles = vi.mocked(useProfiles);
const mockUseDeleteProfile = vi.mocked(useDeleteProfile);
const mockUseProfileStats = vi.mocked(useProfileStats);

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockProfiles = [
  {
    id: "p1",
    name: "Quick scan",
    scan_type: "connect",
    ports: "22,80,443",
    description: "Fast TCP connect scan",
    usage_count: 4,
    last_used: new Date(Date.now() - 7_200_000).toISOString(),
    created_at: "2024-01-01T00:00:00Z",
    updated_at: new Date(Date.now() - 3_600_000).toISOString(),
  },
  {
    id: "p2",
    name: "Full scan",
    scan_type: "syn",
    ports: "1-65535",
    description: "Comprehensive SYN scan",
    udp_scan: true,
    created_at: "2024-01-02T00:00:00Z",
    updated_at: "2024-06-01T00:00:00Z",
  },
  {
    id: "p3",
    name: "UDP check",
    scan_type: "udp",
    ports: undefined,
    description: undefined,
    created_at: "2024-01-03T00:00:00Z",
    updated_at: undefined,
  },
];

const mockPagination = {
  page: 1,
  page_size: 25,
  total_items: 3,
  total_pages: 1,
};

const idleMutation = {
  mutateAsync: vi.fn(),
  mutate: vi.fn(),
  isPending: false,
  isSuccess: false,
  isError: false,
};

function makeUseProfilesResult(overrides = {}) {
  return {
    data: {
      data: mockProfiles,
      pagination: mockPagination,
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useProfiles>;
}

beforeEach(() => {
  vi.clearAllMocks();
  url.reset();
  resetAuthForTests();
  markSessionKnown();
  mockUseProfiles.mockReturnValue(makeUseProfilesResult());
  vi.mocked(useProfile).mockReturnValue({ data: undefined } as ReturnType<typeof useProfile>);
  mockUseDeleteProfile.mockReturnValue(
    idleMutation as unknown as ReturnType<typeof useDeleteProfile>,
  );
});

// ── Toolbar ───────────────────────────────────────────────────────────────────

describe("ProfilesPage — toolbar", () => {
  it("renders search input with label 'Search by name'", () => {
    render(<ProfilesPage />);
    expect(
      screen.getByRole("textbox", { name: /search by name/i }),
    ).toBeInTheDocument();
  });

  it("renders the Create Profile button", () => {
    render(<ProfilesPage />);
    expect(
      screen.getByRole("button", { name: /create profile/i }),
    ).toBeInTheDocument();
  });
});

// ── Loading state ─────────────────────────────────────────────────────────────

describe("ProfilesPage — loading", () => {
  it("renders >=6 skeleton rows when loading", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<ProfilesPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThanOrEqual(6);
  });

  it("does not show 'No profiles found.' while loading", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ isLoading: true, data: undefined }),
    );
    render(<ProfilesPage />);
    expect(screen.queryByText("No profiles found.")).not.toBeInTheDocument();
  });
});

// ── Empty state ───────────────────────────────────────────────────────────────

describe("ProfilesPage — empty state", () => {
  it("shows 'No profiles found.' when the list is empty", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({
        data: {
          data: [],
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 0,
            total_pages: 0,
          },
        },
      }),
    );
    render(<ProfilesPage />);
    expect(screen.getByText("No profiles found.")).toBeInTheDocument();
  });
});

// ── Table structure ───────────────────────────────────────────────────────────

describe("ProfilesPage — table structure", () => {
  it("renders all column headers", () => {
    render(<ProfilesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Name" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Scan Type" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Ports" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Description" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Updated" }),
    ).toBeInTheDocument();
  });

  it("renders one data row per profile", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    expect(rows).toHaveLength(4);
  });
});

// ── Row data ──────────────────────────────────────────────────────────────────

describe("ProfilesPage — row data", () => {
  it("renders profile names", () => {
    render(<ProfilesPage />);
    expect(screen.getByText("Quick scan")).toBeInTheDocument();
    expect(screen.getByText("Full scan")).toBeInTheDocument();
    expect(screen.getByText("UDP check")).toBeInTheDocument();
  });

  it("renders short scan type labels", () => {
    render(<ProfilesPage />);
    expect(screen.getAllByText("Connect").length).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("SYN")).toBeInTheDocument();
    expect(screen.getByText("UDP")).toBeInTheDocument();
  });

  it("renders ports values", () => {
    render(<ProfilesPage />);
    expect(screen.getByText("22,80,443")).toBeInTheDocument();
    expect(screen.getByText("1-65535")).toBeInTheDocument();
  });

  it("shows em-dash for missing ports", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    expect(cells[2]).toHaveTextContent("\u2014");
  });

  it("shows relative time for updated_at when present", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    // columns: Name(0), Scan Type(1), Ports(2), Description(3), Last Used(4), Updated(5)
    expect(cells[5].textContent).toMatch(/ago|just now/i);
  });

  it("shows Last Used from the list response without a per-row stats request", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[1]).getAllByRole("cell");
    expect(cells[4].textContent).toMatch(/ago/i);
    expect(mockUseProfileStats).not.toHaveBeenCalled();
  });

  it("shows an em-dash in the Last Used cell when a profile has never been used", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    // "Full scan" has no last_used in the list response
    const cells = within(rows[2]).getAllByRole("cell");
    // columns: Name(0), Scan Type(1), Ports(2), Description(3), Last Used(4), Updated(5)
    expect(cells[4]).toHaveTextContent("\u2014");
    expect(cells[4].textContent).not.toMatch(/\\u20/);
  });

  it("renders the search placeholder and label with a real ellipsis", () => {
    render(<ProfilesPage />);
    const input = screen.getByPlaceholderText("Search by name\u2026");
    expect(input).toHaveAttribute("aria-label", "Search by name\u2026");
  });

  it("renders no backslash escape sequences in visible text or attributes", () => {
    const { container } = render(<ProfilesPage />);
    expect(container.textContent ?? "").not.toMatch(/\\u[0-9a-fA-F]{4}/);
    for (const el of Array.from(container.querySelectorAll("*"))) {
      for (const attr of Array.from(el.attributes)) {
        expect(attr.value, `${el.tagName}[${attr.name}]`).not.toMatch(/\\u[0-9a-fA-F]{4}/);
      }
    }
  });

  it("shows em-dash for missing updated_at", () => {
    render(<ProfilesPage />);
    const rows = screen.getAllByRole("row");
    const cells = within(rows[3]).getAllByRole("cell");
    // columns: Name(0), Scan Type(1), Ports(2), Description(3), Last Used(4), Updated(5)
    expect(cells[5]).toHaveTextContent("\u2014");
  });
});

// ── Search ────────────────────────────────────────────────────────────────────

describe("ProfilesPage — search", () => {
  it("asks the API for matching profiles, starting at page 1", async () => {
    mockUseProfiles.mockImplementation((params) =>
      makeUseProfilesResult({
        data: params?.search
          ? {
              // Not among the rows of the unfiltered pages.
              data: [{ ...mockProfiles[0], id: "p60", name: "Zebra printers" }],
              pagination: { page: 1, page_size: 25, total_items: 1, total_pages: 1 },
            }
          : {
              data: mockProfiles,
              pagination: { page: 1, page_size: 25, total_items: 60, total_pages: 3 },
            },
      }),
    );
    render(<ProfilesPage />);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(mockUseProfiles.mock.lastCall?.[0]).toMatchObject({ page: 2 });
    await userEvent.type(screen.getByRole("textbox", { name: /search by name/i }), " zebra ");

    expect(await screen.findByText("Zebra printers")).toBeInTheDocument();
    expect(mockUseProfiles.mock.lastCall?.[0]).toMatchObject({ page: 1, search: "zebra" });
    expect(screen.queryByText("Quick scan")).not.toBeInTheDocument();
  });
});

// ── Pagination ────────────────────────────────────────────────────────────────

describe("ProfilesPage — pagination", () => {
  it("requests the new size from page one and keeps the selector on a single page", async () => {
    mockUseProfiles.mockImplementation((params) => makeUseProfilesResult({
      data: {
        data: mockProfiles,
        pagination: { total_items: 40, total_pages: params?.page_size === 25 ? 2 : 1 },
      },
    }));
    render(<ProfilesPage />);
    await userEvent.click(screen.getByLabelText("Next page"));
    expect(mockUseProfiles.mock.lastCall?.[0]).toMatchObject({ page: 2, page_size: 25 });
    await userEvent.selectOptions(screen.getByLabelText("Rows per page"), "100");
    expect(mockUseProfiles.mock.lastCall?.[0]).toMatchObject({ page: 1, page_size: 100 });
    expect(screen.getByLabelText("Rows per page")).toHaveValue("100");
  });

  it("falls back to the last page when the open page is gone", async () => {
    let totalPages = 2;
    mockUseProfiles.mockImplementation((params) => {
      const page = params?.page ?? 1;
      return makeUseProfilesResult({
        data: {
          data: page <= totalPages ? mockProfiles : [],
          pagination: { page, page_size: 25, total_items: totalPages * 25, total_pages: totalPages },
        },
      });
    });
    const { rerender } = render(<ProfilesPage />);
    await userEvent.click(screen.getByRole("button", { name: /next/i }));
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();

    // The only row of page 2 was deleted.
    totalPages = 1;
    rerender(<ProfilesPage />);
    expect(mockUseProfiles.mock.lastCall?.[0]).toMatchObject({ page: 1 });
    expect(screen.getByText(mockProfiles[0].name)).toBeInTheDocument();
  });

  it("shows pagination when there are multiple pages", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({
        data: {
          data: mockProfiles,
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 60,
            total_pages: 3,
          },
        },
      }),
    );
    render(<ProfilesPage />);
    expect(screen.getByText("Page 1 of 3")).toBeInTheDocument();
  });

  it("does not show pagination when there is only one page", () => {
    render(<ProfilesPage />);
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });

  it("does not show pagination when the list is empty", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({
        data: {
          data: [],
          pagination: {
            page: 1,
            page_size: 25,
            total_items: 0,
            total_pages: 0,
          },
        },
      }),
    );
    render(<ProfilesPage />);
    expect(screen.queryByText(/Page \d+ of \d+/)).not.toBeInTheDocument();
  });
});

// ── Detail panel ──────────────────────────────────────────────────────────────

describe("ProfilesPage — detail panel", () => {
  it("opens the detail panel when a row is clicked", async () => {
    render(<ProfilesPage />);
    const row = screen.getByText("Quick scan").closest("tr")!;
    await userEvent.click(row);
    expect(
      screen.getByRole("dialog", { name: /profile details/i }),
    ).toBeInTheDocument();
  });

  it("shows the profile name in the panel", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    expect(within(panel).getByText("Quick scan")).toBeInTheDocument();
  });

  it("closes the detail panel when the close button is clicked", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    const closeBtn = within(panel).getByRole("button", {
      name: /close panel/i,
    });
    await userEvent.click(closeBtn);
    expect(
      screen.queryByRole("dialog", { name: /profile details/i }),
    ).not.toBeInTheDocument();
  });

  it("shows Edit button in the detail panel", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    expect(
      within(panel).getByRole("button", { name: /edit/i }),
    ).toBeInTheDocument();
  });

  it("opens ProfileFormModal when Edit is clicked", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /edit/i }));
    expect(
      screen.getByRole("dialog", { name: /profile form/i }),
    ).toBeInTheDocument();
  });

  it("preloads udp_scan in the edit modal", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Full scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /edit/i }));
    expect(screen.getByRole("dialog", { name: /profile form/i })).toHaveAttribute(
      "data-udp-scan",
      "true",
    );
  });

  it("shows Delete button then confirm prompt on click", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /profile details/i });
    const deleteBtn = within(panel).getByRole("button", { name: /^delete$/i });
    await userEvent.click(deleteBtn);
    expect(within(panel).getByText("Delete this profile?")).toBeInTheDocument();
  });
});

// ── Add modal ─────────────────────────────────────────────────────────────────

describe("ProfilesPage — add modal", () => {
  it("opens ProfileFormModal when Create Profile is clicked", async () => {
    render(<ProfilesPage />);
    await userEvent.click(
      screen.getByRole("button", { name: /create profile/i }),
    );
    expect(
      screen.getByRole("dialog", { name: /profile form/i }),
    ).toBeInTheDocument();
  });

  it("closes ProfileFormModal when its onClose fires", async () => {
    render(<ProfilesPage />);
    await userEvent.click(
      screen.getByRole("button", { name: /create profile/i }),
    );
    const modal = screen.getByRole("dialog", { name: /profile form/i });
    await userEvent.click(
      within(modal).getByRole("button", { name: /close profile form/i }),
    );
    expect(
      screen.queryByRole("dialog", { name: /profile form/i }),
    ).not.toBeInTheDocument();
  });
});

// ── Table render ──────────────────────────────────────────────────────────────

describe("ProfilesPage — table render", () => {
  it("renders the profiles table", () => {
    render(<ProfilesPage />);
    expect(screen.getByRole("table")).toBeInTheDocument();
  });
});

// ── Column visibility ─────────────────────────────────────────────────────────

describe("ProfilesPage — column visibility", () => {
  it("renders optional columns visible by default", () => {
    render(<ProfilesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Ports" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Description" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("columnheader", { name: "Updated" }),
    ).toBeInTheDocument();
  });

  it("hides the Ports column when its toggle button is clicked", async () => {
    render(<ProfilesPage />);
    expect(
      screen.getByRole("columnheader", { name: "Ports" }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Toggle Ports" }));
    expect(
      screen.queryByRole("columnheader", { name: "Ports" }),
    ).not.toBeInTheDocument();
  });
});

// ── Per role ──────────────────────────────────────────────────────────────────

describe("ProfilesPage per role", () => {
  async function openPanel(name: string) {
    await userEvent.click(screen.getByText(name).closest("tr")!);
    return screen.getByRole("dialog", { name: /profile details/i });
  }

  it("shows a reader no Create Profile, Edit, Clone or Delete", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    render(<ProfilesPage />);
    expect(
      screen.queryByRole("button", { name: /create profile/i }),
    ).not.toBeInTheDocument();
    const panel = await openPanel("Quick scan");
    for (const name of [/^edit$/i, /^clone$/i, /^delete$/i]) {
      expect(
        within(panel).queryByRole("button", { name }),
      ).not.toBeInTheDocument();
    }
  });

  it("shows a reader no Fork on a template", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "readonly" });
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({
        data: {
          data: [{ ...mockProfiles[0], default: true }],
          pagination: mockPagination,
        },
      }),
    );
    render(<ProfilesPage />);
    const panel = await openPanel("Quick scan");
    expect(
      within(panel).queryByRole("button", { name: /fork/i }),
    ).not.toBeInTheDocument();
  });

  it("shows an operator Create Profile, Edit and Clone but no Delete", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "operator" });
    render(<ProfilesPage />);
    expect(
      screen.getByRole("button", { name: /create profile/i }),
    ).toBeInTheDocument();
    const panel = await openPanel("Quick scan");
    expect(within(panel).getByRole("button", { name: /^edit$/i })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /^clone$/i })).toBeInTheDocument();
    expect(
      within(panel).queryByRole("button", { name: /^delete$/i }),
    ).not.toBeInTheDocument();
  });
});

describe("ProfilesPage — open drawer follows the server data", () => {
  const edited = { ...mockProfiles[0], description: "Edited description" };

  async function openFirst() {
    const view = render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    return view;
  }

  it("shows an edit that arrives with the refetched list", async () => {
    const { rerender } = await openFirst();
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: { data: [edited], pagination: mockPagination } }),
    );
    rerender(<ProfilesPage />);

    const drawer = screen.getByRole("dialog", { name: "Profile details" });
    expect(within(drawer).getByText("Edited description")).toBeInTheDocument();
  });

  it("shows an edit to a profile that moved off the current page", async () => {
    const { rerender } = await openFirst();
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: { data: [], pagination: mockPagination } }),
    );
    vi.mocked(useProfile).mockReturnValue({ data: edited } as unknown as ReturnType<typeof useProfile>);
    rerender(<ProfilesPage />);

    const drawer = screen.getByRole("dialog", { name: "Profile details" });
    expect(within(drawer).getByText("Edited description")).toBeInTheDocument();
  });
});

describe("ProfilesPage — linked profile", () => {
  const drawer = () => screen.queryByRole("dialog", { name: "Profile details" });
  const editor = () => screen.queryByRole("dialog", { name: "Profile Form" });

  it("opens the profile in ?profile= that the table does not list", () => {
    vi.mocked(useProfile).mockImplementation(((id?: string) => ({
      data: id === "lab-only" ? { id, name: "Lab only" } : undefined,
    })) as unknown as typeof useProfile);
    render(<ProfilesPage />);
    expect(drawer()).toBeNull();
    act(() => void url.navigate({ to: "/profiles", search: { profile: "lab-only" } }));
    expect(drawer()).toHaveTextContent("Lab only");
  });

  it("writes a clicked profile to the URL, and Back closes it", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    expect(url.search).toEqual({ profile: "p1" });
    act(() => url.back());
    expect(drawer()).toBeNull();
  });

  it("opens a clone in the editor before any query has it, but only once", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    const clone = { ...mockProfiles[0], id: "p1-copy", name: "Quick scan (copy)" };
    vi.mocked(useCloneProfile).mockReturnValue({
      mutateAsync: vi.fn().mockResolvedValue(clone),
      isPending: false,
    } as unknown as ReturnType<typeof useCloneProfile>);
    const { rerender } = render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    await userEvent.click(within(drawer()!).getByRole("button", { name: "Clone" }));
    await userEvent.keyboard("{Enter}");
    expect(url.search).toEqual({ profile: "p1-copy" });
    expect(drawer()).toHaveTextContent("Quick scan (copy)");
    expect(editor()).toBeInTheDocument();

    await userEvent.click(within(editor()!).getByRole("button"));
    act(() => url.back());
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: { data: [clone], pagination: mockPagination } }),
    );
    rerender(<ProfilesPage />);
    act(() => url.forward());
    expect(drawer()).toHaveTextContent("Quick scan (copy)");
    expect(editor()).toBeNull();
  });
});

describe("ProfilesPage — clone that finishes late", () => {
  it("opens neither the clone nor, later, its editor", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    const clone = { ...mockProfiles[0], id: "p1-copy", name: "Quick scan (copy)" };
    let finish: (profile: typeof clone) => void = () => {};
    vi.mocked(useCloneProfile).mockReturnValue({
      mutateAsync: vi.fn(() => new Promise((resolve) => (finish = resolve))),
      isPending: false,
    } as unknown as ReturnType<typeof useCloneProfile>);
    const { rerender } = render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    await userEvent.click(screen.getByRole("button", { name: "Clone" }));
    await userEvent.keyboard("{Enter}");
    act(() => url.back());
    await act(async () => finish(clone));
    expect(screen.queryByRole("dialog")).toBeNull();

    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: { data: [clone], pagination: mockPagination } }),
    );
    rerender(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan (copy)"));
    expect(screen.getByRole("dialog", { name: "Profile details" })).toBeInTheDocument();
    expect(screen.queryByRole("dialog", { name: "Profile Form" })).toBeNull();
  });
});

describe("ProfilesPage — drawer Escape", () => {
  const drawer = () => screen.queryByRole("dialog", { name: "Profile details" });

  it("closes the drawer", async () => {
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    await userEvent.keyboard("{Escape}");

    expect(drawer()).not.toBeInTheDocument();
  });

  it("cancels the clone form first and keeps the drawer", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText("Quick scan"));
    await userEvent.click(screen.getByRole("button", { name: "Clone" }));
    await userEvent.keyboard("{Escape}");

    expect(screen.queryByPlaceholderText("New profile name")).not.toBeInTheDocument();
    expect(drawer()).toBeInTheDocument();
  });
});

describe("ProfilesPage — long port lists", () => {
  it("truncates the Ports cell and keeps the full list in its tooltip", () => {
    const ports = Array.from({ length: 200 }, (_, i) => i + 1).join(",");
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({
        data: { data: [{ ...mockProfiles[0], ports }], pagination: mockPagination },
      }),
    );
    render(<ProfilesPage />);

    const cell = screen.getByTitle(ports);
    expect(cell).toHaveTextContent(ports);
    expect(cell).toHaveClass("truncate", "max-w-48");
  });
});

// ── Failed load ───────────────────────────────────────────────────────────────

describe("ProfilesPage — failed load", () => {
  it("shows an error instead of the empty message", () => {
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: undefined, isError: true }),
    );
    render(<ProfilesPage />);
    expect(screen.getByText("Failed to load profiles.")).toBeInTheDocument();
    expect(screen.queryByText("No profiles found.")).not.toBeInTheDocument();
  });

  it("keeps Previous usable when a later page fails", async () => {
    mockUseProfiles.mockImplementation((params) =>
      (params?.page ?? 1) === 1
        ? makeUseProfilesResult({
            data: {
              data: mockProfiles,
              pagination: { page: 1, page_size: 25, total_items: 50, total_pages: 2 },
            },
          })
        : makeUseProfilesResult({ data: undefined, isError: true }),
    );
    render(<ProfilesPage />);
    await userEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(screen.getByText("Failed to load profiles.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();

    await userEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(screen.getAllByText("Quick scan")[0]).toBeInTheDocument();
    expect(screen.queryByText("Failed to load profiles.")).not.toBeInTheDocument();
  });

  it("keeps the loaded rows when a refetch fails", () => {
    mockUseProfiles.mockReturnValue(makeUseProfilesResult({ isError: true }));
    render(<ProfilesPage />);
    expect(screen.getAllByText("Quick scan").length).toBeGreaterThan(0);
    expect(screen.queryByText("Failed to load profiles.")).not.toBeInTheDocument();
  });
});

describe("ProfilesPage — name of a clone or fork", () => {
  // Astral characters are two UTF-16 units each; the limit counts them as one.
  const wide = "𝔸";

  async function openDialog(profile: (typeof mockProfiles)[number] & { default?: boolean }) {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    const mutateAsync = vi.fn().mockResolvedValue(undefined);
    vi.mocked(useCloneProfile).mockReturnValue({
      mutateAsync,
      isPending: false,
    } as unknown as ReturnType<typeof useCloneProfile>);
    mockUseProfiles.mockReturnValue(
      makeUseProfilesResult({ data: { data: [profile], pagination: mockPagination } }),
    );
    render(<ProfilesPage />);
    await userEvent.click(screen.getByText(profile.name));
    const action = profile.default ? "Fork" : "Clone";
    await userEvent.click(screen.getByRole("button", { name: action }));
    const input = screen.getByPlaceholderText("New profile name");
    // The drawer button that opened the form has the same name.
    const submit = () => within(input.closest("form")!).getByRole("button", { name: action });
    return { input, submit, mutateAsync };
  }

  it("shortens the suggested name of a long source to fit, keeping the suffix", async () => {
    const { input, mutateAsync } = await openDialog({ ...mockProfiles[0], name: wide.repeat(95) });
    const suggested = `${wide.repeat(93)} (copy)`;
    expect(input).toHaveValue(suggested);
    expect(screen.queryByRole("alert")).toBeNull();

    await userEvent.keyboard("{Enter}");
    expect(mutateAsync).toHaveBeenCalledWith({ id: "p1", name: suggested });
  });

  it.each([false, true])("says how long an over-limit name is and sends nothing (template: %s)", async (template) => {
    const { input, submit, mutateAsync } = await openDialog({ ...mockProfiles[0], default: template });
    await userEvent.clear(input);
    await userEvent.click(input);
    await userEvent.paste("a".repeat(101));

    expect(input).toHaveValue("a".repeat(101));
    expect(screen.getByRole("alert")).toHaveTextContent("Name: 101 of 100 characters");
    expect(submit()).toBeDisabled();
    await userEvent.keyboard("{Enter}");
    await userEvent.click(submit());
    fireEvent.submit(input.closest("form")!);
    expect(mutateAsync).not.toHaveBeenCalled();

    await userEvent.type(input, "{Backspace}");
    expect(screen.queryByRole("alert")).toBeNull();
    await userEvent.keyboard("{Enter}");
    expect(mutateAsync).toHaveBeenCalledWith({ id: "p1", name: "a".repeat(100) });
  });
});

// ── Keyboard ──────────────────────────────────────────────────────────────────

describe("ProfilesPage — keyboard", () => {
  const details = { name: "Profile details" };

  it("opens the focused row's details on Enter", async () => {
    const user = userEvent.setup();
    render(<ProfilesPage />);
    const table = screen.getByRole("group", { name: "Profiles table" });
    await tabTo(user, table);
    await user.keyboard("{ArrowDown}{ArrowDown}");
    expectHighlighted(table, 1);
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog", details)).toHaveTextContent("Full scan");
  });

  it("sorts from a header with Enter, opening no row and dropping the highlight", async () => {
    const user = userEvent.setup();
    render(<ProfilesPage />);
    const table = screen.getByRole("group", { name: "Profiles table" });
    await tabTo(user, table);
    await user.keyboard("{ArrowDown}");
    const header = screen.getByRole("columnheader", { name: /^name/i });
    await tabTo(user, header);
    await user.keyboard("{Enter}");
    expect(header).toHaveAttribute("aria-sort", "descending");
    expect(screen.queryByRole("dialog", details)).not.toBeInTheDocument();

    // The row under the old highlight is another one now.
    await user.tab({ shift: true });
    expect(table).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(screen.queryByRole("dialog", details)).not.toBeInTheDocument();
  });
});

it("leaves focus on the table after a delete from the drawer", async () => {
  const user = userEvent.setup();
  const list = refetchable(
    makeUseProfilesResult(),
    makeUseProfilesResult({ data: { data: mockProfiles.slice(1), pagination: mockPagination } }),
  );
  mockUseProfiles.mockImplementation(list.useList);
  render(<ProfilesPage />);
  await user.click(screen.getByText("Quick scan").closest("tr")!);
  const drawer = screen.getByRole("dialog", { name: /profile details/i });
  await user.click(within(drawer).getByRole("button", { name: /delete/i }));

  await user.click(within(drawer).getByRole("button", { name: "Confirm" }));

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  list.arrive();
  expect(screen.queryByText("Quick scan")).not.toBeInTheDocument();
  expect(screen.getByRole("group", { name: "Profiles table" })).toHaveFocus();
});
