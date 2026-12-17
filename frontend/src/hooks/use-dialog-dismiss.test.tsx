import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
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
