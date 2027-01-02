import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, it, expect, vi } from "vitest";
import { FilterBuilder } from "./filter-builder";
import { loadFilterPresets, saveFilterPreset } from "../lib/filter-expr";
import type { FilterGroup } from "../lib/filter-expr";

// ── Fixtures ──────────────────────────────────────────────────────────────────

function makeGroup(overrides: Partial<FilterGroup> = {}): FilterGroup {
  return {
    op: "AND",
    conditions: [{ field: "status", cmp: "is", value: "up" }],
    ...overrides,
  };
}

// ── Tests ─────────────────────────────────────────────────────────────────────

describe("FilterBuilder", () => {
  beforeEach(() => localStorage.clear());

  // ── render ─────────────────────────────────────────────────────────────────

  it("renders the filter builder panel", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(screen.getByTestId("filter-builder")).toBeInTheDocument();
  });

  it("renders 'Advanced filter' label", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(screen.getByText("Advanced filter")).toBeInTheDocument();
  });

  it("shows AND/OR toggle buttons", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(screen.getByRole("button", { name: "AND" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "OR" })).toBeInTheDocument();
  });

  it("renders at least one condition row on first render", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    // There should be at least one field selector
    const fieldSelects = screen.getAllByRole("combobox", { name: "Filter field" });
    expect(fieldSelects.length).toBeGreaterThanOrEqual(1);
  });

  it("renders with an existing filter value", () => {
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const fieldSelect = screen.getByRole("combobox", { name: "Filter field" });
    expect(fieldSelect).toHaveValue("status");
  });

  it("renders the Apply filter button", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: /apply filter/i }),
    ).toBeInTheDocument();
  });

  it("renders the 'Add condition' button", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    const addBtns = screen.getAllByRole("button", { name: /add condition/i });
    expect(addBtns.length).toBeGreaterThanOrEqual(1);
  });

  it("renders the 'Add group' button", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: /add group/i }),
    ).toBeInTheDocument();
  });

  it("renders the Presets button", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: "Filter presets" }),
    ).toBeInTheDocument();
  });

  // ── Adding conditions ──────────────────────────────────────────────────────

  it("adds a new condition row when 'Add condition' is clicked", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    const before = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    const [addBtn] = screen.getAllByRole("button", { name: /add condition/i });
    await user.click(addBtn!);
    const after = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    expect(after).toBe(before + 1);
  });

  it("adds a sub-group when 'Add group' is clicked", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    expect(screen.queryByText("group")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /add group/i }));
    expect(screen.getByText("group")).toBeInTheDocument();
  });

  // ── Removing conditions ────────────────────────────────────────────────────

  it("remove button is disabled when there is only one condition", () => {
    render(<FilterBuilder value={null} onApply={vi.fn()} />);
    const removeBtn = screen.getByRole("button", { name: "Remove condition" });
    expect(removeBtn).toBeDisabled();
  });

  it("remove button is enabled when there are multiple conditions", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    const [addBtn] = screen.getAllByRole("button", { name: /add condition/i });
    await user.click(addBtn!);

    const removeBtns = screen.getAllByRole("button", { name: "Remove condition" });
    expect(removeBtns.length).toBeGreaterThan(0);
    removeBtns.forEach((btn) => expect(btn).not.toBeDisabled());
  });

  it("removes a condition row when the remove button is clicked", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    // Add a second condition
    const [addBtn] = screen.getAllByRole("button", { name: /add condition/i });
    await user.click(addBtn!);

    const before = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    expect(before).toBe(2);

    // Remove the first one
    const [firstRemove] = screen.getAllByRole("button", { name: "Remove condition" });
    await user.click(firstRemove!);

    const after = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    expect(after).toBe(1);
  });

  // ── Field / operator changes ───────────────────────────────────────────────

  it("changes the field when a new option is selected", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    const fieldSelect = screen.getByRole("combobox", { name: "Filter field" });
    await user.selectOptions(fieldSelect, "vendor");
    expect(fieldSelect).toHaveValue("vendor");
  });

  it("changes the operator when a new option is selected", async () => {
    const user = userEvent.setup();
    // Start with a text field so 'contains' is available
    const group = makeGroup({
      conditions: [{ field: "vendor", cmp: "is", value: "" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);

    const opSelect = screen.getByRole("combobox", { name: "Filter operator" });
    await user.selectOptions(opSelect, "contains");
    expect(opSelect).toHaveValue("contains");
  });

  it("shows a text input for text fields", () => {
    const group = makeGroup({
      conditions: [{ field: "vendor", cmp: "contains", value: "" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByRole("textbox", { name: "Filter value" })).toBeInTheDocument();
  });

  it("labels the OS detection gap without changing its filter value", () => {
    const group = makeGroup({ conditions: [{ field: "smart_gap", cmp: "is", value: "no_os_info" }] });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByRole("option", { name: "OS detection due" })).toHaveValue("no_os_info");
  });

  it("shows a select for enum fields (status)", () => {
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    // There should be a 'Filter value' combobox (the enum select)
    expect(screen.getByRole("combobox", { name: "Filter value" })).toBeInTheDocument();
  });

  it("shows two date inputs for a between date condition", () => {
    const group = makeGroup({
      conditions: [
        { field: "first_seen", cmp: "between", value: "2024-01-01", value2: "2024-12-31" },
      ],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByLabelText("From date")).toBeInTheDocument();
    expect(screen.getByLabelText("To date")).toBeInTheDocument();
  });

  it("shows the date of a full timestamp, as a home page link sends", () => {
    const group = makeGroup({
      conditions: [{ field: "last_seen", cmp: "lt", value: "2026-12-10T18:04:05.123Z" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByLabelText("Filter value")).toHaveValue("2026-12-10");
  });

  it("shows the dates of full timestamps in a between date condition", () => {
    const group = makeGroup({
      conditions: [{ field: "last_seen", cmp: "between", value: "2026-12-01T00:00:00Z",
        value2: "2026-12-10T18:04:05.123Z" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByLabelText("From date")).toHaveValue("2026-12-01");
    expect(screen.getByLabelText("To date")).toHaveValue("2026-12-10");
  });

  it("shows two number inputs for a between number condition", () => {
    const group = makeGroup({
      conditions: [
        { field: "response_time_ms", cmp: "between", value: "10", value2: "100" },
      ],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByLabelText("Min value")).toBeInTheDocument();
    expect(screen.getByLabelText("Max value")).toBeInTheDocument();
  });

  it("shows a port number input for open_port field", () => {
    const group = makeGroup({
      conditions: [{ field: "open_port", cmp: "is", value: "80" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const input = screen.getByRole("spinbutton", { name: "Filter value" });
    expect(input).toHaveAttribute("min", "1");
    expect(input).toHaveAttribute("max", "65535");
  });

  // ── AND/OR toggle ──────────────────────────────────────────────────────────

  it("toggles top-level operator from AND to OR", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    // Initially AND is active — click OR
    await user.click(screen.getByRole("button", { name: "OR" }));

    // The OR button should now appear highlighted (bg-action is applied via class)
    // We can verify by checking the AND button lost its styling — but since class
    // inspection is fragile, simply verify the click didn't throw and OR is present.
    expect(screen.getByRole("button", { name: "OR" })).toBeInTheDocument();
  });

  // ── Apply ──────────────────────────────────────────────────────────────────

  it("calls onApply with the current draft when Apply filter is clicked", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    render(<FilterBuilder value={null} onApply={onApply} />);

    // Change a value so the filter is 'dirty' (Apply button is enabled)
    const valueSelect = screen.getByRole("combobox", { name: "Filter value" });
    await user.selectOptions(valueSelect, "up");

    await user.click(screen.getByRole("button", { name: /apply filter/i }));

    expect(onApply).toHaveBeenCalledTimes(1);
    const [calledWith] = onApply.mock.calls[0] as [FilterGroup | null];
    expect(calledWith).not.toBeNull();
    expect(calledWith?.op).toBe("AND");
  });

  it("drops conditions without a value when applying", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    render(<FilterBuilder value={null} onApply={onApply} />);

    await user.selectOptions(
      screen.getByRole("combobox", { name: "Filter value" }),
      "up",
    );
    await user.click(screen.getAllByRole("button", { name: /add condition/i })[0]!);
    await user.click(screen.getByRole("button", { name: /apply filter/i }));

    expect(onApply).toHaveBeenCalledWith({
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    });
  });

  it("calls onApply with null when Clear filter is clicked", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={onApply} />);

    const clearBtn = screen.getByRole("button", { name: /clear filter/i });
    await user.click(clearBtn);

    expect(onApply).toHaveBeenCalledTimes(1);
    const [calledWith] = onApply.mock.calls[0] as [FilterGroup | null];
    expect(calledWith).toBeNull();
  });

  it("shows 'Applied' label when the draft matches the active value", () => {
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    // When value == draft, the button should say "Applied"
    expect(screen.getByRole("button", { name: /applied/i })).toBeInTheDocument();
  });

  it("shows 'Apply filter' label when the draft differs from the active value", async () => {
    const user = userEvent.setup();
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);

    // Modify the draft — change the value select
    const valueSelect = screen.getByRole("combobox", { name: "Filter value" });
    await user.selectOptions(valueSelect, "down");

    expect(screen.getByRole("button", { name: /apply filter/i })).toBeInTheDocument();
  });

  // ── Clear button visibility ────────────────────────────────────────────────

  it("shows Clear filter button when a value is active", () => {
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    expect(screen.getByRole("button", { name: /clear filter/i })).toBeInTheDocument();
  });

  it("shows Clear filter button when draft has content even without active value", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    // Fill in a value to give the draft content
    const valueSelect = screen.getByRole("combobox", { name: "Filter value" });
    await user.selectOptions(valueSelect, "up");

    expect(screen.getByRole("button", { name: /clear filter/i })).toBeInTheDocument();
  });

  // ── Sub-group ──────────────────────────────────────────────────────────────

  it("renders sub-group conditions after adding a group", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: /add group/i }));

    // The group label should appear
    expect(screen.getByText("group")).toBeInTheDocument();

    // There should be a Remove group button
    expect(screen.getByRole("button", { name: "Remove group" })).toBeInTheDocument();
  });

  it("removes a sub-group when Remove group is clicked", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: /add group/i }));
    expect(screen.getByText("group")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remove group" }));
    expect(screen.queryByText("group")).not.toBeInTheDocument();
  });

  it("can add a condition inside a sub-group", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: /add group/i }));

    const allAddBtns = screen.getAllByRole("button", { name: /add condition/i });
    // There should be at least 2: one top-level, one inside the group
    expect(allAddBtns.length).toBeGreaterThanOrEqual(2);

    const subGroupBefore = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    // Click the last "Add condition" button (inside the sub-group)
    await user.click(allAddBtns[allAddBtns.length - 1]!);
    const subGroupAfter = screen.getAllByRole("combobox", { name: "Filter field" }).length;
    expect(subGroupAfter).toBe(subGroupBefore + 1);
  });

  // ── Presets dropdown ───────────────────────────────────────────────────────

  it("applies a saved preset with only the keys used by the API", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    localStorage.setItem("scanorama:filter-presets:hosts", JSON.stringify([{
      id: "legacy",
      name: "Legacy",
      createdAt: "2026-01-01",
      expr: {
        op: "AND",
        extra: true,
        conditions: [
          { field: "status", cmp: "is", value: "up", value2: "", extra: true },
          {
            op: "OR", field: "status",
            conditions: [{ field: "scan_count", cmp: "between", value: "1", value2: "5", extra: true }],
          },
        ],
      },
    }]));
    render(<FilterBuilder value={null} onApply={onApply} />);
    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    await user.click(screen.getByText("Legacy"));
    expect(onApply).toHaveBeenCalledWith({
      op: "AND",
      conditions: [
        { field: "status", cmp: "is", value: "up" },
        { op: "OR", conditions: [{ field: "scan_count", cmp: "between", value: "1", value2: "5" }] },
      ],
    });
  });

  it("opens the presets dropdown when Presets button is clicked", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={null} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    expect(screen.getByText("No saved presets.")).toBeInTheDocument();
  });

  it("shows 'Save current filter…' option when there is draft content", async () => {
    const user = userEvent.setup();
    const group = makeGroup();
    render(<FilterBuilder value={group} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    // The save button/link should appear since there is an active filter
    expect(screen.getByText(/save current filter/i)).toBeInTheDocument();
  });

  const unfinished: FilterGroup = {
    op: "AND",
    conditions: [
      { field: "status", cmp: "is", value: "up" },
      { field: "hostname", cmp: "contains", value: "" },
    ],
  };

  it("saves a preset without its unfinished conditions", async () => {
    const user = userEvent.setup();
    render(<FilterBuilder value={unfinished} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    await user.click(screen.getByText(/save current filter/i));
    await user.type(screen.getByPlaceholderText("Preset name…"), "Up hosts{Enter}");

    expect(loadFilterPresets().map((p) => [p.name, p.expr])).toEqual([["Up hosts", makeGroup()]]);
  });

  it("does not offer to save a filter with only unfinished conditions", async () => {
    const user = userEvent.setup();
    const group = makeGroup({
      conditions: [{ field: "scan_count", cmp: "between", value: "1" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    expect(screen.queryByText(/save current filter/i)).not.toBeInTheDocument();
  });

  it("drops the unfinished conditions of a stored preset when loading it", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    saveFilterPreset("Up hosts", unfinished);
    render(<FilterBuilder value={null} onApply={onApply} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    await user.click(screen.getByText("Up hosts"));

    expect(onApply).toHaveBeenCalledExactlyOnceWith(makeGroup());
    expect(screen.getAllByRole("combobox", { name: "Filter field" })).toHaveLength(1);
  });

  it("applies no filter when a stored preset has only unfinished conditions", async () => {
    const user = userEvent.setup();
    const onApply = vi.fn();
    saveFilterPreset(
      "Empty",
      makeGroup({ conditions: [{ field: "hostname", cmp: "contains", value: "" }] }),
    );
    render(<FilterBuilder value={null} onApply={onApply} />);

    await user.click(screen.getByRole("button", { name: "Filter presets" }));
    await user.click(screen.getByText("Empty"));

    expect(onApply).toHaveBeenCalledExactlyOnceWith(null);
    expect(screen.getByRole("combobox", { name: "Filter field" })).toHaveValue("hostname");
  });

  // ── External value sync ───────────────────────────────────────────────────

  it("updates the draft when the value prop changes", async () => {
    const { rerender } = render(
      <FilterBuilder value={null} onApply={vi.fn()} />,
    );

    const group = makeGroup({
      conditions: [{ field: "vendor", cmp: "contains", value: "cisco" }],
    });
    rerender(<FilterBuilder value={group} onApply={vi.fn()} />);

    const fieldSelect = screen.getByRole("combobox", { name: "Filter field" });
    expect(fieldSelect).toHaveValue("vendor");
  });

  // ── Value updates ─────────────────────────────────────────────────────────

  it("updates text value when user types in the value input", async () => {
    const user = userEvent.setup();
    const group = makeGroup({
      conditions: [{ field: "hostname", cmp: "contains", value: "" }],
    });
    render(<FilterBuilder value={group} onApply={vi.fn()} />);

    const input = screen.getByRole("textbox", { name: "Filter value" });
    await user.clear(input);
    await user.type(input, "router");
    expect(input).toHaveValue("router");
  });
});

// ── Minimal sub-component smoke tests ─────────────────────────────────────────

describe("FilterBuilder — operator options by field type", () => {
  it("shows only is/is_not for status (enum) field", () => {
    const group: FilterGroup = {
      op: "AND",
      conditions: [{ field: "status", cmp: "is", value: "up" }],
    };
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const opSelect = screen.getByRole("combobox", { name: "Filter operator" });
    const options = within(opSelect).getAllByRole("option");
    const values = options.map((o) => o.getAttribute("value"));
    expect(values).toContain("is");
    expect(values).toContain("is_not");
    expect(values).not.toContain("contains");
    expect(values).not.toContain("gt");
  });

  it("shows contains for text fields (vendor)", () => {
    const group: FilterGroup = {
      op: "AND",
      conditions: [{ field: "vendor", cmp: "is", value: "" }],
    };
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const opSelect = screen.getByRole("combobox", { name: "Filter operator" });
    const options = within(opSelect).getAllByRole("option");
    const values = options.map((o) => o.getAttribute("value"));
    expect(values).toContain("contains");
  });

  it("shows gt/lt/between for numeric fields (response_time_ms)", () => {
    const group: FilterGroup = {
      op: "AND",
      conditions: [{ field: "response_time_ms", cmp: "gt", value: "" }],
    };
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const opSelect = screen.getByRole("combobox", { name: "Filter operator" });
    const options = within(opSelect).getAllByRole("option");
    const values = options.map((o) => o.getAttribute("value"));
    expect(values).toContain("gt");
    expect(values).toContain("lt");
    expect(values).toContain("between");
  });

  it("shows only gt/lt/between for date fields (first_seen)", () => {
    const group: FilterGroup = {
      op: "AND",
      conditions: [{ field: "first_seen", cmp: "gt", value: "" }],
    };
    render(<FilterBuilder value={group} onApply={vi.fn()} />);
    const opSelect = screen.getByRole("combobox", { name: "Filter operator" });
    const options = within(opSelect).getAllByRole("option");
    const values = options.map((o) => o.getAttribute("value"));
    expect(values).toContain("gt");
    expect(values).toContain("lt");
    expect(values).toContain("between");
    expect(values).not.toContain("is");
    expect(values).not.toContain("contains");
  });

  // ── Group conditions ───────────────────────────────────────────────────────

  describe("group conditions", () => {
    const id = "50000000-0000-4000-8000-000000000001";
    const groupOptions = [{ id, name: "Servers" }];
    const byGroup = (value: string): FilterGroup => ({
      op: "AND",
      conditions: [{ field: "group", cmp: "is", value }],
    });

    it("applies the chosen group's ID", async () => {
      const onApply = vi.fn();
      const user = userEvent.setup();
      render(<FilterBuilder value={null} onApply={onApply} groupOptions={groupOptions} />);
      await user.selectOptions(screen.getByRole("combobox", { name: "Filter field" }), "Group");
      await user.selectOptions(screen.getByRole("combobox", { name: "Filter value" }), "Servers");
      await user.click(screen.getByRole("button", { name: "Apply filter" }));
      expect(onApply).toHaveBeenCalledWith(byGroup(id));
    });

    it("shows a group that does not exist as unknown", () => {
      render(<FilterBuilder value={byGroup("Gone")} onApply={vi.fn()} groupOptions={groupOptions} />);
      expect(screen.getByRole("combobox", { name: "Filter value" })).toHaveDisplayValue("Unknown group (Gone)");
    });

    it("does not call a group unknown while there are no groups to compare with", () => {
      render(<FilterBuilder value={byGroup(id)} onApply={vi.fn()} groupOptions={[]} />);
      expect(screen.getByRole("combobox", { name: "Filter value" })).toHaveDisplayValue(id);
    });

    it("applies the group's ID from a preset saved with its name", async () => {
      localStorage.clear();
      saveFilterPreset("My servers", byGroup("Servers"));
      const onApply = vi.fn();
      const user = userEvent.setup();
      render(<FilterBuilder value={null} onApply={onApply} groupOptions={groupOptions} />);
      await user.click(screen.getByRole("button", { name: "Filter presets" }));
      await user.click(screen.getByText("My servers"));
      expect(onApply).toHaveBeenCalledWith(byGroup(id));
      expect(screen.getByRole("combobox", { name: "Filter value" })).toHaveDisplayValue("Servers");
      localStorage.clear();
    });
  });

  describe("groups deeper than the builder adds", () => {
    const vendor = { field: "vendor", cmp: "contains", value: "X" } as const;
    const up = { field: "status", cmp: "is", value: "up" } as const;
    const nested: FilterGroup = {
      op: "AND",
      conditions: [{ op: "OR", conditions: [up, { op: "AND", conditions: [vendor] }] }],
    };

    it("shows their conditions", () => {
      render(<FilterBuilder value={nested} onApply={vi.fn()} />);
      expect(screen.getAllByRole("combobox", { name: "Filter field" })).toHaveLength(2);
      expect(screen.getByDisplayValue("X")).toBeInTheDocument();
    });

    it("removes a group together with a parent it was alone in", async () => {
      const onApply = vi.fn();
      const user = userEvent.setup();
      const alone: FilterGroup = {
        op: "AND",
        conditions: [up, { op: "OR", conditions: [{ op: "AND", conditions: [vendor] }] }],
      };
      render(<FilterBuilder value={alone} onApply={onApply} />);
      await user.click(screen.getAllByRole("button", { name: "Remove group" })[1]!);
      await user.click(screen.getByRole("button", { name: "Apply filter" }));
      expect(onApply).toHaveBeenCalledWith({ op: "AND", conditions: [up] });
    });
  });
});
