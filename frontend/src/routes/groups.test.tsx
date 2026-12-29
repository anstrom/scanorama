import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expectTablePagination } from "../test/pagination";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { GroupsPage } from "./groups";
import { markSessionKnown, markSignedIn, resetAuthForTests } from "../lib/auth";
import { expectHighlighted, refetchable, tabTo } from "../test/utils";

// ── Mock hooks ────────────────────────────────────────────────────────────────

vi.mock("../api/hooks/use-groups", () => ({
  useGroups: vi.fn(),
  useGroupMembers: vi.fn(),
  useCreateGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useUpdateGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useDeleteGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
  useRemoveHostsFromGroup: vi.fn(() => ({ mutateAsync: vi.fn(), isPending: false })),
}));

vi.mock("../components/toast-provider", () => ({
  useToast: () => ({
    toast: { success: vi.fn(), error: vi.fn() },
  }),
}));

import {
  useGroups,
  useGroupMembers,
  useUpdateGroup,
} from "../api/hooks/use-groups";

const mockUseGroups = vi.mocked(useGroups);
const mockUseGroupMembers = vi.mocked(useGroupMembers);

// ── Fixtures ──────────────────────────────────────────────────────────────────

const mockGroups = [
  {
    id: "g1",
    name: "Production",
    description: "Production hosts",
    color: "#ef4444",
    member_count: 5,
    created_at: "2024-01-01T00:00:00Z",
    updated_at: new Date(Date.now() - 3_600_000).toISOString(),
  },
  {
    id: "g2",
    name: "Development",
    description: undefined,
    color: "#22c55e",
    member_count: 3,
    created_at: "2024-01-02T00:00:00Z",
    updated_at: "2024-06-01T00:00:00Z",
  },
];

const mockMembers = [
  {
    id: "h1",
    ip_address: "192.168.1.1",
    hostname: "old.example.test",
    display_name: "server-1",
    display_name_source: "ptr",
    status: "up",
    tags: ["web"],
    last_seen: new Date(Date.now() - 60_000).toISOString(),
  },
  {
    id: "h2",
    ip_address: "192.168.1.2",
    hostname: undefined,
    display_name: "192.168.1.2",
    display_name_source: "ip",
    status: "down",
    tags: [],
    last_seen: "2024-06-01T00:00:00Z",
  },
];

