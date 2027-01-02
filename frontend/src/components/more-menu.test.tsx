import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { MoreMenu } from "./more-menu";

const button = () => screen.getByRole("button", { name: "More" });
const panel = <label><input type="checkbox" /> Address</label>;

describe("MoreMenu", () => {
  it("moves through the entries with the keyboard and wraps", async () => {
    render(<MoreMenu items={["One", "Two", "Three"].map((label) => ({ label, onSelect: vi.fn() }))} />);
    button().focus();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("menuitem", { name: "One" })).toHaveFocus();
    await userEvent.keyboard("{ArrowUp}");
    expect(screen.getByRole("menuitem", { name: "Three" })).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Two" })).toHaveFocus();
    await userEvent.keyboard("{End}");
    expect(screen.getByRole("menuitem", { name: "Three" })).toHaveFocus();
    await userEvent.keyboard("{Home}");
    expect(screen.getByRole("menuitem", { name: "One" })).toHaveFocus();
  });

  it("opens at the last entry with the up arrow", async () => {
    render(<MoreMenu items={[{ label: "One", onSelect: vi.fn() }, { label: "Two", onSelect: vi.fn() }]} />);
    button().focus();
    await userEvent.keyboard("{ArrowUp}");
    expect(screen.getByRole("menuitem", { name: "Two" })).toHaveFocus();
  });

  it("closes on Escape, returns focus, and keeps the key from what is around it", async () => {
    const around = vi.fn();
    render(<div onKeyDown={around}><MoreMenu items={[{ label: "One", onSelect: vi.fn() }]} /></div>);
    await userEvent.click(button());
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(button()).toHaveFocus();
    expect(button()).toHaveAttribute("aria-expanded", "false");
    expect(around).not.toHaveBeenCalled();
  });

  it("closes on Tab and on a click outside", async () => {
    render(<><MoreMenu items={[{ label: "One", onSelect: vi.fn() }]} /><button>Next</button></>);
    await userEvent.click(button());
    await userEvent.tab();
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next" })).toHaveFocus();
    await userEvent.click(button());
    await userEvent.click(document.body);
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("opens an entry's panel, which Escape closes", async () => {
    render(<MoreMenu items={[{ label: "Choose columns", panel }]} />);
    await userEvent.click(button());
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("group", { name: "Choose columns" })).toBeInTheDocument();
    const box = screen.getByRole("checkbox", { name: "Address" });
    expect(box).toHaveFocus();
    await userEvent.keyboard(" ");
    expect(box).toBeChecked();
    await userEvent.keyboard("{Escape}");
    expect(box).not.toBeInTheDocument();
    expect(button()).toHaveFocus();
  });

  it("closes a panel when Tab leaves it or its entry goes away", async () => {
    const { rerender } = render(<><MoreMenu items={[{ label: "Columns", panel }]} /><button>Next</button></>);
    await userEvent.click(button());
    await userEvent.keyboard("{Enter}");
    await userEvent.tab();
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
    await userEvent.click(button());
    await userEvent.keyboard("{Enter}");
    rerender(<MoreMenu items={[{ label: "Other", onSelect: vi.fn() }]} />);
    expect(button()).toHaveAttribute("aria-expanded", "false");
    await userEvent.click(button());
    expect(screen.getByRole("menuitem", { name: "Other" })).toHaveFocus();
  });

  it("gets the focus back from a dialog an entry opened", async () => {
    function Dialog({ onClose }: { onClose: () => void }) {
      return <div role="dialog" {...useDialogDismiss(onClose)}>Dialog</div>;
    }
    function Page() {
      const [open, setOpen] = useState(false);
      return <><MoreMenu items={[{ label: "Open", onSelect: () => setOpen(true) }]} />{open && <Dialog onClose={() => setOpen(false)} />}</>;
    }
    render(<Page />);
    await userEvent.click(button());
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("dialog")).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(button()).toHaveFocus();
  });

  it("shows nothing without entries", () => {
    const { container } = render(<MoreMenu items={[]} />);
    expect(container).toBeEmptyDOMElement();
  });
});
