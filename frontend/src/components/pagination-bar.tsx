import { cn } from "../lib/utils";

interface PaginationBarProps {
  page: number;
  totalPages: number;
  onPrev: () => void;
  onNext: () => void;
  /** Shown beside the page number, e.g. "12 of 58 hosts". */
  summary?: string;
  /** With pageSizes and onPageSizeChange, shows a rows-per-page select. */
  pageSize?: number;
  pageSizes?: readonly number[];
  onPageSizeChange?: (size: number) => void;
  className?: string;
}

export function PaginationBar({
  page,
  totalPages,
  onPrev,
  onNext,
  summary,
  pageSize,
  pageSizes,
  onPageSizeChange,
  className,
}: PaginationBarProps) {
  const isFirst = page <= 1;
  const isLast = page >= totalPages;

  return (
    <div
      className={cn(
        "flex items-center justify-between gap-4 pt-3 border-t border-border",
        className,
      )}
    >
      <button
        type="button"
        onClick={onPrev}
        disabled={isFirst}
        className={cn(
          "px-3 py-1.5 rounded text-xs font-medium transition-colors",
          "border border-border",
          isFirst
            ? "text-text-muted bg-surface cursor-not-allowed opacity-50"
            : "text-text-secondary bg-surface hover:bg-surface-raised hover:text-text-primary cursor-pointer",
        )}
        aria-label="Previous page"
      >
        Previous
      </button>

      <span className="flex items-center gap-3 text-xs text-text-muted tabular-nums">
        {summary && <span>{summary}</span>}
        <span>
          Page {page} of {totalPages}
        </span>
        {pageSizes && pageSize !== undefined && onPageSizeChange && (
          <select
            value={pageSize}
            onChange={(e) => onPageSizeChange(Number(e.target.value))}
            aria-label="Rows per page"
            className="h-6 rounded border border-border bg-surface px-1 text-xs text-text-secondary"
          >
            {pageSizes.map((n) => (
              <option key={n} value={n}>
                {n} per page
              </option>
            ))}
          </select>
        )}
      </span>

      <button
        type="button"
        onClick={onNext}
        disabled={isLast}
        className={cn(
          "px-3 py-1.5 rounded text-xs font-medium transition-colors",
          "border border-border",
          isLast
            ? "text-text-muted bg-surface cursor-not-allowed opacity-50"
            : "text-text-secondary bg-surface hover:bg-surface-raised hover:text-text-primary cursor-pointer",
        )}
        aria-label="Next page"
      >
        Next
      </button>
    </div>
  );
}
