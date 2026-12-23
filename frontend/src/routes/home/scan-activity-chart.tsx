import { useState, type KeyboardEvent } from "react";
import type { ScanActivityDay } from "../../api/hooks/use-scans";
import { cn } from "../../lib/utils";
import { gridValues } from "./grid-values";

type Series = "completed" | "failed";

function dayText({ date, completed, failed, running }: ScanActivityDay): string {
  return `${date}: ${completed} completed, ${failed} failed${running > 0 ? `, ${running} running` : ""}`;
}

function sum(days: ScanActivityDay[], key: Series | "running"): number {
  return days.reduce((total, d) => total + d[key], 0);
}

function Reading({ line, label, count }: { line: string; label: string; count: number }) {
  return (
    <span className="flex items-center gap-1.5">
      <span className={cn("h-0.5 w-3 rounded-full", line)} />
      {label} <b className="font-semibold text-text-primary tabular-nums">{count}</b>
    </span>
  );
}

/**
 * Completed and failed scans per day as two lines. The line below the chart is
 * both the legend and the reading of the day under the pointer.
 */
export function ScanActivityChart({ days }: { days: ScanActivityDay[] }) {
  const [active, setActive] = useState<number | null>(null);
  const max = Math.max(1, ...days.flatMap((d) => [d.completed, d.failed]));
  const x = (i: number) => ((i + 0.5) / days.length) * 100;
  const y = (n: number) => 100 - (n / max) * 100;
  const points = (key: Series) => days.map((d, i) => `${x(i)},${y(d[key])}`).join(" ");
  const last = days.length - 1;
  const activeDay = active === null ? undefined : days[active];
  const marked = activeDay && active !== null ? active : last;
  const shown = activeDay ? [activeDay] : days;
  const running = sum(shown, "running");
  // A failed line lying on the axis would only look like an alarm.
  const series: Series[] = sum(days, "failed") > 0 ? ["completed", "failed"] : ["completed"];

  function onKeyDown(e: KeyboardEvent) {
    if (e.altKey || e.ctrlKey || e.metaKey) return; // the browser's Back and Forward
    const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
    if (e.key === "Escape") setActive(null);
    if (!step) return;
    e.preventDefault();
    setActive((a) => (a === null ? last : Math.min(last, Math.max(0, a + step))));
  }

  return (
    <div
      role="group"
      aria-label="Scans per day, left and right arrow keys choose a day"
      tabIndex={0}
      onKeyDown={onKeyDown}
      onBlur={() => setActive(null)}
      className="rounded text-[11px] text-text-secondary focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
    >
      <div className="relative ml-6 pt-2" onMouseLeave={() => setActive(null)}>
        <div aria-hidden="true" className="relative h-32 border-b border-border-strong">
          {gridValues(max).map((n) => (
            <div key={n} className="absolute inset-x-0 border-t border-border" style={{ top: `${y(n)}%` }}>
              <span className="absolute right-full mr-1.5 -translate-y-1/2 tabular-nums">{n}</span>
            </div>
          ))}
          {activeDay && (
            <div className="absolute inset-y-0 w-px bg-border-strong" style={{ left: `${x(marked)}%` }} />
          )}
          <svg
            viewBox="0 0 100 100"
            preserveAspectRatio="none"
            className="absolute inset-0 h-full w-full overflow-visible"
          >
            <polygon
              points={`${x(0)},100 ${points("completed")} ${x(last)},100`}
              className="fill-accent/10"
            />
            {series.map((key) => (
              <polyline
                key={key}
                data-series={key}
                points={points(key)}
                fill="none"
                strokeWidth={2}
                strokeLinecap="round"
                strokeLinejoin="round"
                vectorEffect="non-scaling-stroke"
                className={key === "failed" ? "stroke-danger" : "stroke-accent"}
              />
            ))}
          </svg>
          {series.map((key) => (
            <span
              key={key}
              className={cn(
                "absolute h-2 w-2 -translate-1/2 rounded-full ring-2 ring-background",
                key === "failed" ? "bg-danger" : "bg-accent",
              )}
              style={{ left: `${x(marked)}%`, top: `${y(days[marked]?.[key] ?? 0)}%` }}
            />
          ))}
        </div>
        {/* Each day is as tall as the chart, so the pointer never has to hit a line. */}
        <ol className="absolute inset-0 flex">
          {days.map((d, i) => (
            <li key={d.date} className="flex-1" onMouseEnter={() => setActive(i)}>
              <span className="sr-only">{dayText(d)}</span>
            </li>
          ))}
        </ol>
        <div aria-hidden="true" className="flex pt-1 text-center">
          {days.map((d, i) => (
            <span key={d.date} className={cn("flex-1 min-w-0", i === active && "text-text-primary")}>
              {d.date}
            </span>
          ))}
        </div>
      </div>
      {/* Tall enough for two lines, so that the page stays still while the reading changes. */}
      <p aria-hidden="true" data-testid="scan-activity-reading" className="mt-2 min-h-9 content-start flex flex-wrap gap-x-3 gap-y-1">
        <span className="min-w-9">{activeDay ? activeDay.date : "7 days"}</span>
        <Reading line="bg-accent" label="Completed" count={sum(shown, "completed")} />
        <Reading line="bg-danger" label="Failed" count={sum(shown, "failed")} />
        {running > 0 && <span>{running} running</span>}
      </p>
      <p aria-live="polite" className="sr-only">
        {activeDay && dayText(activeDay)}
      </p>
    </div>
  );
}
