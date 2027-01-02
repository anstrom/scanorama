import { Fragment, useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useReportDevices, useServiceReport, type ReportGroup, type ReportKind } from "../../api/hooks/use-services";
import { PaginationBar, Skeleton } from "../../components";
import { DataTable, SortTh, TableCard, TableHead, TableMessage, Td } from "../../components/data-table";
import { controlStyles, tableStyles } from "../../lib/table-styles";
import { compact, useUrlText } from "../../lib/url-state";
import { showPagination } from "../../lib/pagination";
import { FilterPill } from "./signal-parts";
import { cn, formatAbsoluteTime, formatCalendarDate } from "../../lib/utils";
import type { ReportSearch } from "./report-search";

type Column = NonNullable<ReportSearch["sort"]>;

function versionSummary(versions: string[]) {
  const limit = 3;
  if (!versions.length) return "No version stated";
  const preview = versions.slice(0, limit).join(", ");
  return versions.length > limit ? `${preview} +${versions.length - limit}` : preview;
}

// Compare whole words: "1.2" is not stated by "example/1.20".
function statesVersion(announcement: string, version: string) {
  return announcement.split(/[\s/_();,-]+/).includes(version);
}

const DAY_MS = 24 * 60 * 60 * 1000;
const SOON_MS = 30 * DAY_MS;

function Expiry({ expires, now }: { expires?: string; now: number }) {
  const deadline = expires ? new Date(expires) : undefined;
  if (!deadline || !Number.isFinite(deadline.getTime())) {
    return <span className="text-text-muted">No expiry date</span>;
  }
  const remaining = deadline.getTime() - now;
  const expired = remaining <= 0;
  const days = Math.floor(Math.abs(remaining) / DAY_MS);
  let duration = "less than a day";
  if (days > 0) {
    const unit = days >= 365 ? "year" : days >= 30 ? "month" : "day";
    const count = Math.floor(days / (unit === "year" ? 365 : unit === "month" ? 30 : 1));
    duration = `${count} ${unit}${count === 1 ? "" : "s"}`;
  }
  return (
    <time dateTime={expires} title={formatAbsoluteTime(deadline)} className="whitespace-nowrap">
      <span className={cn("block font-medium", expired ? "text-danger" : remaining <= SOON_MS && "text-warning")}>
        {expired ? `Expired ${duration} ago` : `In ${duration}`}
      </span>
      <span className="block text-xs text-text-muted">{formatCalendarDate(deadline)}</span>
    </time>
  );
}

function CertificateUsage({ group, compact = false }: { group: ReportGroup; compact?: boolean }) {
  const ports = group.ports ?? [];
  const portLabel = ports.length > 0 ? `${ports.length === 1 ? "port" : "ports"} ${ports.join(", ")}` : "";
  const hosts = group.host_name || `${group.host_count} ${group.host_count === 1 ? "host" : "hosts"}`;
  if (compact) {
    return (
      <span className="block text-xs text-text-muted [overflow-wrap:anywhere]">
        {hosts}{ports.length > 0 && `, ${ports.length === 1 ? portLabel : `${ports.length} ports`}`}
      </span>
    );
  }
  return (
    <>
      <span className="block font-medium text-accent">{hosts}</span>
      <span className="block text-xs text-text-muted [overflow-wrap:anywhere]">{portLabel}</span>
    </>
  );
}

const EXPIRY_FILTERS = [
  { label: "All", value: undefined, count: "all" },
  { label: "Expired", value: "expired", count: "expired" },
  { label: "Next 30 days", value: "next_30_days", count: "next_30_days" },
] as const;

