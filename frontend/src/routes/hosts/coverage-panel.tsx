import type { ReactNode } from "react";
import type { HostListFilters } from "../../api/hooks/use-hosts";
import { useHostCoverage } from "../../api/hooks/use-host-coverage";
import type { FilterGroup } from "../../lib/filter-expr";
import { cn } from "../../lib/utils";
import {
  MISSING_DATA,
  SCAN_GAPS,
  SCORE_BANDS,
  hasCondition,
  toggleCondition,
  toggleScoreBand,
  withoutScoreBand,
} from "./coverage-filter";
import { useApplyFilter } from "./use-apply-filter";

interface CoveragePanelProps {
  /** The list's filters, activeFilter included. */
  filters: HostListFilters;
  activeFilter: FilterGroup | null;
  /** False while the filters are not final yet. */
  enabled: boolean;
  onFilter: (filter: FilterGroup | null) => void;
}

/**
 * How many of the hosts matching the filters lack each kind of data, and how
 * they score. Each count is a button that filters the list to those hosts.
 */
export function CoveragePanel({ filters, activeFilter, enabled, onFilter }: CoveragePanelProps) {
  const coverage = useHostCoverage(filters, enabled);
  // Bands exclude each other, so count them as if none were selected: a click
  // on another band replaces the selected one.
  const scoreFilter = withoutScoreBand(activeFilter);
  const scores = useHostCoverage(
    { ...filters, filter: scoreFilter ? JSON.stringify(scoreFilter) : undefined },
    enabled,
  );

  const apply = useApplyFilter(onFilter);

  if (coverage.isError || scores.isError) {
    return (
      <p role="alert" className="text-xs text-danger">
        Could not load host coverage.
      </p>
    );
  }
  if (!coverage.data || !scores.data) {
    return <div className="animate-pulse h-28 rounded-lg bg-surface-raised" aria-label="Loading host coverage" />;
  }
  const total = coverage.data.total ?? 0;
  const scoreTotal = scores.data.total ?? 0;

  return (
    <section
      aria-label="Host coverage"
      className="grid gap-4 rounded-lg border border-border bg-surface p-3 lg:grid-cols-2"
    >
      <CoverageGroup title="Missing data"
        note={`OS coverage counts general hosts. OS applicability is undetermined for ${coverage.data.os_undetermined ?? 0} hosts.`}>
        {MISSING_DATA.map(({ key, label, condition }) => (
          <CountButton
            key={key}
            label={label}
            name={`Missing ${label}`}
            count={coverage.data?.missing?.[key] ?? 0}
            total={key === "os" ? coverage.data?.os_general ?? 0 : total}
            pressed={hasCondition(activeFilter, condition)}
            onClick={() => apply(toggleCondition(activeFilter, condition))}
          />
        ))}
      </CoverageGroup>
      <CoverageGroup title="Scans and services" note="A scan that got no reply from the host does not count as a port scan.">
        {SCAN_GAPS.map(({ label, name, condition, count }) => (
          <CountButton
            key={name}
            label={label}
            name={name}
            count={(coverage.data && count(coverage.data)) ?? 0}
            total={total}
            pressed={hasCondition(activeFilter, condition)}
            onClick={() => apply(toggleCondition(activeFilter, condition))}
          />
        ))}
      </CoverageGroup>
      <CoverageGroup title="Knowledge score">
        {SCORE_BANDS.map(({ key, label, condition }) => (
          <CountButton
            key={key}
            label={label}
            name={`Knowledge score ${label}`}
            count={scores.data?.knowledge_score?.[key] ?? 0}
            total={scoreTotal}
            pressed={hasCondition(activeFilter, condition)}
            onClick={() => apply(toggleScoreBand(activeFilter, condition))}
          />
        ))}
      </CoverageGroup>
    </section>
  );
}

function CoverageGroup({ title, note, children }: { title: string; note?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={title}>
      <h2 className="mb-2 text-xs text-text-muted">{title}</h2>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">{children}</div>
      {note && <p className="mt-2 text-xs text-text-muted">{note}</p>}
    </div>
  );
}

interface CountButtonProps {
  label: string;
  /** Accessible name, without the count. */
  name: string;
  count: number;
  total: number;
  pressed: boolean;
  onClick: () => void;
}

function CountButton({ label, name, count, total, pressed, onClick }: CountButtonProps) {
  return (
    <button
      type="button"
      aria-label={`${name}: ${count} of ${total} hosts`}
      aria-pressed={pressed}
      // Nothing to list, but a selected filter can still be cleared.
      disabled={count === 0 && !pressed}
      onClick={onClick}
      className={cn(
        "rounded border px-2 py-1.5 text-left transition-colors disabled:cursor-default disabled:opacity-60",
        pressed
          ? "border-accent bg-accent/10 text-accent"
          : "border-border text-text-primary enabled:hover:bg-surface-raised",
      )}
    >
      <span className="block text-xs text-text-secondary">{label}</span>
      <span className="text-lg font-semibold">{count}</span>
      <span className="ml-1 text-xs text-text-muted">of {total}</span>
    </button>
  );
}
