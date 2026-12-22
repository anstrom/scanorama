import { useState, type ReactNode } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { useDialogDismiss } from "./use-dialog-dismiss";

function Form({ close }: { close: () => void }) {
  const dismiss = useDialogDismiss(close);
  return (
    <div role="dialog" {...dismiss}>
      <input autoFocus />
      <input type="radio" />
      <button onKeyDown={(e) => e.preventDefault()}>Dropdown</button>
    </div>
  );
}

function Page() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button onClick={() => setOpen(true)}>Open</button>
      {open && <Form close={() => setOpen(false)} />}
    </>
  );
}

it.each(["textbox", "radio"])("restores the opener on Escape from a %s", async (role) => {
  const user = userEvent.setup();
  render(<Page />);
  const opener = screen.getByText("Open");
  await user.click(opener);
  await user.click(screen.getByRole(role));
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(opener).toHaveFocus();
});

it("leaves a dialog open when its dropdown consumes Escape", async () => {
  const user = userEvent.setup();
  render(<Page />);
  await user.click(screen.getByText("Open"));
  await user.click(screen.getByText("Dropdown"));
  await user.keyboard("{Escape}");
  expect(screen.getByRole("dialog")).toBeVisible();
});

describe("Tab", () => {
  function Dialog({ close = () => {}, children }: { close?: () => void; children?: ReactNode }) {
    return (
      <div role="dialog" {...useDialogDismiss(close)}>
        {children}
      </div>
    );
  }
  const field = (name: string) => screen.getByRole("textbox", { name });

  it("wraps at both ends, past disabled and untabbable controls", async () => {
    const user = userEvent.setup();
    render(
      <>
        <input aria-label="before" />
        <Dialog>
          <button disabled>Disabled first</button>
          <input aria-label="first" />
          <input aria-label="middle" />
          <input aria-label="last" />
          <button tabIndex={-1}>Untabbable last</button>
        </Dialog>
        <input aria-label="after" />
      </>,
    );
    expect(screen.getByRole("dialog")).toHaveFocus();
    await user.tab({ shift: true });
    expect(field("last")).toHaveFocus();
    await user.tab();
    expect(field("first")).toHaveFocus();
    await user.tab();
    expect(field("middle")).toHaveFocus();
    await user.tab({ shift: true });
    await user.tab({ shift: true });
    expect(field("last")).toHaveFocus();
  });

  it("stays on a dialog with nothing to focus", async () => {
    const user = userEvent.setup();
    render(
      <>
        <Dialog />
        <input aria-label="after" />
      </>,
    );
    await user.tab();
    expect(screen.getByRole("dialog")).toHaveFocus();
  });

  // A focused control that is removed drops focus to the body.
  function Confirm({ close }: { close: () => void }) {
    const [asked, setAsked] = useState(false);
    return (
      <Dialog close={close}>
        {asked ? (
          <button key="yes">Yes</button>
        ) : (
          <button key="delete" onClick={() => setAsked(true)}>
            Delete
          </button>
        )}
      </Dialog>
    );
  }

  it("answers the keyboard after the focused control is removed", async () => {
    const user = userEvent.setup();
    const close = vi.fn();
    render(
      <>
        <input aria-label="before" />
        <Confirm close={close} />
      </>,
    );
    await user.click(screen.getByText("Delete"));
    expect(document.body).toHaveFocus();
    await user.tab();
    expect(screen.getByText("Yes")).toHaveFocus();

    screen.getByText("Yes").blur();
    await user.keyboard("{Escape}");
    expect(close).toHaveBeenCalledOnce();
  });

  it("leaves lost focus to the topmost dialog", async () => {
    const user = userEvent.setup();
    const closeBelow = vi.fn();
    const closeTop = vi.fn();
    render(
      <>
        <Dialog close={closeBelow} />
        <Dialog close={closeTop} />
      </>,
    );
    (document.activeElement as HTMLElement).blur();
    await user.keyboard("{Escape}");
    expect(closeTop).toHaveBeenCalledOnce();
    expect(closeBelow).not.toHaveBeenCalled();
  });
});

it("lets Tab leave a dialog that does not trap focus, and still closes on Escape", async () => {
  const user = userEvent.setup();
  const close = vi.fn();
  function Drawer() {
    return (
      <div role="dialog" {...useDialogDismiss(close, { trapFocus: false })}>
        <button>Inside</button>
      </div>
    );
  }
  render(
    <>
      <Drawer />
      <button>Outside</button>
    </>,
  );
  await user.tab();
  await user.tab();
  expect(screen.getByRole("button", { name: "Outside" })).toHaveFocus();
  await user.click(screen.getByRole("button", { name: "Inside" }));
  await user.keyboard("{Escape}");
  expect(close).toHaveBeenCalledTimes(1);
});

it("closes only the modal opened above a drawer", async () => {
  const user = userEvent.setup();
  const closeDrawer = vi.fn();
  function Modal({ close }: { close: () => void }) {
    return <div role="dialog" aria-label="Modal" {...useDialogDismiss(close)} />;
  }
  function Drawer() {
    const [modal, setModal] = useState(false);
    return (
      <>
        <div role="dialog" aria-label="Drawer" {...useDialogDismiss(closeDrawer, { trapFocus: false })}>
          <button onClick={() => setModal(true)}>Scan</button>
        </div>
        {modal && <Modal close={() => setModal(false)} />}
      </>
    );
  }
  render(<Drawer />);
  await user.click(screen.getByRole("button", { name: "Scan" }));
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog", { name: "Modal" })).toBeNull();
  expect(closeDrawer).not.toHaveBeenCalled();
});
