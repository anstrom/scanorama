import { useState } from "react";
import { useSearch, Link } from "@tanstack/react-router";
import { ArrowLeft, ArrowLeftRight } from "lucide-react";
import { useScan } from "../api/hooks/use-scans";
import { useScanDiff } from "../api/hooks/use-scan-diff";
import type { ScanDiffEntry } from "../api/hooks/use-scan-diff";
import { useClientPagination } from "../hooks/use-pagination";
import { Button, PaginationBar, Skeleton } from "../components";
import { cn, formatAbsoluteTime, formatTargets } from "../lib/utils";

// ── Status badge ──────────────────────────────────────────────────────────────

type DiffStatus = "new" | "closed" | "changed" | "unchanged";

const STATUS_LABELS: Record<DiffStatus, string> = {
  new: "NEW",
  closed: "CLOSED",
  changed: "CHANGED",
  unchanged: "–",
};

const STATUS_CLASSES: Record<DiffStatus, string> = {
  new: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300",
  closed: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-300",
  changed: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300",
  unchanged: "bg-surface-muted text-text-muted",
};

function DiffBadge({ status }: { status: string }) {
  const s = (status as DiffStatus) in STATUS_LABELS ? (status as DiffStatus) : "unchanged";
  return (
    <span
      className={cn(
        "inline-flex items-center rounded px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider",
        STATUS_CLASSES[s],
      )}
    >
      {STATUS_LABELS[s]}
    </span>
  );
}

// ── Loading skeleton ──────────────────────────────────────────────────────────

function DiffSkeleton() {
  return (
    <div className="space-y-2">
      <Skeleton className="h-4 w-48 animate-pulse" />
      <Skeleton className="h-4 w-full animate-pulse" />
      <Skeleton className="h-4 w-full animate-pulse" />
      <Skeleton className="h-4 w-3/4 animate-pulse" />
    </div>
  );
}

// ── Scan identity ─────────────────────────────────────────────────────────────

type Scan = NonNullable<ReturnType<typeof useScan>["data"]>;

/** When a scan ran, as milliseconds; NaN when unknown. */
function scanTime(scan: Scan | undefined): number {
  return Date.parse(scan?.started_at ?? scan?.created_at ?? "");
}

/** Orders two scan IDs oldest first, keeping the given order when unsure. */
function chronological(
  a: { id?: string; scan?: Scan },
  b: { id?: string; scan?: Scan },
) {
  return scanTime(a.scan) > scanTime(b.scan) ? [b, a] : [a, b];
}

function ScanLabel({ role, id, scan }: { role: "Baseline" | "Current"; id?: string; scan?: Scan }) {
  const when = scan?.started_at ?? scan?.created_at;
  return (
    <span data-testid={role.toLowerCase()} className="inline-flex flex-wrap items-center gap-1.5" title={id}>
      <span className="font-medium text-text-secondary">{role}:</span>
      {scan ? (
        <span className="bg-surface-muted px-2 py-0.5 rounded">
          <span className="text-text-primary">{scan.name || formatTargets(scan.targets)}</span>
          {scan.name && <span className="ml-1.5 font-mono">{formatTargets(scan.targets)}</span>}
          {when && <span className="ml-1.5">{formatAbsoluteTime(when)}</span>}
        </span>
      ) : (
        <code className="font-mono bg-surface-muted px-2 py-0.5 rounded">{id}</code>
      )}
    </span>
  );
}

// ── Closed-only ports ─────────────────────────────────────────────────────────

/**
 * A port no scan saw as anything but closed. A wider port list in one scan
 * reports each of these as new, which is not a change worth reading.
 */
function isClosedOnly(entry: ScanDiffEntry) {
  return entry.state === "closed" && (entry.prev_state ?? "closed") === "closed";
}

// ── Port row ─────────────────────────────────────────────────────────────────

