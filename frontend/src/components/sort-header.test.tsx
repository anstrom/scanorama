import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { SortHeader } from "./sort-header";

function renderHeader(
  props: Partial<React.ComponentProps<typeof SortHeader>> = {},
) {
  const onSort = vi.fn();
  render(
    <table>
      <thead>
        <tr>
          <SortHeader
            label="Status"
            column="status"
            sortBy="created_at"
            sortOrder="desc"
            onSort={onSort}
            {...props}
          />
        </tr>
      </thead>
    </table>,
  );
  return { onSort, th: screen.getByRole("columnheader", { name: "Status" }) };
}

describe("SortHeader", () => {
  it("sorts by its column when clicked", () => {
    const { onSort, th } = renderHeader();
    fireEvent.click(th);
    expect(onSort).toHaveBeenCalledWith("status");
  });

  it("is reachable by keyboard and sorts on Enter and Space", () => {
    const { onSort, th } = renderHeader();
    expect(th).toHaveAttribute("tabindex", "0");
    fireEvent.keyDown(th, { key: "Enter" });
    fireEvent.keyDown(th, { key: " " });
    expect(onSort).toHaveBeenCalledTimes(2);
  });

  it("ignores other keys", () => {
    const { onSort, th } = renderHeader();
    fireEvent.keyDown(th, { key: "ArrowDown" });
    expect(onSort).not.toHaveBeenCalled();
  });

  it("does not let Enter reach a parent key handler", () => {
    const parentKeyDown = vi.fn();
    const onSort = vi.fn();
    render(
      <div onKeyDown={parentKeyDown}>
        <table>
          <thead>
            <tr>
              <SortHeader
                label="Status"
                column="status"
                sortBy="status"
                sortOrder="asc"
                onSort={onSort}
              />
            </tr>
          </thead>
        </table>
      </div>,
    );
    fireEvent.keyDown(screen.getByRole("columnheader"), { key: "Enter" });
    expect(onSort).toHaveBeenCalledOnce();
    expect(parentKeyDown).not.toHaveBeenCalled();
  });

  it("reports the sort direction through aria-sort", () => {
    const { th } = renderHeader({ sortBy: "status", sortOrder: "asc" });
    expect(th).toHaveAttribute("aria-sort", "ascending");
  });

  it("reports aria-sort none when another column is sorted", () => {
    const { th } = renderHeader();
    expect(th).toHaveAttribute("aria-sort", "none");
  });
});
