import { render, screen, fireEvent, act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { ApiError } from "../api/errors";
import { InlineEditText } from "./inline-edit-text";
import { useKeyboardShortcuts } from "../hooks/use-keyboard-shortcuts";
import { renderWithRouter } from "../test/utils";

describe("InlineEditText", () => {
  // ── Display mode ─────────────────────────────────────────────

  it("renders the display value when not editing", () => {
    render(<InlineEditText value="router.local" onSave={vi.fn()} />);
    expect(screen.getByText("router.local")).toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("keeps the line breaks of multiline text", () => {
    render(<InlineEditText value={"first\nsecond"} multiline onSave={vi.fn()} />);
    expect(screen.getByText(/first\s+second/)).toHaveClass("whitespace-pre-wrap");
  });

  it("renders placeholder text when value is empty", () => {
    render(<InlineEditText value="" placeholder="No notes." onSave={vi.fn()} />);
    expect(screen.getByText("No notes.")).toBeInTheDocument();
  });

  it("renders default placeholder '—' when value is empty and no placeholder given", () => {
    render(<InlineEditText value="" onSave={vi.fn()} />);
    expect(screen.getByText("—")).toBeInTheDocument();
  });

  it("shows an edit button on hover", () => {
    render(<InlineEditText value="test" onSave={vi.fn()} />);
    // The clickable text area is the single accessible Edit button; the pencil is aria-hidden
    expect(screen.getByRole("button", { name: /^edit$/i })).toBeInTheDocument();
  });

  // ── Enter edit mode ─────────────────────────────────────────

  it("enters edit mode when the display text is clicked", async () => {
    render(<InlineEditText value="router.local" onSave={vi.fn()} />);
    // Click the first "Edit" button (the display text button)
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    expect(screen.getByRole("textbox")).toBeInTheDocument();
  });

  it("pre-fills the input with the current value when entering edit mode", async () => {
    render(<InlineEditText value="router.local" onSave={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    expect(screen.getByRole("textbox")).toHaveValue("router.local");
  });

  // ── Single-line save ──────────────────────────────────────

  it("calls onSave with the trimmed input value when Enter is pressed", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    const input = screen.getByRole("textbox");
    await userEvent.clear(input);
    await userEvent.type(input, "  new-hostname  ");
    await userEvent.keyboard("{Enter}");
    expect(onSave).toHaveBeenCalledWith("new-hostname", "old");
  });

  it("calls onSave when the Save (check) button is clicked", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.clear(screen.getByRole("textbox"));
    await userEvent.type(screen.getByRole("textbox"), "saved");
    await userEvent.click(screen.getByRole("button", { name: /^save$/i }));
    expect(onSave).toHaveBeenCalledWith("saved", "old");
  });

  it("exits edit mode after a successful save", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.keyboard("{Enter}");
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  // ── Cancel ────────────────────────────────────────────────

  it("cancels without calling onSave when Escape is pressed", async () => {
    const onSave = vi.fn();
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.type(screen.getByRole("textbox"), " modified");
    await userEvent.keyboard("{Escape}");
    expect(onSave).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("cancels without calling onSave when the Cancel button is clicked", async () => {
    const onSave = vi.fn();
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    expect(onSave).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  // ── Error handling ─────────────────────────────────────────

  it("stays in edit mode and shows error message when onSave rejects", async () => {
    const onSave = vi.fn().mockRejectedValue(new Error("Network error"));
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.keyboard("{Enter}");
    // Should remain in edit mode
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    expect(screen.getByText("Network error")).toBeInTheDocument();
  });

  // ── Multiline mode ─────────────────────────────────────────

  it("renders a textarea in multiline mode", async () => {
    render(<InlineEditText value="notes" onSave={vi.fn()} multiline />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    // Textarea has rows attribute
    expect(screen.getByRole("textbox").tagName).toBe("TEXTAREA");
  });

  it("saves on Ctrl+Enter in multiline mode", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    render(<InlineEditText value="initial" onSave={onSave} multiline />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    const textarea = screen.getByRole("textbox");
    await userEvent.clear(textarea);
    await userEvent.type(textarea, "updated notes");
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    expect(onSave).toHaveBeenCalledWith("updated notes", "initial");
  });

  it("does not save on plain Enter in multiline mode", async () => {
    const onSave = vi.fn();
    render(<InlineEditText value="initial" onSave={onSave} multiline />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.keyboard("{Enter}");
    expect(onSave).not.toHaveBeenCalled();
    // Still in edit mode
    expect(screen.getByRole("textbox")).toBeInTheDocument();
  });

  it("cancels on Escape in multiline mode", async () => {
    const onSave = vi.fn();
    render(<InlineEditText value="initial" onSave={onSave} multiline />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.keyboard("{Escape}");
    expect(onSave).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  // ── Blur behaviour ─────────────────────────────────────────

  it("blur cancels editing when not saving and no error", async () => {
    render(<InlineEditText value="original" onSave={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    expect(screen.getByRole("textbox")).toBeInTheDocument();
    await userEvent.click(document.body);
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("stays in edit mode on blur when a save error is shown", async () => {
    const onSave = vi.fn().mockRejectedValue(new Error("Network error"));
    render(<InlineEditText value="old" onSave={onSave} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.keyboard("{Enter}");
    // Error is shown — blur should NOT cancel editing
    expect(screen.getByText("Network error")).toBeInTheDocument();
    await userEvent.click(document.body);
    expect(screen.getByRole("textbox")).toBeInTheDocument();
  });

  async function editNotes(onSave: (value: string) => Promise<void>, typed = "") {
    const view = render(<InlineEditText value="rack 4" onSave={onSave} multiline />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    if (typed) await userEvent.type(screen.getByRole("textbox"), typed);
    return view;
  }

  it("saves changed multiline text when a click leaves the field", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    await editNotes(onSave, ", shelf 2");

    await userEvent.click(document.body);

    expect(onSave).toHaveBeenCalledExactlyOnceWith("rack 4, shelf 2", "rack 4");
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("discards changed multiline text on Escape", async () => {
    const onSave = vi.fn();
    await editNotes(onSave, " typo");

    await userEvent.keyboard("{Escape}");

    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText("rack 4")).toBeInTheDocument();
  });

  it("does not save when only surrounding spaces were added", async () => {
    const onSave = vi.fn();
    const { rerender } = await editNotes(onSave, "  ");
    rerender(<InlineEditText value="rack 5" onSave={onSave} multiline />);

    await userEvent.click(document.body);

    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText("rack 5")).toBeInTheDocument();
  });

  it("saves a cleared note on leaving the editor", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    await editNotes(onSave);
    await userEvent.clear(screen.getByRole("textbox"));

    await userEvent.click(document.body);

    expect(onSave).toHaveBeenCalledExactlyOnceWith("", "rack 4");
  });

  /** Renders an edited note with a control after the editor. */
  async function editBeforeButton(onSave: (value: string) => Promise<void>) {
    render(
      <>
        <InlineEditText value="rack 4" onSave={onSave} multiline />
        <button type="button">Elsewhere</button>
      </>,
    );
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.type(screen.getByRole("textbox"), "!");
  }

  it("lets the keyboard reach Cancel without saving", async () => {
    const onSave = vi.fn();
    await editBeforeButton(onSave);

    await userEvent.tab();
    expect(screen.getByRole("button", { name: "Save" })).toHaveFocus();
    await userEvent.tab();
    expect(screen.getByRole("button", { name: "Cancel" })).toHaveFocus();
    await userEvent.keyboard("{Enter}");

    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText("rack 4")).toBeInTheDocument();
  });

  it("saves once when Tab leaves the last button", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    await editBeforeButton(onSave);

    await userEvent.tab();
    await userEvent.tab();
    expect(onSave).not.toHaveBeenCalled();
    await userEvent.tab();

    expect(screen.getByRole("button", { name: "Elsewhere" })).toHaveFocus();
    expect(onSave).toHaveBeenCalledExactlyOnceWith("rack 4!", "rack 4");
  });

  it("saves on a click outside while a button of the editor has the focus", async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    await editBeforeButton(onSave);
    await userEvent.tab();

    await userEvent.click(screen.getByRole("button", { name: "Elsewhere" }));

    expect(onSave).toHaveBeenCalledExactlyOnceWith("rack 4!", "rack 4");
  });

  it("cancels on Escape from a button, without passing it on", async () => {
    const onSave = vi.fn();
    const onKeyDown = vi.fn((e: React.KeyboardEvent) => e.defaultPrevented);
    render(
      <div onKeyDown={onKeyDown}>
        <InlineEditText value="rack 4" onSave={onSave} multiline />
      </div>,
    );
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.type(screen.getByRole("textbox"), "!");
    await userEvent.tab();
    onKeyDown.mockClear();

    await userEvent.keyboard("{Escape}");

    expect(onKeyDown).toHaveLastReturnedWith(true);
    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText("rack 4")).toBeInTheDocument();
  });

  it("sends one save however often it is asked for while saving", async () => {
    const onSave = vi.fn(() => new Promise<void>(() => {}));
    await editNotes(onSave, "!");

    await userEvent.keyboard("{Control>}{Enter}{Enter}{/Control}");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it("does not save unchanged multiline text, even when the value changed meanwhile", async () => {
    const onSave = vi.fn();
    const { rerender } = await editNotes(onSave);
    rerender(<InlineEditText value="rack 5" onSave={onSave} multiline />);

    await userEvent.click(document.body);

    expect(onSave).not.toHaveBeenCalled();
    expect(screen.getByText("rack 5")).toBeInTheDocument();
  });

  it("keeps the text when saving on blur fails, and tries again on the next blur", async () => {
    const onSave = vi
      .fn()
      .mockRejectedValueOnce(new Error("Network error"))
      .mockResolvedValue(undefined);
    await editNotes(onSave, "!");

    await userEvent.click(document.body);
    expect(screen.getByText("Network error")).toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("rack 4!");

    await userEvent.click(screen.getByRole("textbox"));
    await userEvent.click(document.body);
    expect(onSave).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("does not accept text while saving, which would be lost", async () => {
    await editNotes(() => new Promise(() => {}), "!");
    await userEvent.click(document.body);

    await userEvent.type(screen.getByRole("textbox"), " more");

    expect(screen.getByRole("textbox")).toHaveValue("rack 4!");
  });

  it("keeps editing when the window loses focus while a button has the focus", async () => {
    const onSave = vi.fn();
    await editBeforeButton(onSave);
    await userEvent.tab();

    fireEvent.blur(screen.getByRole("button", { name: "Save" }));

    expect(screen.getByRole("textbox")).toHaveValue("rack 4!");
    expect(onSave).not.toHaveBeenCalled();
  });

  it.each([true, false])("keeps editing when the window loses focus (multiline: %s)", async (multiline) => {
    const onSave = vi.fn();
    render(<InlineEditText value="old" onSave={onSave} multiline={multiline} />);
    await userEvent.click(screen.getByRole("button", { name: /^edit$/i }));
    await userEvent.type(screen.getByRole("textbox"), " draft");

    // The field gets a blur event but stays the document's active element.
    fireEvent.blur(screen.getByRole("textbox"));

    expect(screen.getByRole("textbox")).toHaveValue("old draft");
    expect(onSave).not.toHaveBeenCalled();
  });

  // ── Disabled state ──────────────────────────────────────────

  it("does not enter edit mode when disabled", async () => {
    render(<InlineEditText value="locked" onSave={vi.fn()} disabled />);
    // Only the display button is in the DOM when disabled (no pencil button rendered)
    const btn = screen.getByRole("button", { name: /^edit$/i });
    await userEvent.click(btn);
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });
});

describe("InlineEditText with a draft and the global shortcuts", () => {
  function Page({ multiline }: { multiline: boolean }) {
    const { showHelp } = useKeyboardShortcuts();
    return (
      <>
        {showHelp && <p>help overlay</p>}
        <InlineEditText value="router" multiline={multiline} onSave={vi.fn()} />
        <input aria-label="Filter" />
      </>
    );
  }
  // Search takes the focus when it opens, which is what loses a draft.
  const search = vi.fn(() => screen.getByRole("textbox", { name: "Filter" }).focus());
  beforeEach(() => {
    search.mockClear();
    document.addEventListener("search-requested", search);
  });
  afterEach(() => document.removeEventListener("search-requested", search));

  it.each([
    [false, "Edit value"],
    [true, "Edit notes"],
  ])("keeps a changed value when Cmd/Ctrl+K is pressed (multiline: %s)", async (multiline, name) => {
    const user = userEvent.setup();
    await renderWithRouter(<Page multiline={multiline} />);
    await user.click(screen.getByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name }), "-2");

    await user.keyboard("{Control>}k{/Control}{Meta>}k{/Meta}");

    expect(search).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name })).toHaveValue("router-2");
  });

  it("holds back the other shortcuts from the editor's buttons too", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<Page multiline={false} />);
    await user.click(screen.getByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Edit value" }), "-2");
    act(() => screen.getByRole("button", { name: "Cancel" }).focus());

    await user.keyboard("?{Control>}k{/Control}");

    expect(screen.queryByText("help overlay")).not.toBeInTheDocument();
    expect(search).not.toHaveBeenCalled();
    expect(screen.getByRole("textbox", { name: "Edit value" })).toHaveValue("router-2");
  });

  it("still opens search from an unchanged editor and from a filter box", async () => {
    const user = userEvent.setup();
    await renderWithRouter(<Page multiline={false} />);
    await user.click(screen.getByRole("button", { name: "Edit" }));

    await user.keyboard("{Control>}k{/Control}");
    expect(search).toHaveBeenCalledTimes(1);
    await user.keyboard("{Control>}k{/Control}");
    expect(search).toHaveBeenCalledTimes(2);
  });
});

describe("InlineEditText when the value changed since editing started", () => {
  const conflict = () => new ApiError(409, { message: "host conflict" });

  /** Edits "rack 4" to "rack 4!" and has the first save refused; the value is "rack 5" by then. */
  async function refuseSave(onSave = vi.fn()) {
    onSave.mockRejectedValueOnce(conflict()).mockResolvedValue(undefined);
    const onDraftChange = vi.fn();
    const editor = (value: string) => (
      <InlineEditText value={value} multiline onSave={onSave} onDraftChange={onDraftChange} />
    );
    const { rerender } = render(editor("rack 4"));
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    await userEvent.type(screen.getByRole("textbox"), "!");
    await userEvent.click(document.body);
    rerender(editor("rack 5"));
    return { onSave, onDraftChange, show: (value: string) => rerender(editor(value)) };
  }

  it("keeps the text and shows the current value beside it", async () => {
    await refuseSave();
    expect(screen.getByRole("textbox")).toHaveValue("rack 4!");
    expect(screen.getByRole("alert")).toHaveTextContent("changed since you started editing");
    expect(screen.getByRole("group", { name: "Current text" })).toHaveTextContent("rack 5");
  });

  it("does not replace the current value on leaving the field, and keeps what was typed", async () => {
    const { onSave, onDraftChange } = await refuseSave();
    await userEvent.type(screen.getByRole("textbox"), "?");
    await userEvent.click(document.body);

    expect(onSave).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("textbox")).toHaveValue("rack 4!?");
    expect(onDraftChange).toHaveBeenLastCalledWith(
      { text: "rack 4!?", startValue: "rack 4", error: null, conflict: true },
    );
  });

  it("replaces the value shown on an explicit save", async () => {
    const { onSave } = await refuseSave();
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    expect(onSave).toHaveBeenLastCalledWith("rack 4!", "rack 5");
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  });

  it("keeps the current value on Cancel", async () => {
    const { onSave, onDraftChange } = await refuseSave();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onDraftChange).toHaveBeenLastCalledWith(null);
    expect(screen.getByText("rack 5")).toBeInTheDocument();
  });

  it("says so when the value was cleared", async () => {
    const { show } = await refuseSave();
    show("");
    expect(screen.getByRole("group", { name: "Current text" })).toHaveTextContent("Empty");
  });

  it("does not present the old value as the current one when that did not load", async () => {
    const { show } = await refuseSave();
    show("rack 4");
    expect(screen.getByRole("alert")).toHaveTextContent("could not be loaded");
    expect(screen.queryByRole("group", { name: "Current text" })).not.toBeInTheDocument();
  });

  it("stays in conflict when the next save fails for another reason", async () => {
    const { onSave } = await refuseSave();
    onSave.mockReset().mockRejectedValue(new Error("Network error"));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(screen.getByText("Network error")).toBeInTheDocument();

    await userEvent.click(document.body);
    expect(onSave).toHaveBeenCalledTimes(1);
  });

  it("leaves no draft of a save the user cancelled while it ran", async () => {
    let refuse!: (err: Error) => void;
    const onDraftChange = vi.fn();
    render(
      <InlineEditText
        value="rack 4"
        multiline
        onSave={() => new Promise((_, reject) => { refuse = reject; })}
        onDraftChange={onDraftChange}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    await userEvent.type(screen.getByRole("textbox"), "!{Control>}{Enter}{/Control}");
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await act(async () => refuse(conflict()));
    expect(onDraftChange).toHaveBeenLastCalledWith(null);
  });

  it("does not report a discard when nothing was changed", async () => {
    const onDraftChange = vi.fn();
    render(<InlineEditText value="rack 4" multiline onSave={vi.fn()} onDraftChange={onDraftChange} />);
    await userEvent.click(screen.getByRole("button", { name: "Edit" }));
    await userEvent.keyboard("{Escape}");
    expect(onDraftChange).not.toHaveBeenCalled();
  });
});
