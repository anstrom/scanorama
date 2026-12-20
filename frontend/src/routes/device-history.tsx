import { useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight, History } from "lucide-react";
import { PaginationBar } from "../components/pagination-bar";
import { Skeleton } from "../components/skeleton";
import { isFromPredecessor } from "../lib/merged-device";

export function MergedOrigin({
  deviceId,
  recordedId,
}: {
  deviceId: string;
  recordedId: string | null | undefined;
}) {
  if (!isFromPredecessor(deviceId, recordedId)) return null;
  return (
    <div className="text-text-muted">
      Recorded for merged device <span className="font-mono">{recordedId}</span>
    </div>
  );
}

export function DeviceHistorySection({
  title,
  children,
}: {
  title: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <section
      aria-label={title}
      className="space-y-2 text-xs text-text-secondary"
    >
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        className="flex items-center gap-1.5 font-medium text-text-primary hover:text-accent"
      >
        <History aria-hidden="true" className="h-3.5 w-3.5 text-text-muted" />
        {title}
        <Chevron aria-hidden="true" className="h-3 w-3" />
      </button>
      {open && children}
    </section>
  );
}

export function DeviceHistoryPage<T>({
  query: { data, isLoading, isError, refetch },
  page,
  setPage,
  emptyMessage,
  errorMessage,
  children,
}: {
  query: {
    data?: { data?: T[]; pagination?: { total_pages?: number } };
    isLoading: boolean;
    isError: boolean;
    refetch: () => void;
  };
  page: number;
  setPage: (page: number) => void;
  emptyMessage: string;
  errorMessage: string;
  children: (rows: T[]) => ReactNode;
}) {
  if (isLoading) return <Skeleton className="h-16 w-full" />;
  if (isError)
    return (
      <p role="alert" className="text-danger">
        {errorMessage}{" "}
        <button
          type="button"
          className="text-accent hover:underline"
          onClick={() => void refetch()}
        >
          Retry
        </button>
      </p>
    );
  const rows = data?.data ?? [];
  const totalPages = data?.pagination?.total_pages ?? 0;
  if (!rows.length)
    return page === 1 ? (
      <p className="text-text-muted">{emptyMessage}</p>
    ) : (
      <button
        type="button"
        className="text-accent hover:underline"
        onClick={() => setPage(1)}
      >
        Return to first page
      </button>
    );
  return (
    <>
      {children(rows)}
      {totalPages > 1 && (
        <PaginationBar
          page={page}
          totalPages={totalPages}
          onPrev={() => setPage(page - 1)}
          onNext={() => setPage(page + 1)}
        />
      )}
    </>
  );
}