function Devices({ group, kind, page, size, update }: {
  group: ReportGroup;
  kind: ReportKind;
  page: number;
  size: number;
  update: (patch: ReportSearch) => void;
}) {
  const { data, isLoading, isError } = useReportDevices(kind, group.key, page, size);
  if (isLoading) return <Skeleton className="h-4 w-full" />;
  if (isError) return <p>Could not load devices. Try again.</p>;
  const total = data?.pagination.total_items ?? 0;
  if (!total) return <p>This group is no longer in the report.</p>;
  if (!data?.data.length) {
    return <button onClick={() => update({ devicePage: 1 })}>Return to the first page of devices</button>;
  }
  return (
    <>
      <p className="p-2 text-text-secondary">
        {total} {kind === "certificates" ? (total === 1 ? "host" : "hosts") : (total === 1 ? "device" : "devices")}
      </p>
      <ul className="divide-y divide-border bg-surface-raised/40 px-3">
        {data.data.map((device) => (
          <li key={device.host_id} className="py-1.5 space-y-1">
            <Link to="/hosts" search={{ hostId: device.host_id }}
              className="font-medium text-accent hover:underline [overflow-wrap:anywhere]">
              {device.display_name}
            </Link>
            {device.endpoints.map((ep) => (
              <div key={`${ep.host_id}/${ep.address}/${ep.port}/${ep.protocol}`}
                className={ep.redirect
                  ? "text-text-muted [overflow-wrap:anywhere]"
                  : "flex flex-wrap items-baseline gap-x-4 gap-y-1 [overflow-wrap:anywhere]"}>
                <Link to="/hosts" search={{ hostId: ep.host_id, certPort: kind === "certificates" ? ep.port : undefined }}
                  className={ep.redirect ? "font-mono hover:underline" : "font-mono text-accent hover:underline"}>
                  {ep.address} · {ep.port}/{ep.protocol}
                </Link>
                {ep.redirect ? <span> redirects to {ep.redirect}</span> : (
                  <>
                    {ep.version && !statesVersion(ep.announcement, ep.version) && <span>{ep.version}</span>}
                    {ep.announcement && <span>{ep.announcement}</span>}
                    {ep.title && <span className="text-text-secondary">{ep.title}</span>}
                  </>
                )}
              </div>
            ))}
          </li>
        ))}
      </ul>
      {showPagination(data.pagination.total_pages ?? 1, total) && (
        <PaginationBar page={page} pageSize={size} totalPages={data.pagination.total_pages ?? 1}
          onPrev={() => update({ devicePage: page - 1 })} onNext={() => update({ devicePage: page + 1 })}
          onPageSizeChange={(deviceSize) => update({ deviceSize, devicePage: 1 })} />
      )}
    </>
  );
}

