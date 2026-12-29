import { PAGE_SIZES } from "../lib/pagination";
import { cn } from "../lib/utils";

interface PaginationBarProps {
  page: number;
  totalPages: number;
  onPrev: () => void;
  onNext: () => void;
  /** Shown beside the page number, e.g. "12 of 58 hosts". */
  summary?: string;
  /** With onPageSizeChange, shows a rows-per-page select. */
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
  pageSizes = PAGE_SIZES,
  onPageSizeChange,
  className,
}: PaginationBarProps) {
  const isFirst = page <= 1;
  const isLast = page >= totalPages;
  const hasPageSize = pageSize !== undefined && onPageSizeChange;

  return (
    <div className={cn("@container pt-3 border-t border-border", className)}>
      {/* A narrow bar with a summary or a select puts the page info above the buttons. */}
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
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

        <span
          className={cn(
            "flex flex-wrap items-center justify-center gap-x-3 gap-y-1",
            "text-xs text-text-muted tabular-nums",
            (summary || hasPageSize) && "@max-md:order-first @max-md:w-full",
          )}
        >
          {summary && <span>{summary}</span>}
          <span>
            Page {page} of {totalPages}
          </span>
          {hasPageSize && (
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
    </div>
  );
}
