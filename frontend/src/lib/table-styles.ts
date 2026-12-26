import { cn } from "./utils";

/**
 * Class names for the compact list tables (Scans, Hosts, Ports).
 *
 * Use the components below where possible; the constants are exported for
 * cells that need the same look on a non-table element (skeletons, filter
 * controls).
 */
export const tableStyles = {
  card: "bg-surface rounded-lg border border-border overflow-hidden",
  /**
   * Horizontal scroll wrapper around a table. `relative` keeps absolutely
   * positioned content, such as an sr-only header label, inside the wrapper;
   * without it that content widens the page.
   */
  scroll: "relative overflow-x-auto",
  table: "w-full text-xs",
  headRow: "border-b border-border bg-surface-raised/40",
  th: cn(
    "px-3 py-2 text-left align-middle whitespace-nowrap",
    "text-[11px] font-medium uppercase tracking-wide text-text-secondary",
  ),
  td: "px-3 py-1.5 align-middle",
  /** Narrow leading cell holding a row-selection checkbox. */
  checkCell: "w-8 pl-3 pr-1",
  row: "border-b border-border/50 last:border-0",
  rowInteractive: "hover:bg-surface-raised/50 transition-colors cursor-pointer",
  rowFocused: "ring-1 ring-inset ring-accent/60 bg-surface-raised/40",
  message: "px-3 py-8 text-center text-xs",
  footer: "px-3 pb-2",
  /** Keyboard-navigable region wrapping the table. */
  region: "focus:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-accent/60",
} as const;

/** Class names for the filter bar controls above a table. */
export const controlStyles = {
  field: cn(
    "h-7 px-2.5 text-xs rounded border border-border",
    "bg-surface text-text-primary placeholder:text-text-muted",
    "focus:outline-none focus-visible:ring-1 focus-visible:ring-accent focus-visible:border-accent",
  ),
  bar: "flex flex-col sm:flex-row sm:items-center gap-2 flex-wrap",
} as const;
