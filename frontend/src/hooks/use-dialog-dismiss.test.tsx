import { useRef, useState, type ReactNode } from "react";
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

it.each([
  ["traps focus", true, "true"],
  ["leaves the page usable", false, null],
])("declares itself modal only when it %s", (_name, trapFocus, expected) => {
  function Surface() {
    return <div role="dialog" {...useDialogDismiss(() => {}, { trapFocus })} />;
  }
  render(<Surface />);
  expect(screen.getByRole("dialog").getAttribute("aria-modal")).toBe(expected);
});

describe("when the opener cannot take the focus back", () => {
  const CHANGES = ["remove row", "disable opener", "remove table", "nothing"] as const;
  type Change = (typeof CHANGES)[number];

  function Dialog({ returnFocusTo, onChoose }: { returnFocusTo?: string; onChoose: (next: Change) => void }) {
    const dismiss = useDialogDismiss(() => onChoose("nothing"), { returnFocusTo });
    return (
      <div role="dialog" {...dismiss}>
        {CHANGES.map((next) => (
          <button key={next} onClick={() => onChoose(next)}>{next}</button>
        ))}
      </div>
    );
  }

  /** A table whose row opens a dialog, which can take the row or table away. */
  function Surface({ openAtStart = false, returnFocusTo }: { openAtStart?: boolean; returnFocusTo?: string }) {
    const [open, setOpen] = useState(openAtStart);
    const [change, setChange] = useState<Change>("nothing");
    return (
      <main>
        {change !== "remove table" && (
          <div data-table-nav tabIndex={0} aria-label="Things">
            {change !== "remove row" && (
              <button disabled={change === "disable opener"} onClick={() => setOpen(true)}>Open</button>
            )}
          </div>
        )}
        {open && (
          <Dialog returnFocusTo={returnFocusTo} onChoose={(next) => { setChange(next); setOpen(false); }} />
        )}
      </main>
    );
  }

  async function openAndChoose(change: Change) {
    const user = userEvent.setup();
    render(<Surface />);
    await user.click(screen.getByText("Open"));
    await user.click(screen.getByText(change));
    expect(screen.queryByRole("dialog")).toBeNull();
  }

  it.each<Change>(["remove row", "disable opener"])("goes to the opener's table (%s)", async (change) => {
    await openAndChoose(change);
    expect(screen.getByLabelText("Things")).toHaveFocus();
  });

  it("goes to the page when the table is gone too", async () => {
    await openAndChoose("remove table");
    expect(screen.getByRole("main")).toHaveFocus();
  });

  // Opened by a link from another page, so there was no opener to remember.
  it.each([
    ["[data-table-nav]", "Things"],
    [undefined, undefined],
  ])("goes to the table it names, else the page (%s)", async (returnFocusTo, label) => {
    const user = userEvent.setup();
    render(<Surface openAtStart returnFocusTo={returnFocusTo} />);

    await user.keyboard("{Escape}");

    expect(label ? screen.getByLabelText(label) : screen.getByRole("main")).toHaveFocus();
  });

  /** A page whose row leads to another page, which opens the dialog at once from cached data. */
  function Pages({ returnFocusTo }: { returnFocusTo?: string }) {
    const [left, setLeft] = useState(false);
    if (left) return <Surface openAtStart returnFocusTo={returnFocusTo} />;
    return (
      <div data-table-nav tabIndex={0} aria-label="Left behind">
        <button onClick={() => setLeft(true)}>Leave</button>
      </div>
    );
  }

  // The dialog first renders while the page being left, and the focus in its
  // table, is still in the document.
  it.each([
    ["[data-table-nav]", "Things"],
    [undefined, undefined],
  ])("goes to the table it names, else the page, once the opener's page is gone (%s)", async (returnFocusTo, label) => {
    const user = userEvent.setup();
    render(<Pages returnFocusTo={returnFocusTo} />);
    await user.click(screen.getByText("Leave"));
    expect(screen.queryByLabelText("Left behind")).toBeNull();

    await user.keyboard("{Escape}");

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(label ? screen.getByLabelText(label) : screen.getByRole("main")).toHaveFocus();
  });

  // Browser Back with the dialog open: its page goes, and the dialog with it,
  // in the same commit that brings in a page with a table of its own.
  it.each([
    ["opened from another page", false],
    ["opened with no table focused", true],
  ])("leaves the next page's table alone when its own page goes away (%s)", async (_name, openAtStart) => {
    const user = userEvent.setup();
    function Routes() {
      const [route, setRoute] = useState<"from" | "own" | "next">(openAtStart ? "own" : "from");
      return (
        <main>
          {route === "from" && (
            <div key="from" data-table-nav tabIndex={0}>
              <button onClick={() => setRoute("own")}>Leave</button>
            </div>
          )}
          {route === "own" && (
            <section key="own">
              <Surface openAtStart returnFocusTo="[data-table-nav]" />
              <button onClick={() => setRoute("next")}>Back</button>
            </section>
          )}
          {route === "next" && <div key="next" data-table-nav tabIndex={0} aria-label="Unrelated" />}
        </main>
      );
    }
    render(<Routes />);
    if (!openAtStart) await user.click(screen.getByText("Leave"));

    await user.click(screen.getByText("Back"));

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.getByLabelText("Unrelated")).not.toHaveFocus();
    expect(screen.getByRole("main")).toHaveFocus();
  });
});

