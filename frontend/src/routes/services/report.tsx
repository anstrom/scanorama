import { Fragment, useCallback } from "react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { ChevronDown, ChevronRight } from "lucide-react";
import { useReportDevices, useServiceReport, type ReportGroup, type ReportKind } from "../../api/hooks/use-services";
import { PaginationBar, Skeleton } from "../../components";
import { DataTable, SortTh, TableCard, TableHead, TableMessage, Td } from "../../components/data-table";
import { controlStyles, tableStyles } from "../../lib/table-styles";
import { compact, useUrlText } from "../../lib/url-state";
import { showPagination } from "../../lib/pagination";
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
      <p className="p-2 text-text-secondary">{total} {total === 1 ? "device" : "devices"}</p>
      <ul className="divide-y divide-border bg-surface-raised/40 px-3">
        {data.data.map((device) => (
          <li key={device.host_id} className="py-1.5 space-y-1">
            <Link to="/hosts" search={{ hostId: device.host_id }}
              className="font-medium text-accent hover:underline [overflow-wrap:anywhere]">
              {device.display_name}
            </Link>
            {device.endpoints.map((ep) => (
              <div key={`${ep.host_id}/${ep.port}/${ep.protocol}`}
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
        if ("q" in patch || "size" in patch || "sort" in patch) next.page = undefined;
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
  });
  const groups = data?.data ?? [];
  const pages = data?.pagination.total_pages ?? 1;
  const total = data?.pagination.total_items ?? 0;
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
      <div className={controlStyles.bar}>
        <input type="search" aria-label="Search report" value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder={certificates ? "Search names, issuers or addresses" : "Search software or announcements"}
          className={`${controlStyles.field} w-full sm:w-72`} />
        {!isLoading && !isError && <span className="text-xs text-text-muted">
          {total} {certificates ? (total === 1 ? "certificate" : "certificates") : (total === 1 ? "software product" : "software products")}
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
        <DataTable aria-label="Service report">
          <TableHead>
            <SortTh label={certificates ? "Names" : "Software"} column="name" {...sortProps} />
            {certificates && <SortTh label="Issuer" column="issuer" {...sortProps} />}
            {certificates ? <SortTh label="Expires" column="expires" {...sortProps} />
              : <SortTh label="Version" column="version" {...sortProps} />}
            <SortTh label="Devices" column="host_count" {...sortProps} className="w-24" />
          </TableHead>
          <tbody>
            {isLoading ? (
              <TableMessage colSpan={columns}><Skeleton className="h-4 w-full" /></TableMessage>
            ) : isError ? (
              <TableMessage colSpan={columns} tone="danger">Could not load this report. Try again.</TableMessage>
            ) : groups.length === 0 ? (
              <TableMessage colSpan={columns}>
                {page > 1 ? <button className="text-accent" onClick={() => update({ page: 1 })}>Return to page 1</button>
                  : search.q ? "No results match your search." : "No current observations for this report."}
              </TableMessage>
            ) : groups.map((group) => {
              const open = group.key === search.open;
              const Icon = open ? ChevronDown : ChevronRight;
              const toggle = () => update({ open: open ? undefined : group.key });
              return (
                <Fragment key={group.key}>
                  <tr className={`${tableStyles.row} ${tableStyles.rowInteractive}`} onClick={toggle}>
                    {/* The other columns would squeeze the names to a few
                        letters in a narrow window; the table scrolls instead. */}
                    <Td className={certificates ? "min-w-56" : undefined}>
                      <button aria-expanded={open} className="flex gap-2 items-center text-left font-medium">
                        <Icon aria-hidden className="size-4 shrink-0" />
                        <span className="[overflow-wrap:anywhere]">{group.name || (certificates ? "No names stated" : "Software not stated")}</span>
                      </button>
                    </Td>
                    {certificates && <Td className="min-w-32 [overflow-wrap:anywhere]">{group.issuer || "Issuer not stated"}</Td>}
                    <Td className="[overflow-wrap:anywhere]">{certificates ? group.expires?.slice(0, 10) || "No expiry date"
                      : versionSummary(group.versions)}</Td>
                    <Td className="tabular-nums">{group.host_count}</Td>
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
