import type { ColumnToggleProps } from "./column-toggle";
import { cn } from "../lib/utils";

/** A checkbox per table column, for a panel such as the one of MoreMenu. */
export function ColumnChoices({ columns, visibility, onToggle }: ColumnToggleProps) {
  return columns.map((column) => (
    <label
      key={column.key}
      className={cn(
        "flex items-center gap-2 px-3 py-1.5 text-xs text-text-primary",
        column.alwaysVisible ? "cursor-not-allowed opacity-50" : "cursor-pointer hover:bg-surface-raised",
      )}
    >
      <input
        type="checkbox"
        checked={visibility[column.key] ?? column.defaultVisible ?? true}
        disabled={column.alwaysVisible}
        onChange={() => onToggle(column.key)}
        className="h-3 w-3 rounded border-border accent-accent"
      />
      {column.label}
    </label>
  ));
}
