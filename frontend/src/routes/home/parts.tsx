// Building blocks shared by the sections of the home page.
import type { ReactNode } from "react";
import { Skeleton } from "../../components/skeleton";
import { cn } from "../../lib/utils";

/** An underlined link beside a heading or in running text. */
export const textLink =
  "text-text-secondary underline underline-offset-3 decoration-border-strong hover:text-text-primary " +
  "rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50";

/** The title of a list row; it wraps, so cut it with "truncate" where a name can be cut. */
export const rowLink =
  "font-medium text-text-primary text-left text-balance wrap-anywhere max-w-full block hover:underline underline-offset-3 " +
  "rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50";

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
    <section aria-label={title} className="min-w-0">
      <div className="flex items-baseline justify-between gap-3 mb-2">
        <h2 className="text-sm font-semibold [font-stretch:115%] text-text-primary">{title}</h2>
        {link && <span className="text-[11px] shrink-0">{link}</span>}
      </div>
      {children}
    </section>
  );
}

export function Rows({ children, label }: { children: ReactNode; label?: string }) {
  return (
    <ul aria-label={label} className="divide-y divide-border">
      {children}
    </ul>
  );
}

/** A list row: a mark, a title over a detail line, and something at the end. */
export function Row({
  mark,
  title,
  detail,
  end,
}: {
  mark: ReactNode;
  title: ReactNode;
  detail?: ReactNode;
  end?: ReactNode;
}) {
  return (
    <li className="flex items-center gap-2.5 py-1.5">
      <span aria-hidden="true" className="shrink-0 w-4 flex">
        {mark}
      </span>
      <div className="min-w-0 flex-1 text-xs">
        {title}
        {detail && <p className="text-[11px] text-text-secondary line-clamp-2 wrap-anywhere">{detail}</p>}
      </div>
      {end && <div className="shrink-0 text-[11px] text-text-secondary">{end}</div>}
    </li>
  );
}

export function RowSkeletons({ count = 3 }: { count?: number }) {
  return (
    <div className="space-y-4 py-2" data-testid="rows-loading">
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
    <p role="alert" className={cn("text-xs text-danger py-2", className)}>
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
  return <p className="text-xs text-text-secondary py-2">{children}</p>;
}