function DeletingDialog({ close }: { close: () => void }) {
  const itemDeleted = useRef(false);
  const dismiss = useDialogDismiss(close, { itemDeleted });
  return (
    <div role="dialog" {...dismiss}>
      <button
        onClick={() => {
          itemDeleted.current = true;
          close();
        }}
      >
        Delete
      </button>
    </div>
  );
}

function DeletingPage() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div data-table-nav tabIndex={0} aria-label="Things">
        <button onClick={() => setOpen(true)}>Open</button>
      </div>
      {open && <DeletingDialog close={() => setOpen(false)} />}
    </>
  );
}

// The row, and the opener in it, stay until the list has refetched.
it("goes to the table, not the opener, once the dialog's item is deleted", async () => {
  const user = userEvent.setup();
  render(<DeletingPage />);
  await user.click(screen.getByText("Open"));

  await user.click(screen.getByText("Delete"));

  expect(screen.getByLabelText("Things")).toHaveFocus();
});

describe("when the opener was inside a dialog that stays open", () => {
  function InnerDialog({ close, removeOpener }: { close: () => void; removeOpener: () => void }) {
    const itemDeleted = useRef(false);
    const dismiss = useDialogDismiss(close, { itemDeleted });
    return (
      <div role="dialog" aria-label="Inner" {...dismiss}>
        <button
          onClick={() => {
            itemDeleted.current = true;
            close();
          }}
        >
          Delete
        </button>
        <button
          onClick={() => {
            removeOpener();
            close();
          }}
        >
          Filter out
        </button>
      </div>
    );
  }

  /** A card list, not a table, whose cards open a second dialog. */
  function Cards() {
    const [open, setOpen] = useState(false);
    const [listed, setListed] = useState(true);
    return (
      <>
        <button>First</button>
        {listed && <button onClick={() => setOpen(true)}>Card</button>}
        {open && <InnerDialog close={() => setOpen(false)} removeOpener={() => setListed(false)} />}
      </>
    );
  }

  function OuterDialog({ close }: { close: () => void }) {
    return (
      <div role="dialog" aria-label="Outer" {...useDialogDismiss(close)}>
        <Cards />
      </div>
    );
  }

  function Nested() {
    const [open, setOpen] = useState(true);
    return <main>{open && <OuterDialog close={() => setOpen(false)} />}</main>;
  }

  it.each(["Delete", "Filter out"])("keeps focus in it, so Escape closes it (%s)", async (action) => {
    const user = userEvent.setup();
    render(<Nested />);
    await user.click(screen.getByText("Card"));

    await user.click(screen.getByText(action));

    expect(screen.getByRole("dialog", { name: "Outer" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("goes to its first control when the dialog itself takes no focus", async () => {
    const user = userEvent.setup();
    render(
      <main>
        <div role="dialog" aria-label="Plain">
          <Cards />
        </div>
      </main>,
    );
    await user.click(screen.getByText("Card"));

    await user.click(screen.getByText("Delete"));

    expect(screen.getByText("First")).toHaveFocus();
  });
});
