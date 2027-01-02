import type { ButtonHTMLAttributes, Ref } from "react";
import { SlidersHorizontal } from "lucide-react";
import { cn } from "../lib/utils";

interface FiltersButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  /** How many of the filters behind the button are in use. */
  count: number;
  open: boolean;
  /** The id of the panel it shows. */
  panelId: string;
  ref?: Ref<HTMLButtonElement>;
}

/** Shows or hides a page's filter panel and tells how many filters are in use. */
export function FiltersButton({ count, open, panelId, className, ...props }: FiltersButtonProps) {
  return (
    <button
      type="button"
      aria-expanded={open}
      aria-controls={panelId}
      className={cn(
        "flex h-7 shrink-0 items-center gap-1.5 rounded border px-2.5 text-xs transition-colors",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/50",
        count > 0
          ? "border-accent bg-accent/10 font-medium text-accent"
          : "border-border-strong text-text-secondary hover:bg-surface-raised hover:text-text-primary",
        open && count === 0 && "bg-surface-raised text-text-primary",
        className,
      )}
      {...props}
    >
      <SlidersHorizontal className="h-3.5 w-3.5 max-sm:hidden" aria-hidden />
      {count > 0 ? `Filters: ${count}` : "Filters"}
    </button>
  );
}