function makeUseGroupsResult(overrides = {}) {
  return {
    data: mockGroups,
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useGroups>;
}

function makeUseGroupMembersResult(overrides = {}) {
  return {
    data: {
      data: mockMembers,
      pagination: { total_pages: 1, total: 2 },
    },
    isLoading: false,
    ...overrides,
  } as unknown as ReturnType<typeof useGroupMembers>;
}

beforeEach(() => {
  vi.clearAllMocks();
  resetAuthForTests();
  markSessionKnown();
  mockUseGroups.mockReturnValue(makeUseGroupsResult());
  mockUseGroupMembers.mockReturnValue(makeUseGroupMembersResult());
});

// ── Toolbar ───────────────────────────────────────────────────────────────────

describe("GroupsPage — toolbar", () => {
  it("pages the filtered groups and searches from the first page", async () => {
    const data = Array.from({ length: 32 }, (_, i) => ({
      ...mockGroups[0], id: String(i), name: "Group " + i,
    }));
    mockUseGroups.mockReturnValue(makeUseGroupsResult({ data }));
    render(<GroupsPage />);
    await expectTablePagination(data.length);
    await userEvent.click(screen.getByLabelText("Next page"));
    await userEvent.type(screen.getByLabelText("Search groups"), "Group 1");
    expect(screen.getByText("Group 1")).toBeVisible();
    expect(screen.queryByLabelText("Next page")).toBeNull();
  });

  it("renders search input", () => {
    render(<GroupsPage />);
    expect(screen.getByRole("textbox", { name: /search groups/i })).toBeInTheDocument();
  });

  it("renders the Create group button", () => {
    render(<GroupsPage />);
    expect(screen.getByRole("button", { name: /create group/i })).toBeInTheDocument();
  });
});

// ── Loading state ─────────────────────────────────────────────────────────────

describe("GroupsPage — loading", () => {
  it("renders skeleton rows when loading", () => {
    mockUseGroups.mockReturnValue(
      makeUseGroupsResult({ isLoading: true, data: undefined }),
    );
    const { container } = render(<GroupsPage />);
    const skeletons = container.querySelectorAll(".animate-pulse");
    expect(skeletons.length).toBeGreaterThanOrEqual(4);
  });
});

// ── Empty state ───────────────────────────────────────────────────────────────

describe("GroupsPage — empty state", () => {
  it("shows 'No groups found.' when list is empty", () => {
    mockUseGroups.mockReturnValue(makeUseGroupsResult({ data: [] }));
    render(<GroupsPage />);
    expect(screen.getByText("No groups found.")).toBeInTheDocument();
  });
});

// ── Table ─────────────────────────────────────────────────────────────────────

describe("GroupsPage — table", () => {
  it("renders all column headers", () => {
    render(<GroupsPage />);
    expect(screen.getByRole("columnheader", { name: "Name" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Description" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Members" })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Updated" })).toBeInTheDocument();
  });

  it("renders group names", () => {
    render(<GroupsPage />);
    expect(screen.getByText("Production")).toBeInTheDocument();
    expect(screen.getByText("Development")).toBeInTheDocument();
  });

  it("renders member counts", () => {
    render(<GroupsPage />);
    expect(screen.getByText("5")).toBeInTheDocument();
    expect(screen.getByText("3")).toBeInTheDocument();
  });

  it("renders one row per group plus header", () => {
    render(<GroupsPage />);
    expect(screen.getAllByRole("row")).toHaveLength(3);
  });
});

// ── Search ────────────────────────────────────────────────────────────────────

describe("GroupsPage — search", () => {
  it("filters groups by name", async () => {
    render(<GroupsPage />);
    await userEvent.type(screen.getByRole("textbox", { name: /search groups/i }), "Prod");
    expect(screen.getByText("Production")).toBeInTheDocument();
    expect(screen.queryByText("Development")).not.toBeInTheDocument();
  });

  it("shows 'No groups match your search.' when no results", async () => {
    render(<GroupsPage />);
    await userEvent.type(
      screen.getByRole("textbox", { name: /search groups/i }),
      "xyznonexistent",
    );
    expect(screen.getByText("No groups match your search.")).toBeInTheDocument();
  });
});

// ── Detail panel ──────────────────────────────────────────────────────────────

describe("GroupsPage — detail panel", () => {
  it("opens the detail panel when a row is clicked", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    expect(screen.getByRole("dialog", { name: /group details/i })).toBeInTheDocument();
  });

  it("shows group name in detail panel", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getAllByText("Production").length).toBeGreaterThanOrEqual(1);
  });

  it("closes the detail panel when close button is clicked", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /close panel/i }));
    expect(screen.queryByRole("dialog", { name: /group details/i })).not.toBeInTheDocument();
  });

  it("shows member IP addresses in panel", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByText("192.168.1.1")).toBeInTheDocument();
    expect(within(panel).getByText("192.168.1.2")).toBeInTheDocument();
    expect(within(panel).getByText("server-1")).toBeInTheDocument();
    expect(within(panel).queryByText("old.example.test")).not.toBeInTheDocument();
  });

  it("shows 'No members' message when group is empty", async () => {
    mockUseGroupMembers.mockReturnValue(
      makeUseGroupMembersResult({
        data: { data: [], pagination: { total_pages: 0, total: 0 } },
      }),
    );
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByText("No members in this group.")).toBeInTheDocument();
  });

  it("shows an error instead of an empty group when members fail to load", async () => {
    mockUseGroupMembers.mockReturnValue(
      makeUseGroupMembersResult({ data: undefined, isError: true }),
    );
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByText("Failed to load members.")).toBeInTheDocument();
    expect(within(panel).queryByText("No members in this group.")).not.toBeInTheDocument();
  });

  it("keeps Previous usable when a later member page fails", async () => {
    mockUseGroupMembers.mockImplementation((_id, params) =>
      (params?.page ?? 1) === 1
        ? makeUseGroupMembersResult({
            data: { data: mockMembers, pagination: { total_pages: 2, total: 40 } },
          })
        : makeUseGroupMembersResult({ data: undefined, isError: true }),
    );
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    await userEvent.click(within(panel).getByRole("button", { name: "Next page" }));
    expect(within(panel).getByText("Failed to load members.")).toBeInTheDocument();
    expect(within(panel).getByText("Page 2 of 2")).toBeInTheDocument();

    await userEvent.click(within(panel).getByRole("button", { name: "Previous page" }));
    expect(within(panel).getByText("192.168.1.1")).toBeInTheDocument();
  });

  it("returns to the first member page with the chosen size", async () => {
    mockUseGroupMembers.mockReturnValue(makeUseGroupMembersResult({
      data: { data: mockMembers, pagination: { total_pages: 2, total: 40 } },
    }));
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = within(screen.getByRole("dialog", { name: /group details/i }));
    await userEvent.click(panel.getByLabelText("Next page"));
    expect(mockUseGroupMembers.mock.lastCall?.[1]).toEqual({ page: 2, page_size: 25 });
    await userEvent.selectOptions(panel.getByLabelText("Rows per page"), "100");
    expect(mockUseGroupMembers.mock.lastCall?.[1]).toEqual({ page: 1, page_size: 100 });
  });

  it("asks the API to search the full membership from page one", async () => {
    const remote = { ...mockMembers[0], id: "later", ip_address: "192.0.2.90", display_name: "switch-later" };
    mockUseGroupMembers.mockImplementation((_id, params) => makeUseGroupMembersResult({
      data: {
        data: params?.search === "switch-later" ? [remote] : mockMembers,
        pagination: { total_pages: 2, total: 11 },
      },
    }));
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = within(screen.getByRole("dialog", { name: /group details/i }));
    await userEvent.click(panel.getByRole("button", { name: /next page/i }));
    await userEvent.type(panel.getByRole("textbox", { name: "Search members" }), "switch-later");
    expect(mockUseGroupMembers).toHaveBeenCalledWith(expect.any(String), {
      page: 1, page_size: 25, search: "switch-later",
    });
    expect(panel.getByText("192.0.2.90")).toBeInTheDocument();
  });

  it("waits for fresh membership data before clamping a cached page", async () => {
    const last = { ...mockMembers[0], id: "last", ip_address: "192.0.2.90" };
    let refetching = true;
    mockUseGroupMembers.mockImplementation((_id, params) => {
      const fetchingPageTwo = params?.page === 2 && refetching;
      return makeUseGroupMembersResult({
        isFetching: fetchingPageTwo,
        data: {
          data: params?.page === 2 ? (fetchingPageTwo ? [] : [last]) : mockMembers,
          pagination: { total_pages: fetchingPageTwo ? 1 : 2, total: fetchingPageTwo ? 10 : 11 },
        },
      });
    });
    const view = render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = within(screen.getByRole("dialog", { name: /group details/i }));
    await userEvent.click(panel.getByRole("button", { name: /next page/i }));
    expect(mockUseGroupMembers).toHaveBeenLastCalledWith("g1", { page: 2, page_size: 25 });
    expect(panel.queryByText("No members in this group.")).not.toBeInTheDocument();
    refetching = false;
    view.rerender(<GroupsPage />);
    expect(panel.getByText("192.0.2.90")).toBeInTheDocument();
  });

  it("returns to the last available page after removing its last member", async () => {
    let removed = false;
    const last = { ...mockMembers[0], id: "last", ip_address: "192.0.2.90" };
    mockUseGroupMembers.mockImplementation((_id, params) => makeUseGroupMembersResult({
      data: {
        data: params?.page === 2 ? (removed ? [] : [last]) : mockMembers,
        pagination: { total_pages: removed ? 1 : 2, total: removed ? 10 : 11 },
      },
    }));
    const view = render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = within(screen.getByRole("dialog", { name: /group details/i }));
    await userEvent.click(panel.getByRole("button", { name: /next page/i }));
    expect(panel.getByText("192.0.2.90")).toBeInTheDocument();
    await userEvent.click(panel.getByRole("button", { name: "Remove 192.0.2.90 from group" }));
    removed = true;
    view.rerender(<GroupsPage />);
    expect(mockUseGroupMembers).toHaveBeenLastCalledWith(expect.any(String), { page: 1, page_size: 25 });
    expect(panel.getByText("192.168.1.1")).toBeInTheDocument();
  });

  it("shows 'Delete group' in panel footer", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByText("Delete group")).toBeInTheDocument();
  });

  it("shows delete confirmation when delete is clicked", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    await userEvent.click(within(panel).getByText("Delete group"));
    expect(within(panel).getByText("Delete this group?")).toBeInTheDocument();
  });

  it("shows 'Edit group' button", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByRole("button", { name: /edit group/i })).toBeInTheDocument();
  });
});