export function ServiceReportPage({ kind }: { kind: ReportKind }) {
  const from = `/services/${kind}` as const;
  const search = useSearch({ from });
  const navigate = useNavigate({ from });
  const certificates = kind === "certificates";
  const page = search.page ?? 1;
  const pageSize = search.size ?? 50;
  const defaultSort = certificates ? "expires" : "host_count";
  const valid = certificates ? search.sort !== "version" : search.sort !== "issuer" && search.sort !== "expires";
  const sortBy = valid && search.sort ? search.sort : defaultSort;
  const sortOrder = search.order ?? (sortBy === "host_count" ? "desc" : "asc");

  const update = useCallback((patch: ReportSearch) => {
    void navigate({
      to: from,
      replace: "q" in patch,
      resetScroll: "page" in patch || "size" in patch,
      search: (prev: ReportSearch) => {
        const next = { ...prev, ...patch };
        if (!("devicePage" in patch || "deviceSize" in patch)) {
          if (!("open" in patch)) next.open = undefined;
          next.devicePage = undefined;
          next.deviceSize = undefined;
        }
        if (next.devicePage === 1) next.devicePage = undefined;
        if (next.deviceSize === 50) next.deviceSize = undefined;
        if ("q" in patch || "size" in patch || "sort" in patch || "expiry" in patch) next.page = undefined;
        if (next.page === 1) next.page = undefined;
        if (next.size === 50) next.size = undefined;
        return compact(next);
      },
    });
  }, [from, navigate]);
  const commit = useCallback((q: string) => update({ q: q || undefined }), [update]);
  const [text, setText] = useUrlText(search.q ?? "", commit);
  const { data, isLoading, isError } = useServiceReport(kind, {
    search: search.q, page, page_size: pageSize, sort_by: sortBy, sort_order: sortOrder,
    ...(certificates && search.expiry ? { expiry: search.expiry } : {}),
  });
  const groups = data?.data ?? [];
  const pages = data?.pagination.total_pages ?? 1;
  const total = data?.pagination.total_items ?? 0;
  const counts = data?.counts;
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!certificates) return;
    // Repaint at a visible certificate's exact warning or expiry boundary.
    const untilBoundary = (data?.data ?? []).reduce((next, group) => {
      const deadline = group.expires ? Date.parse(group.expires) : 0;
      return Math.min(next, ...[deadline - SOON_MS, deadline].filter((time) => time > now));
    }, now + 60_000);
    const timer = window.setTimeout(() => setNow(Date.now()), Math.max(0, untilBoundary - Date.now()));
    return () => window.clearTimeout(timer);
  }, [certificates, data?.data, now]);
  const columns = certificates ? 4 : 3;
  const sortProps = {
    sortBy, sortOrder,
    onSort: (sort: Column) => update({
      sort,
      order: sort === sortBy ? (sortOrder === "asc" ? "desc" : "asc") : sort === "host_count" ? "desc" : "asc",
    }),
  };
  return (
    <div className="space-y-3">
      {certificates && counts && (
        <p className="text-xs text-text-secondary">
          {counts.all} {counts.all === 1 ? "certificate" : "certificates"} on {counts.hosts} {counts.hosts === 1 ? "host" : "hosts"}.
        </p>
      )}
      <div className={controlStyles.bar}>
        <input type="search" aria-label="Search report" value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder={certificates ? "Search name, issuer or host" : "Search software or announcements"}
          className={`${controlStyles.field} w-full sm:w-72`} />
        {certificates && (
          <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Certificate expiry">
            {EXPIRY_FILTERS.map((filter) => (
              <FilterPill key={filter.label} label={filter.label} active={search.expiry === filter.value}
                count={counts?.[filter.count]} onClick={() => update({ expiry: filter.value })} />
            ))}
          </div>
        )}
        {!certificates && !isLoading && !isError && <span className="text-xs text-text-muted">
          {total} {total === 1 ? "software product" : "software products"}
        </span>}
      </div>
      {!isLoading && !isError && search.open && !groups.some((group) => group.key === search.open) && (
        <p className="text-xs text-text-secondary">The selected row is no longer on this page.</p>
      )}
      <TableCard footer={showPagination(pages, total) && (
        <PaginationBar page={page} pageSize={pageSize} totalPages={pages}
          onPrev={() => update({ page: page - 1 })} onNext={() => update({ page: page + 1 })}
          onPageSizeChange={(size) => update({ size })} className="pt-2" />
      )}>
        <DataTable aria-label={certificates ? "Certificates" : "Service report"} className={certificates ? "table-fixed sm:table-auto" : undefined}>
          <TableHead>
            <SortTh label={certificates ? "Name" : "Software"} column="name" {...sortProps} />
            {certificates ? (
              <>
                <SortTh label="Expires" column="expires" {...sortProps} className="w-[9.5rem] sm:w-auto" />
                <SortTh label="Issued by" column="issuer" {...sortProps} className="hidden sm:table-cell" />
                <SortTh label="Used on" column="host_count" {...sortProps} className="hidden sm:table-cell" />
              </>
            ) : (
              <>
                <SortTh label="Version" column="version" {...sortProps} />
                <SortTh label="Devices" column="host_count" {...sortProps} className="w-24" />
              </>
            )}
          </TableHead>
          <tbody>
            {isLoading ? (
              <TableMessage colSpan={columns}><Skeleton className="h-4 w-full" /></TableMessage>
            ) : isError ? (
              <TableMessage colSpan={columns} tone="danger">Could not load this report. Try again.</TableMessage>
            ) : groups.length === 0 ? (
              <TableMessage colSpan={columns}>
                {page > 1 ? <button className="text-accent" onClick={() => update({ page: 1 })}>Return to page 1</button>
                  : certificates && search.expiry ? "No certificates match this filter."
                    : search.q ? "No results match your search." : "No current observations for this report."}
              </TableMessage>
            ) : groups.map((group) => {
              const open = group.key === search.open;
              const Icon = open ? ChevronDown : ChevronRight;
              const toggle = () => update({ open: open ? undefined : group.key });
              return (
                <Fragment key={group.key}>
                  <tr className={`${tableStyles.row} ${tableStyles.rowInteractive}`} onClick={toggle}>
                    <Td className={certificates ? "align-top" : undefined}>
                      <button type="button" aria-expanded={open}
                        className={cn("flex gap-2 text-left font-medium", certificates ? "items-start" : "items-center")}>
                        <Icon aria-hidden className={cn("size-4 shrink-0", certificates && "mt-0.5")} />
                        <span className="[overflow-wrap:anywhere]">{group.name || (certificates ? "No names stated" : "Software not stated")}</span>
                      </button>
                      {certificates && (
                        <div className="ml-6">
                          {!!group.other_names && <span className="hidden text-xs text-text-muted sm:block">
                            and {group.other_names} more {group.other_names === 1 ? "name" : "names"}
                          </span>}
                          <div className="sm:hidden"><CertificateUsage group={group} compact /></div>
                        </div>
                      )}
                    </Td>
                    {certificates ? (
                      <>
                        <Td className="align-top text-right sm:text-left"><Expiry expires={group.expires} now={now} /></Td>
                        <Td className="hidden align-top [overflow-wrap:anywhere] sm:table-cell">{group.issuer || "Issuer not stated"}</Td>
                        <Td className="hidden align-top sm:table-cell"><CertificateUsage group={group} /></Td>
                      </>
                    ) : (
                      <>
                        <Td className="[overflow-wrap:anywhere]">{versionSummary(group.versions)}</Td>
                        <Td className="tabular-nums">{group.host_count}</Td>
                      </>
                    )}
                  </tr>
                  {open && <tr className={tableStyles.row}>
                    <Td colSpan={columns}><Devices group={group} kind={kind} update={update}
                      page={search.devicePage ?? 1} size={search.deviceSize ?? 50} /></Td>
                  </tr>}
                </Fragment>
              );
            })}
          </tbody>
        </DataTable>
      </TableCard>
    </div>
  );
}
