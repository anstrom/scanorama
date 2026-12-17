import { Link } from "@tanstack/react-router";
import { Skeleton } from "./skeleton";
import { DEVICE_TYPE_META, toDeviceType } from "../lib/device-types";
import { hostsFilter } from "../lib/filter-expr";
import type { DeviceTypeCount } from "../api/hooks/use-dashboard";

interface DeviceTypeDistributionProps {
  data: DeviceTypeCount[] | undefined;
  loading: boolean;
  /** How many types to list; the rest are summed into "Other". */
  limit?: number;
}

// Literal class names so Tailwind's scanner generates them.
const SKELETON_WIDTHS = ["w-40", "w-32", "w-24", "w-24", "w-12"];

const rowLink =
  "flex items-center gap-2 rounded hover:bg-surface-raised -mx-1 px-1 focus:outline-none focus-visible:ring-2 focus-visible:ring-border";

/** Hosts-list search param that filters to one device type. */
function hostsFilterFor(type: string) {
  return hostsFilter({ field: "device_type", cmp: "is", value: type });
}

/** Hosts-list search param for "Other": every type not listed above it. */
function otherHostsFilter(listed: string[]) {
  return hostsFilter(
    ...listed.map((type) => ({ field: "device_type", cmp: "is_not" as const, value: type })),
  );
}

/** Dashboard card: host counts per device type, each linking to the hosts list. */
export function DeviceTypeDistribution({
  data,
  loading,
  limit = 6,
}: DeviceTypeDistributionProps) {
  const rows = data ?? [];
  const top = rows.slice(0, limit);
  const otherCount = rows.slice(limit).reduce((sum, r) => sum + r.count, 0);
  const maxCount = Math.max(1, ...top.map((r) => r.count));

  return (
    <div className="bg-surface rounded-lg border border-border p-4">
      <p className="text-xs font-medium text-text-primary mb-3">
        Hosts by Device Type
      </p>
      {loading ? (
        <div className="space-y-2" data-testid="device-type-loading">
          {SKELETON_WIDTHS.map((w, i) => (
            <Skeleton key={i} className={`h-3 ${w}`} />
          ))}
        </div>
      ) : top.length === 0 ? (
        <p className="text-xs text-text-muted">No hosts yet.</p>
      ) : (
        <div className="space-y-2">
          {top.map(({ device_type, count }) => {
            const t = toDeviceType(device_type);
            const { label, icon: Icon } = DEVICE_TYPE_META[t];
            const pct = Math.round((count / maxCount) * 100);
            return (
              <Link
                key={device_type}
                to="/hosts"
                search={{ filter: hostsFilterFor(t) }}
                className={rowLink}
                aria-label={`${count} ${count === 1 ? "host" : "hosts"}: ${label}`}
              >
                <Icon className="h-3.5 w-3.5 text-text-muted shrink-0" aria-hidden="true" />
                <span className="text-xs text-text-secondary truncate flex-1 min-w-0">
                  {label}
                </span>
                <span className="text-xs font-medium text-text-primary tabular-nums shrink-0">
                  {count}
                </span>
                <div className="w-20 h-1.5 rounded-full bg-surface-raised overflow-hidden shrink-0">
                  <div
                    className="h-full rounded-full bg-accent/60 transition-all"
                    style={{ width: `${pct}%` }}
                  />
                </div>
              </Link>
            );
          })}
          {otherCount > 0 && (
            <Link
              to="/hosts"
              search={{ filter: otherHostsFilter(top.map((r) => toDeviceType(r.device_type))) }}
              className={rowLink}
              aria-label={`${otherCount} ${otherCount === 1 ? "host" : "hosts"}: other device types`}
            >
              <span className="h-3.5 w-3.5 shrink-0" />
              <span className="text-xs text-text-muted flex-1">Other</span>
              <span className="text-xs text-text-muted tabular-nums">{otherCount}</span>
              <span className="w-20 shrink-0" />
            </Link>
          )}
        </div>
      )}
    </div>
  );
}