// ── Create modal ──────────────────────────────────────────────────────────────

describe("GroupsPage — create modal", () => {
  it("opens create modal when 'Create group' is clicked", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByRole("button", { name: /create group/i }));
    expect(screen.getByRole("dialog", { name: /create group/i })).toBeInTheDocument();
  });

  it("renders name input in create modal", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByRole("button", { name: /create group/i }));
    expect(screen.getByPlaceholderText(/e.g. Production servers/i)).toBeInTheDocument();
  });

  it("renders color swatches in create modal", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByRole("button", { name: /create group/i }));
    const modal = screen.getByRole("dialog", { name: /create group/i });
    const swatches = within(modal).getAllByRole("button", { name: /^Color #/i });
    expect(swatches.length).toBeGreaterThanOrEqual(6);
  });

  it("closes create modal when Cancel is clicked", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByRole("button", { name: /create group/i }));
    const modal = screen.getByRole("dialog", { name: /create group/i });
    await userEvent.click(within(modal).getByRole("button", { name: /cancel/i }));
    expect(screen.queryByRole("dialog", { name: /create group/i })).not.toBeInTheDocument();
  });
});

// ── Edit modal ────────────────────────────────────────────────────────────────

describe("GroupsPage — edit modal", () => {
  it("opens edit modal from detail panel", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /edit group/i }));
    expect(screen.getByRole("dialog", { name: /edit group/i })).toBeInTheDocument();
  });

  it("pre-fills name in edit modal", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    await userEvent.click(within(panel).getByRole("button", { name: /edit group/i }));
    const modal = screen.getByRole("dialog", { name: /edit group/i });
    expect(within(modal).getByDisplayValue("Production")).toBeInTheDocument();
  });
});

