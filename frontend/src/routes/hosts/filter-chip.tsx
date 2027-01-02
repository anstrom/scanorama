import type { ReactNode } from "react";
import { X } from "lucide-react";

interface FilterChipProps {
  /** What the filter is about. Without it, give clearLabel. */
  label?: string;
  /** Accessible name of the remove button, if not "Clear <label> filter". */
  clearLabel?: string;
  onClear: () => void;
  /** The filter's value. */
  children: ReactNode;
}

/** A filter in use, with a button to remove it. */
export function FilterChip({ label, clearLabel = `Clear ${label} filter`, onClear, children }: FilterChipProps) {
  return (
    <div className="flex h-7 w-fit min-w-0 max-w-full items-center rounded-full border border-accent/30 bg-accent/15 pl-2.5 pr-1 text-xs text-accent">
      {label && <span className="mr-1 shrink-0">{label}:</span>}
      <span className="max-w-64 truncate font-medium">{children}</span>
      <button
        type="button"
        aria-label={clearLabel}
        onClick={onClear}
        className="ml-0.5 shrink-0 rounded-full p-1 transition-colors hover:bg-accent/20 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-accent"
      >
        <X className="h-3 w-3" aria-hidden />
      </button>
    </div>
  );
}
