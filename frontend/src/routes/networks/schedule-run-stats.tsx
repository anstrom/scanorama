import { AlertTriangle } from "lucide-react";
import { cn } from "../../lib/utils";
import type { ScheduleResponse } from "./constants";
import { lastErrorOf } from "./schedule-run-format";

// ── Run stats shown for each schedule ─────────────────────────────────────────
//
// The scheduler records run_count, success_count, error_count, last_duration
// (a Go time.Duration, so nanoseconds) and last_error after every run.

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

/** "12 runs" with "2 failed" in red after it when any run failed. */
export function RunsSummary({ schedule: s }: { schedule: ScheduleResponse }) {
  const runs = s.run_count ?? 0;
  const succeeded = s.success_count ?? 0;
  const failed = s.error_count ?? 0;
  if (runs === 0) {
    if (s.last_run) {
      return (
        <span title="Previous runs occurred before run history tracking was enabled">
          No recorded runs
        </span>
      );
    }
    return <span>Never run</span>;
  }
  const skipped = Math.max(0, runs - succeeded - failed);
  const breakdown =
    skipped > 0
      ? `${succeeded} succeeded, ${failed} failed, ${skipped} skipped`
      : `${succeeded} succeeded, ${failed} failed`;
  const srExtra =
    skipped > 0
      ? `, ${succeeded} succeeded, ${skipped} skipped`
      : `, ${succeeded} succeeded`;
  return (
    <span title={breakdown} className="whitespace-nowrap">
      <span>{plural(runs, "run")}</span>
      {failed > 0 && <span className="text-danger"> · {failed} failed</span>}
      <span className="sr-only">{srExtra}</span>
    </span>
  );
}

/**
 * A warning icon whose tooltip and accessible label carry the last run's error.
 * Renders nothing when the last run did not fail.
 */
export function LastErrorIndicator({
  schedule: s,
  className,
}: {
  schedule: ScheduleResponse;
  className?: string;
}) {
  const error = lastErrorOf(s);
  if (!error) return null;
  return (
    <span title={`Last error: ${error}`} className={cn("inline-flex", className)}>
      <AlertTriangle
        className="h-3.5 w-3.5 text-danger shrink-0"
        aria-label={`Last run failed: ${error}`}
      />
    </span>
  );
}