function PortRow({ entry }: { entry: ScanDiffEntry }) {
  const isChanged = entry.status === "changed";
  const isClosed = entry.status === "closed";

  const currentService = entry.service_name ?? "—";
  const prevService = entry.prev_service_name ?? "—";

  return (
    <tr
      className={cn(
        "border-b border-border/50 text-xs last:border-0",
        entry.status === "new" && "bg-emerald-50/40 dark:bg-emerald-950/20",
        isClosed && "bg-red-50/40 dark:bg-red-950/20",
        isChanged && "bg-amber-50/30 dark:bg-amber-950/15",
      )}
    >
      {/* Port / Protocol */}
      <td className="py-2 pr-4 font-mono text-text-primary">
        {entry.port}/{entry.protocol}
      </td>

      {/* Status */}
      <td className="py-2 pr-4">
        <DiffBadge status={entry.status ?? "unchanged"} />
      </td>

      {/* State */}
      <td className="py-2 pr-4 text-text-secondary">
        {entry.state ?? "—"}
      </td>

      {/* Current service */}
      <td className="py-2 pr-4 text-text-secondary">
        {isClosed ? (
          <span className="line-through text-text-muted">{prevService}</span>
        ) : (
          currentService
        )}
      </td>

      {/* Previous service (only shown for changed/closed) */}
      <td className="py-2 text-text-muted">
        {(isChanged || isClosed) ? (
          <span className="line-through">{prevService}</span>
        ) : null}
        {isChanged && entry.prev_state && entry.prev_state !== entry.state && (
          <span className="ml-1 text-text-muted">({entry.prev_state})</span>
        )}
      </td>
    </tr>
  );
}

// ── Main page ─────────────────────────────────────────────────────────────────

interface ScanDiffSearchParams {
  a?: string;
  b?: string;
  host_id?: string;
}

