import { useHostIPHistory } from "../../api/hooks/use-host-dhcp-identity";
import { Skeleton } from "../../components/skeleton";
import { formatRelativeTime } from "../../lib/utils";

export function IPHistorySection({ hostId }: { hostId: string }) {
  const { data: entries = [], isLoading, isError } = useHostIPHistory(hostId);

  if (isLoading) {
    return (
      <section className="mt-5 space-y-2" aria-label="IP history">
        <h3 className="text-xs font-medium text-text-primary">IP History</h3>
        <Skeleton className="h-10 w-full" />
      </section>
    );
  }

  if (isError) {
    return (
      <section className="mt-5 space-y-1" aria-label="IP history">
        <h3 className="text-xs font-medium text-text-primary">IP History</h3>
        <p className="text-xs text-danger">Failed to load IP history.</p>
      </section>
    );
  }

  if (entries.length === 0) return null;

  return (
    <section className="mt-5 space-y-2" aria-label="IP history">
      <h3 className="text-xs font-medium text-text-primary">
        IP History ({entries.length})
      </h3>
      <ul className="space-y-1.5 text-xs">
        {entries.map((entry) => (
          <li
            key={entry.id ?? entry.ip_address}
            className="flex items-center justify-between gap-2 rounded border border-border/60 px-2.5 py-1.5"
          >
            <div className="flex items-center gap-2 min-w-0">
              <span className="font-mono text-text-primary">
                {entry.ip_address}
              </span>
              {entry.is_current ? (
                <span className="shrink-0 whitespace-nowrap rounded-full bg-success/10 text-success border border-success/20 px-1.5 py-0.25 text-[10px] font-medium">
                  Current
                </span>
              ) : (
                <span className="shrink-0 whitespace-nowrap rounded-full bg-surface-raised text-text-muted border border-border px-1.5 py-0.25 text-[10px]">
                  Previous
                </span>
              )}
            </div>
            <span className="text-[11px] text-text-muted whitespace-nowrap">
              {entry.last_seen ? formatRelativeTime(entry.last_seen) : "—"}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
