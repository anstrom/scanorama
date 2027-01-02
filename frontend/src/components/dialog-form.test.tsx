import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { DialogForm } from "./dialog-form";

it("keeps the error and the buttons out of the part that scrolls", async () => {
  const onSubmit = vi.fn((e: { preventDefault: () => void }) => e.preventDefault());
  render(
    <DialogForm onSubmit={onSubmit} error="Name is required." buttons={<button type="submit">Save</button>}>
      <input aria-label="Name" />
    </DialogForm>,
  );
  const scroller = screen.getByLabelText("Name").closest(".overflow-y-auto");
  const save = screen.getByRole("button", { name: "Save" });

  expect(scroller).not.toBeNull();
  expect(scroller).not.toContainElement(save);
  expect(scroller).not.toContainElement(screen.getByRole("alert"));
  await userEvent.click(save);
  expect(onSubmit).toHaveBeenCalledOnce();
});