// ── Roles ─────────────────────────────────────────────────────────────────────

describe("GroupsPage — roles", () => {
  it.each(["readonly", "operator"] as const)(
    "shows a %s no group write controls",
    async (role) => {
      markSignedIn({ display_name: "Ada", auth_method: "oidc", role });
      render(<GroupsPage />);
      expect(screen.queryByRole("button", { name: /create group/i })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Edit Production" })).not.toBeInTheDocument();

      await userEvent.click(screen.getByText("Production").closest("tr")!);
      const panel = screen.getByRole("dialog", { name: /group details/i });
      expect(within(panel).getByText("192.168.1.1")).toBeInTheDocument();
      expect(within(panel).queryByRole("button", { name: /edit group/i })).not.toBeInTheDocument();
      expect(within(panel).queryByRole("button", { name: /delete group/i })).not.toBeInTheDocument();
      expect(
        within(panel).queryByRole("button", { name: "Remove 192.168.1.1 from group" }),
      ).not.toBeInTheDocument();
    },
  );

  it("shows an admin the group write controls", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<GroupsPage />);
    expect(screen.getByRole("button", { name: /create group/i })).toBeInTheDocument();
    await userEvent.click(screen.getByText("Production").closest("tr")!);
    const panel = screen.getByRole("dialog", { name: /group details/i });
    expect(within(panel).getByRole("button", { name: /edit group/i })).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: /delete group/i })).toBeInTheDocument();
    expect(
      within(panel).getByRole("button", { name: "Remove 192.168.1.1 from group" }),
    ).toBeInTheDocument();
  });
});

describe("GroupsPage — clearing the description", () => {
  it("sends an empty string so the stored description is cleared", async () => {
    const user = userEvent.setup();
    const update = vi.fn().mockResolvedValue({});
    vi.mocked(useUpdateGroup).mockReturnValue({
      mutateAsync: update,
      isPending: false,
    } as unknown as ReturnType<typeof useUpdateGroup>);
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<GroupsPage />);

    await user.click(screen.getByText("Production"));
    await user.click(screen.getByRole("button", { name: "Edit group" }));
    await user.clear(screen.getByPlaceholderText(/optional description/i));
    await user.click(screen.getByRole("button", { name: "Save changes" }));

    expect(update).toHaveBeenCalledWith({
      id: "g1",
      body: { name: "Production", description: "", color: "#ef4444" },
    });
  });
});

