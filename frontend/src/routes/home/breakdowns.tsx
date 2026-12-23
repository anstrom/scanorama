import type { ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import type { DeviceTypeCount, StatsSummary } from "../../api/hooks/use-dashboard";
import { useScanActivity, type ScanActivityDay } from "../../api/hooks/use-scans";
import { Skeleton } from "../../components/skeleton";
import { deviceTypeLabel, toDeviceType } from "../../lib/device-types";
import { hostsFilter, openPortHostsFilter } from "../../lib/filter-expr";
import { EmptyText, LoadError } from "./parts";
import { plural } from "./text";

const TOP_TYPES = 6;
const TOP_FAMILIES = 6;

function Block({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="min-w-0">
      <h3 className="text-sm font-semibold text-text-primary mb-2">{title}</h3>
      {children}
    </section>
  );
}

interface CountRow {
  key: string;
  label: ReactNode;
  count: number;
  /** Encoded Hosts-page filter for the hosts behind the count. */
  filter: string | undefined;
  /** What the link says to a screen reader. */
  name: string;
}

function CountList({
  title,
  rows,
  loading,
  error,
  empty,
}: {
  title: string;
  rows: CountRow[];
  loading: boolean;
  error: ReactNode;
  empty: string;
}) {
  const max = Math.max(1, ...rows.map((r) => r.count));
  return (
    <Block title={title}>
      {loading ? (
        <div className="space-y-3 py-1">
          {["w-11/12", "w-4/5", "w-3/5", "w-1/2", "w-1/3"].map((w) => (
            <Skeleton key={w} className={`h-3 ${w}`} />
          ))}
        </div>
      ) : error ? (
        error
      ) : rows.length === 0 ? (
        <EmptyText>{empty}</EmptyText>
      ) : (
        <ul>
          {rows.map((r) => (
            <li key={r.key}>
              <Link
                to="/hosts"
                search={{ filter: r.filter }}
                aria-label={r.name}
                className="grid grid-cols-[6.5rem_1fr_2.25rem] items-center gap-2.5 -mx-1.5 px-1.5 py-1 rounded text-xs text-text-secondary hover:bg-surface-raised focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
              >
                <span className="truncate">{r.label}</span>
                <span className="h-2">
                  <span
                    className="block h-full min-w-0.5 rounded-r-full bg-accent"
                    style={{ width: `${(r.count / max) * 100}%` }}
                  />
                </span>
                <span className="text-right font-semibold text-text-primary tabular-nums">
                  {r.count}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Block>
  );
}

/** The most common known types, the other known ones summed up, then unknown. */
function deviceTypeRows(counts: DeviceTypeCount[]): CountRow[] {
  const known = counts.filter((c) => toDeviceType(c.device_type) !== "unknown");
  const unknown = counts
    .filter((c) => toDeviceType(c.device_type) === "unknown")
    .reduce((sum, c) => sum + c.count, 0);
  const top = known.slice(0, TOP_TYPES);
  const other = known.slice(TOP_TYPES).reduce((sum, c) => sum + c.count, 0);

  const rows = top.map(({ device_type, count }): CountRow => {
    const label = deviceTypeLabel(device_type);
    return {
      key: device_type,
      label,
      count,
      filter: hostsFilter({ field: "device_type", cmp: "is", value: device_type }),
      name: `${plural(count, "host")}: ${label}`,
    };
  });
  if (other > 0) {
    rows.push({
      key: "other",
      label: "Other",
      count: other,
      filter: hostsFilter(
        ...[...top.map((t) => t.device_type), "unknown"].map((value) => ({
          field: "device_type",
          cmp: "is_not" as const,
          value,
        })),
      ),
      name: `${plural(other, "host")}: other device types`,
    });
  }
  if (unknown > 0) {
    rows.push({
      key: "unknown",
      label: "Unknown",
      count: unknown,
      filter: hostsFilter({ field: "device_type", cmp: "is", value: "unknown" }),
      name: `${plural(unknown, "host")}: Unknown`,
    });
  }
  return rows;
}

function osRows(summary: StatsSummary | undefined): CountRow[] {
  return (summary?.hosts_by_os_family ?? []).slice(0, TOP_FAMILIES).map(({ family, count }) => ({
    key: family,
    label: family,
    count,
    filter: hostsFilter({ field: "os_family", cmp: "is", value: family }),
    name: `${plural(count, "host")} with OS family ${family}`,
  }));
}

/** Services usually found on the ports that top the list. */
const PORT_SERVICES: Record<number, string> = {
  21: "ftp",
  22: "ssh",
  23: "telnet",
  25: "smtp",
  53: "dns",
  80: "http",
  110: "pop3",
  111: "rpcbind",
  135: "msrpc",
  139: "netbios",
  143: "imap",
  161: "snmp",
  389: "ldap",
  443: "https",
  445: "smb",
  515: "lpd",
  548: "afp",
  554: "rtsp",
  587: "smtp",
  631: "ipp",
  993: "imaps",
  995: "pop3s",
  1883: "mqtt",
  3306: "mysql",
  3389: "rdp",
  5432: "postgres",
  5900: "vnc",
  8080: "http",
  8443: "https",
  9100: "jetdirect",
};

function portRows(summary: StatsSummary | undefined): CountRow[] {
  return (summary?.top_ports ?? []).map(({ port, count }) => ({
    key: String(port),
    label: (
      <>
        <b className="font-semibold text-text-primary tabular-nums">{port}</b> {PORT_SERVICES[port]}
      </>
    ),
    count,
    filter: openPortHostsFilter(port),
    name: `${plural(count, "host")} with port ${port} open`,
  }));
}

const CHART_HEIGHT = 96;

function DayColumn({ day, max }: { day: ScanActivityDay; max: number }) {
  const total = day.completed + day.failed;
  const height = (n: number) => (n > 0 ? Math.max(2, Math.round((n / max) * CHART_HEIGHT)) : 0);
  const running = day.running > 0 ? `, ${day.running} running` : "";
  const text = `${day.date}: ${day.completed} completed, ${day.failed} failed${running}`;
  return (
    <li className="flex-1 min-w-0 text-center" title={text}>
      <span className="sr-only">{text}</span>
      <div
        aria-hidden="true"
        className="flex flex-col justify-end items-center gap-0.5 border-b border-border-strong"
        style={{ height: CHART_HEIGHT + 20 }}
      >
        <span className="text-[11px] text-text-secondary tabular-nums">{total > 0 ? total : ""}</span>
        {day.failed > 0 && (
          <span className="w-5 max-w-full rounded-sm bg-danger" style={{ height: height(day.failed) }} />
        )}
        {day.completed > 0 && (
          <span className="w-5 max-w-full rounded-t-sm bg-accent" style={{ height: height(day.completed) }} />
        )}
      </div>
      <span aria-hidden="true" className="text-[11px] text-text-secondary">{day.date}</span>
    </li>
  );
}

function ScansPerDay() {
  const { data, isLoading, isError, refetch } = useScanActivity();
  const max = Math.max(1, ...data.map((d) => d.completed + d.failed));
  const isEmpty = data.every((d) => d.completed + d.failed + d.running === 0);
  return (
    <Block title="Scans per day">
      {isLoading ? (
        <Skeleton className="h-28 w-full" />
      ) : isError ? (
        <LoadError message="Could not load scan activity." onRetry={refetch} />
      ) : isEmpty ? (
        <EmptyText>No scans in the last 7 days.</EmptyText>
      ) : (
        <>
          <ol className="flex">
            {data.map((d) => (
              <DayColumn key={d.date} day={d} max={max} />
            ))}
          </ol>
          <p aria-hidden="true" className="mt-2 flex gap-4 text-xs text-text-secondary">
            <span className="flex items-center gap-1.5">
              <span className="h-2 w-2 rounded-sm bg-accent" />
              Completed
            </span>
            <span className="flex items-center gap-1.5">
              <span className="h-2 w-2 rounded-sm bg-danger" />
              Failed
            </span>
          </p>
        </>
      )}
    </Block>
  );
}

/** What the hosts are, and how many scans ran each day. */
export function Breakdowns({
  summary,
  loading,
  isError,
  onRetry,
}: {
  summary: StatsSummary | undefined;
  loading: boolean;
  isError: boolean;
  onRetry: () => void;
}) {
  const error = (what: string) =>
    isError && !summary ? <LoadError message={`Could not load ${what}.`} onRetry={onRetry} /> : null;
  return (
    <div className="grid gap-x-10 gap-y-7 sm:grid-cols-2 xl:grid-cols-4">
      <CountList
        title="Device types"
        rows={deviceTypeRows(summary?.hosts_by_device_type ?? [])}
        loading={loading}
        error={error("device types")}
        empty="No hosts yet."
      />
      <CountList
        title="Operating systems"
        rows={osRows(summary)}
        loading={loading}
        error={error("operating systems")}
        empty="No operating systems detected yet."
      />
      <CountList
        title="Open ports"
        rows={portRows(summary)}
        loading={loading}
        error={error("open ports")}
        empty="No open ports found yet."
      />
      <ScansPerDay />
    </div>
  );
}
