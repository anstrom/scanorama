// Building blocks shared by the sections of the home page.
import type { ReactNode } from "react";
import { Skeleton } from "../../components/skeleton";
import { cn } from "../../lib/utils";

/** An underlined link beside a heading or in running text. */
export const textLink =
  "text-text-secondary underline underline-offset-3 decoration-border-strong hover:text-text-primary " +
  "rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50";

export const rowLink =
  "grid items-center gap-x-2.5 gap-y-1 px-3.5 py-2 text-xs text-text-secondary hover:bg-surface-raised/50 " +
  "focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent";

export function Section({
  title,
  link,
  children,
}: {
  title: string;
  link?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section aria-label={title} className="@container min-w-0">
      <div className="flex items-baseline justify-between gap-3 mb-2.5">
        <h2 className="text-sm font-semibold [font-stretch:115%] text-text-primary">{title}</h2>
        {link && <span className="text-xs shrink-0">{link}</span>}
      </div>
      <div className="overflow-hidden rounded-lg border border-border bg-surface">{children}</div>
    </section>
  );
}

export function RowSkeletons({ count = 3 }: { count?: number }) {
  return (
    <div className="space-y-4 p-3.5" data-testid="rows-loading">
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className="space-y-1.5">
          <Skeleton className="h-3.5 w-3/5" />
          <Skeleton className="h-3 w-2/5" />
        </div>
      ))}
    </div>
  );
}

export function LoadError({
  message,
  onRetry,
  className,
}: {
  message: string;
  onRetry?: () => void;
  className?: string;
}) {
  return (
    <p role="alert" className={cn("text-xs text-danger px-3.5 py-2", className)}>
      {message}{" "}
      {onRetry && (
        <button type="button" onClick={onRetry} className={textLink}>
          Retry
        </button>
      )}
    </p>
  );
}

export function EmptyText({ children }: { children: ReactNode }) {
  return <p className="text-xs text-text-secondary px-3.5 py-2">{children}</p>;
}
