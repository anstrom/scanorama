import { useState } from "react";
import { Clock, Plus } from "lucide-react";
import { useSchedules } from "../../api/hooks/use-schedules";
import { Skeleton } from "../../components";
import { ScheduleFormModal } from "../../components/create-schedule-modal";
import { useCan } from "../../lib/permissions";
import { describeCron, formatRelativeTime } from "../../lib/utils";
import {
  SCHEDULE_TYPE_LABELS,
  type NetworkResponse,
} from "./constants";
import { LastErrorIndicator, RunsSummary } from "./schedule-run-stats";
import { formatLastDuration } from "./schedule-run-format";
import {
  RunNowButton,
  ScheduleDetailPanel,
  ScheduleEnabledBadge,
} from "./schedules-section";

// ── Per-network schedules tab (used in NetworkDetailPanel) ────────────────────

interface NetworkSchedulesTabProps {
  network: NetworkResponse;
}

export function NetworkSchedulesTab({ network }: NetworkSchedulesTabProps) {
  const [showCreate, setShowCreate] = useState(false);
  const [selectedScheduleId, setSelectedScheduleId] = useState<string | null>(
    null,
  );
  const canCreate = useCan("POST", "/schedules");

  const { data, isLoading, isError } = useSchedules({ page: 1, page_size: 100 });
  const allSchedules = data?.data ?? [];
  const hasMorePages = (data?.pagination?.total_pages ?? 1) > 1;
  const schedules = allSchedules.filter(
    (s) =>
      s.network_id === network.id ||
      (s.type === "smart_scan" &&
        Boolean(network.cidr) &&
        s.network_cidr === network.cidr),
  );
  const selectedSchedule =
    selectedScheduleId != null
      ? (schedules.find((row) => row.id === selectedScheduleId) ?? null)
      : null;

  return (
    <section>
      <div className="flex items-center justify-between mb-3">
        <h3 className="text-xs font-medium text-text-primary flex items-center gap-1.5">
          <Clock className="h-3.5 w-3.5 text-text-muted" />
          Schedules
        </h3>
        {canCreate && (
          <button
            type="button"
            onClick={() => setShowCreate(true)}
            className="flex items-center gap-1 text-xs text-accent hover:text-accent/80 transition-colors"
          >
            <Plus className="h-3 w-3" />
            Add
          </button>
        )}
      </div>

      {isLoading ? (
        <div className="space-y-2">
          {[1, 2].map((i) => (
            <Skeleton key={i} className="h-12 w-full rounded" />
          ))}
        </div>
      ) : isError ? (
        <p role="alert" className="text-xs text-danger">
          Failed to load schedules.
        </p>
      ) : schedules.length === 0 ? (
        <p className="text-xs text-text-muted">
          No schedules configured for this network.
        </p>
      ) : (
        <div className="space-y-1.5">
          {schedules.map((s) => {
            const typeLabel =
              SCHEDULE_TYPE_LABELS[s.type ?? ""] ?? s.type ?? "Scan";
            return (
              <div
                key={s.id}
                role="button"
                tabIndex={0}
                onClick={() => setSelectedScheduleId(s.id ?? null)}
                onKeyDown={(e) => {
                  // Enter on Run now belongs to that button, not to the card.
                  if (e.target !== e.currentTarget) return;
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    setSelectedScheduleId(s.id ?? null);
                  }
                }}
                className="flex items-center justify-between gap-2 px-3 py-2 rounded bg-surface-raised border border-border/50 cursor-pointer hover:border-accent/50 transition-colors focus:outline-none focus-visible:ring-1 focus-visible:ring-accent"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className="text-xs font-medium text-text-primary truncate">
                      {s.name ?? "—"}
                    </span>
                    <ScheduleEnabledBadge enabled={s.enabled ?? false} />
                    <LastErrorIndicator schedule={s} />
                  </div>
                  <div className="flex items-center gap-2 mt-0.5 text-[11px] text-text-muted flex-wrap">
                    <span>{typeLabel}</span>
                    {s.cron_expr && (
                      <span className="font-mono" title={s.cron_expr}>
                        {describeCron(s.cron_expr)}
                      </span>
                    )}
                    {s.next_run && (
                      <span>
                        · next {formatRelativeTime(s.next_run, { future: true })}
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2 mt-0.5 text-[11px] text-text-secondary flex-wrap">
                    <RunsSummary schedule={s} />
                    {s.last_duration != null && (
                      <span>· last {formatLastDuration(s.last_duration)}</span>
                    )}
                  </div>
                </div>
                <div className="shrink-0">
                  <RunNowButton schedule={s} compact />
                </div>
              </div>
            );
          })}
        </div>
      )}

      {hasMorePages && (
        <p className="mt-2 text-[11px] text-text-muted">
          Showing matches from the first 100 schedules. Use the Schedules list on
          the Networks page to browse all schedules.
        </p>
      )}

      {selectedSchedule && (
        <ScheduleDetailPanel
          schedule={selectedSchedule}
          onClose={() => setSelectedScheduleId(null)}
        />
      )}

      {showCreate && (
        <ScheduleFormModal
          mode="create"
          initial={{
            network_id: network.id,
            settings: { network_cidr: network.cidr ?? "" },
          }}
          onClose={() => setShowCreate(false)}
        />
      )}
    </section>
  );
}
