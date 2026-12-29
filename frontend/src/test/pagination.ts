import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect } from "vitest";

/** Exercise the page boundary and the single-page selector on a small table. */
export async function expectTablePagination(total: number) {
  const user = userEvent.setup();
  const rows = () => screen.getByRole("table").querySelectorAll("tbody tr");
  const size = () => screen.getByLabelText("Rows per page");
  expect(size()).toHaveValue("25");
  expect(rows()).toHaveLength(25);
  await user.click(screen.getByLabelText("Next page"));
  expect(rows()).toHaveLength(total - 25);
  await user.selectOptions(size(), "100");
  expect(screen.getByText("Page 1 of 1")).toBeVisible();
  expect(rows()).toHaveLength(total);
  await user.selectOptions(size(), "25");
  expect(screen.getByText("Page 1 of 2")).toBeVisible();
  expect(rows()).toHaveLength(25);
}