export function ScanDiffPage() {
  // TanStack Router typed search params
  const search = useSearch({ strict: false }) as ScanDiffSearchParams;
  const scanAId = search.a;
  const scanBId = search.b;

  const scanA = useScan(scanAId ?? "");
  const scanB = useScan(scanBId ?? "");
  const [swappedPair, setSwappedPair] = useState<string | null>(null);
  const pair = `${scanAId}:${scanBId}`;
  const swapped = swappedPair === pair;

  // The diff reads from baseline to current, so the order waits for the
  // timestamps: the URL order is only whichever scan was ticked first.
  const [showClosedOnly, setShowClosedOnly] = useState(false);
  const ordering = scanA.isLoading || scanB.isLoading;
  const ordered = chronological(
    { id: scanAId, scan: scanA.data },
    { id: scanBId, scan: scanB.data },
  );
  const [baseline, current] = swapped ? [ordered[1], ordered[0]] : ordered;

  const { data: diff, isLoading, isError, error } = useScanDiff(
    ordering ? undefined : baseline.id,
    ordering ? undefined : current.id,
    search.host_id,
  );

  const ports = diff?.ports ?? [];
  const closedOnly = ports.filter(isClosedOnly);
  const hidden = showClosedOnly ? [] : closedOnly;
  const visible = ports.filter((p) => !hidden.includes(p));
  const { rows, pagination, setPage } = useClientPagination(visible);
  const count = (status: DiffStatus, total = 0) =>
    total - hidden.filter((p) => p.status === status).length;
  const counts = {
    new: count("new", diff?.new_count),
    closed: count("closed", diff?.closed_count),
    changed: count("changed", diff?.changed_count),
    unchanged: count("unchanged", diff?.unchanged_count),
  };

  // ── Missing params ──────────────────────────────────────────────────────────
  if (!scanAId || !scanBId) {
    return (
      <div className="p-6 text-sm text-text-muted">
        <p>Two scan IDs are required. Use ?a=&lt;id&gt;&amp;b=&lt;id&gt; in the URL.</p>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6 p-6 max-w-5xl mx-auto">
      {/* Header */}
      <div className="flex items-center gap-3">
        <Link
          to="/scans"
          className="inline-flex items-center gap-1.5 text-xs text-text-muted hover:text-text-primary"
        >
          <ArrowLeft size={14} />
          Back to scans
        </Link>
      </div>

      {/* The two scans */}
      {!ordering && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-text-muted">
          <ScanLabel role="Baseline" id={baseline.id} scan={baseline.scan} />
          <span>→</span>
          <ScanLabel role="Current" id={current.id} scan={current.scan} />
          <Button
            variant="secondary"
            size="sm"
            icon={<ArrowLeftRight className="h-3 w-3" />}
            onClick={() => {
              setSwappedPair(swapped ? null : pair);
              setPage(1);
            }}
          >
            Swap (A ↔ B)
          </Button>
        </div>
      )}

      {/* Loading */}
      {(ordering || isLoading) && <DiffSkeleton />}

      {/* Error */}
      {isError && (
        <div className="rounded-md border border-border bg-surface p-4 text-sm text-red-600 dark:text-red-400">
          Failed to load diff: {error instanceof Error ? error.message : "Unknown error"}
        </div>
      )}

      {/* Results */}
      {diff && (
        <>
          {/* OS change notice */}
          {diff.os_changed && (
            <div className="rounded-md border border-amber-300 bg-amber-50 px-4 py-2.5 text-sm text-amber-800 dark:border-amber-700 dark:bg-amber-950/30 dark:text-amber-300">
              OS changed:{" "}
              <span className="line-through mr-1">{diff.prev_os_name ?? "unknown"}</span>
              →{" "}
              <span className="font-semibold">{diff.curr_os_name ?? "unknown"}</span>
            </div>
          )}

          {/* Summary counts */}
          <div className="flex flex-wrap gap-3 text-sm">
            {counts.new > 0 && (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-100 px-3 py-1 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300">
                <span className="font-semibold">{counts.new}</span> new
              </span>
            )}
            {counts.closed > 0 && (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-red-100 px-3 py-1 text-red-800 dark:bg-red-900/40 dark:text-red-300">
                <span className="font-semibold">{counts.closed}</span> closed
              </span>
            )}
            {counts.changed > 0 && (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-amber-100 px-3 py-1 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300">
                <span className="font-semibold">{counts.changed}</span> changed
              </span>
            )}
            {counts.unchanged > 0 && (
              <span className="inline-flex items-center gap-1.5 rounded-full bg-surface-muted px-3 py-1 text-text-muted">
                <span className="font-semibold">{counts.unchanged}</span> unchanged
              </span>
            )}
            {hidden.length === 0 && Object.values(counts).every((n) => n === 0) && (
              <span className="text-text-muted">No changes detected between these scans.</span>
            )}
          </div>

          {closedOnly.length > 0 && (
            <label className="flex items-center gap-1.5 text-xs text-text-secondary cursor-pointer">
              <input
                type="checkbox"
                checked={showClosedOnly}
                onChange={(e) => {
                  setShowClosedOnly(e.target.checked);
                  setPage(1);
                }}
                className="cursor-pointer"
              />
              Show closed-only ports ({closedOnly.length})
            </label>
          )}

          {/* Port table */}
          {visible.length > 0 ? (
            <div className="overflow-x-auto rounded-lg border border-border">
              <table className="w-full text-xs border-collapse">
                <thead>
                  <tr className="bg-surface-muted text-left text-text-muted text-[11px] uppercase tracking-wider">
                    <th className="px-3 py-2.5 font-medium">Port</th>
                    <th className="px-3 py-2.5 font-medium">Status</th>
                    <th className="px-3 py-2.5 font-medium">State</th>
                    <th className="px-3 py-2.5 font-medium">Service</th>
                    <th className="px-3 py-2.5 font-medium">Previous</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((entry, i) => (
                    <PortRow key={`${entry.port}-${entry.protocol}-${i}`} entry={entry} />
                  ))}
                </tbody>
              </table>
              {pagination && <PaginationBar {...pagination} />}
            </div>
          ) : (
            <p className="text-sm text-text-muted">
              {hidden.length > 0 ? "Only closed ports were observed." : "No port data for these scans."}
            </p>
          )}
        </>
      )}
    </div>
  );
}
