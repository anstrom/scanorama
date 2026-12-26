import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import {
  DataTable,
  SortTh,
  TableCard,
  TableHead,
  TableMessage,
  Td,
  Th,
} from "./data-table";
import { tableStyles } from "../lib/table-styles";

function renderTable(body: React.ReactNode, footer?: React.ReactNode) {
  return render(
    <TableCard footer={footer}>
      <DataTable aria-label="Things">
        <TableHead>
          <Th>Name</Th>
          <SortTh
            label="Age"
            column="age"
            sortBy="age"
            sortOrder="asc"
            onSort={vi.fn()}
          />
        </TableHead>
        <tbody>{body}</tbody>
      </DataTable>
    </TableCard>,
  );
}

describe("DataTable primitives", () => {
  it("keeps visually hidden labels inside the scroll wrapper", () => {
    renderTable(null);
    // sr-only is absolutely positioned: without a positioned wrapper it is laid
    // out against the page and widens it.
    expect(screen.getByRole("table").parentElement).toHaveClass("relative", "overflow-x-auto");
  });

  it("renders headers and cells with the shared compact classes", () => {
    renderTable(
      <tr>
        <Td>alpha</Td>
        <Td className="font-mono">1</Td>
      </tr>,
    );
    const name = screen.getByRole("columnheader", { name: "Name" });
    const age = screen.getByRole("columnheader", { name: "Age" });
    for (const cls of tableStyles.th.split(" ")) {
      expect(name).toHaveClass(cls);
    }
    // The sorted column swaps the muted header colour for the primary one.
    expect(age).toHaveClass("px-3", "py-2", "uppercase", "text-text-primary");
    expect(age).not.toHaveClass("pr-4", "py-3");
    const cell = screen.getByRole("cell", { name: "1" });
    expect(cell).toHaveClass("font-mono", "px-3", "py-1.5");
    expect(screen.getByRole("table", { name: "Things" })).toHaveClass("text-xs");
  });

  it("sortable header keeps its click behaviour", () => {
    const onSort = vi.fn();
    render(
      <table>
        <TableHead>
          <SortTh
            label="Age"
            column="age"
            sortBy="name"
            sortOrder="asc"
            onSort={onSort}
          />
        </TableHead>
      </table>,
    );
    fireEvent.click(screen.getByRole("columnheader", { name: "Age" }));
    expect(onSort).toHaveBeenCalledWith("age");
  });

  it("renders a muted message row spanning all columns", () => {
    renderTable(<TableMessage colSpan={2}>Nothing here.</TableMessage>);
    const cell = screen.getByRole("cell", { name: "Nothing here." });
    expect(cell).toHaveAttribute("colspan", "2");
    expect(cell).toHaveClass("text-text-muted");
  });

  it("renders an error message row in the danger tone", () => {
    renderTable(
      <TableMessage colSpan={2} tone="danger">
        Failed to load.
      </TableMessage>,
    );
    expect(screen.getByRole("cell", { name: "Failed to load." })).toHaveClass(
      "text-danger",
    );
  });

  it("renders the footer only when given", () => {
    const { rerender } = renderTable(null, <span>Page 1 of 2</span>);
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
    rerender(
      <TableCard>
        <DataTable />
      </TableCard>,
    );
    expect(screen.queryByText("Page 1 of 2")).not.toBeInTheDocument();
  });

  it("renders no footer wrapper for a false footer", () => {
    const { container } = render(
      <TableCard footer={false}>
        <DataTable />
      </TableCard>,
    );
    const card = container.firstElementChild;
    expect(card?.children).toHaveLength(1);
  });
});