describe("GroupsPage — open drawer follows the server data", () => {
  it("shows the refetched group, not the row as it was clicked", async () => {
    const { rerender } = render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production"));
    mockUseGroups.mockReturnValue(
      makeUseGroupsResult({ data: [{ ...mockGroups[0], description: "Edited description" }] }),
    );
    rerender(<GroupsPage />);

    const drawer = screen.getByRole("dialog", { name: "Group details" });
    expect(within(drawer).getByText("Edited description")).toBeInTheDocument();
  });
});

describe("GroupsPage — drawer Escape", () => {
  it("closes the drawer", async () => {
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production"));
    await userEvent.keyboard("{Escape}");

    expect(screen.queryByRole("dialog", { name: "Group details" })).not.toBeInTheDocument();
  });

  it("closes the edit modal first and keeps the drawer", async () => {
    markSignedIn({ display_name: "Ada", auth_method: "oidc", role: "admin" });
    render(<GroupsPage />);
    await userEvent.click(screen.getByText("Production"));
    await userEvent.click(screen.getByRole("button", { name: "Edit group" }));
    await userEvent.keyboard("{Escape}");

    expect(screen.queryByRole("dialog", { name: "Edit group" })).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Group details" })).toBeInTheDocument();
  });
});

// ── Failed load ───────────────────────────────────────────────────────────────

describe("GroupsPage — failed load", () => {
  it("shows an error instead of the empty message", () => {
    mockUseGroups.mockReturnValue(
      makeUseGroupsResult({ data: undefined, isError: true }),
    );
    render(<GroupsPage />);
    expect(screen.getByText("Failed to load groups.")).toBeInTheDocument();
    expect(screen.queryByText("No groups found.")).not.toBeInTheDocument();
  });

  it("keeps the loaded rows when a refetch fails", () => {
    mockUseGroups.mockReturnValue(makeUseGroupsResult({ isError: true }));
    render(<GroupsPage />);
    expect(screen.getAllByText("Production").length).toBeGreaterThan(0);
    expect(screen.queryByText("Failed to load groups.")).not.toBeInTheDocument();
  });
});

// ── Keyboard ──────────────────────────────────────────────────────────────────

describe("GroupsPage — keyboard", () => {
  const details = { name: "Group details" };

  it("opens the focused row's details on Enter", async () => {
    const user = userEvent.setup();
    render(<GroupsPage />);
    const table = screen.getByRole("group", { name: "Groups table" });
    await tabTo(user, table);
    await user.keyboard("{ArrowDown}{ArrowDown}");
    expectHighlighted(table, 1);
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog", details)).toHaveTextContent("Development");
  });

  it("leaves Enter on a row's button to the button", async () => {
    const user = userEvent.setup();
    render(<GroupsPage />);
    await tabTo(user, screen.getByRole("group", { name: "Groups table" }));
    await user.keyboard("{ArrowDown}");
    await tabTo(user, screen.getByRole("button", { name: "Edit Production" }));
    await user.keyboard("{Enter}");
    expect(screen.getByRole("dialog")).toHaveAccessibleName(/edit group/i);
    expect(screen.queryByRole("dialog", details)).not.toBeInTheDocument();
  });
});

it("leaves focus on the table after a delete from the drawer", async () => {
  const user = userEvent.setup();
  const list = refetchable(makeUseGroupsResult(), makeUseGroupsResult({ data: mockGroups.slice(1) }));
  mockUseGroups.mockImplementation(list.useList);
  render(<GroupsPage />);
  await user.click(screen.getByText("Production").closest("tr")!);
  const drawer = screen.getByRole("dialog", { name: /group details/i });
  await user.click(within(drawer).getByRole("button", { name: /delete group/i }));

  await user.click(within(drawer).getByRole("button", { name: "Confirm" }));

  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  list.arrive();
  expect(screen.queryByText("Production")).not.toBeInTheDocument();
  expect(screen.getByRole("group", { name: "Groups table" })).toHaveFocus();
});
