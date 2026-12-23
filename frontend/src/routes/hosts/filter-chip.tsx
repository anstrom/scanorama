import type { ReactNode } from "react";
import { X } from "lucide-react";

interface FilterChipProps {
  label: string;
  /** Accessible name of the remove button. */
  clearLabel: string;
  onClear: () => void;
  children: ReactNode;
}

/** A filter that is set outside the toolbar's inputs, with a button to remove it. */
export function FilterChip({ label, clearLabel, onClear, children }: FilterChipProps) {
  return (
    <div className="flex items-center gap-2 flex-wrap">
      <span className="text-xs text-text-muted">{label}</span>
      <div className="flex items-center gap-1 px-2 py-0.5 rounded-full bg-accent/15 border border-accent/30 text-xs text-accent">
        <span>{children}</span>
        <button
          type="button"
          aria-label={clearLabel}
          onClick={onClear}
          className="ml-1 hover:text-accent/60 transition-colors"
        >
          <X className="h-3 w-3" />
        </button>
      </div>
    </div>
  );
}
