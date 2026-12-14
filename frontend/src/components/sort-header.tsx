import type { KeyboardEvent } from "react";
import { ChevronDown, ChevronUp, ChevronsUpDown } from "lucide-react";
import { cn } from "../lib/utils";

export type SortOrder = "asc" | "desc";

export interface SortHeaderProps {
  label: string;
  column: string;
  sortBy: string;
  sortOrder: SortOrder;
  onSort: (col: string) => void;
  className?: string;
}

export function SortHeader({
  label,
  column,
  sortBy,
  sortOrder,
  onSort,
  className,
}: SortHeaderProps) {
  const active = sortBy === column;

  function handleKeyDown(e: KeyboardEvent<HTMLTableCellElement>) {
    if (e.key !== "Enter" && e.key !== " ") return;
    e.preventDefault();
    // Keep the table's row navigation from also handling the key.
    e.stopPropagation();
    onSort(column);
  }

  return (
    <th
      onClick={() => onSort(column)}
      onKeyDown={handleKeyDown}
      tabIndex={0}
      aria-sort={
        active ? (sortOrder === "asc" ? "ascending" : "descending") : "none"
      }
      className={cn(
        "text-left font-medium text-text-muted py-3 pr-4",
        "cursor-pointer select-none hover:text-text-primary transition-colors whitespace-nowrap",
        "focus:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-accent",
        className,
        active && "text-text-primary",
      )}
    >
      <span className="inline-flex items-center gap-1">
        {label}
        {active ? (
          sortOrder === "asc" ? (
            <ChevronUp className="h-3 w-3 shrink-0" aria-hidden />
          ) : (
            <ChevronDown className="h-3 w-3 shrink-0" aria-hidden />
          )
        ) : (
          <ChevronsUpDown className="h-3 w-3 shrink-0 opacity-30" aria-hidden />
        )}
      </span>
    </th>
  );
}
