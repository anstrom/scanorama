// The hosts list on phones: two lines per host instead of a table.

import type { ReactNode } from "react";
import { Skeleton } from "../../components/skeleton";
import { hostDisplayName } from "../../lib/identity-sources";
import { tableStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { HOST_COLUMNS, PHONE_COLUMNS } from "./columns";
import { HostType } from "./host-type";
import { HostTagList, HostValue, StatusDot } from "./list-parts";
import { ProductLabel } from "./products-cell";
import type { HostResponse } from "./types";

interface PhoneListProps {
  hosts: HostResponse[];
  isLoading: boolean;
  isError: boolean;
  colVis: Record<string, boolean>;
  canSelect: boolean;
  selectedIds: Set<string>;
  pageSelected: boolean;
  onToggleAll: () => void;
  onToggle: (id: string, checked: boolean) => void;
  isFocused: (index: number) => boolean;
  rowProps: (index: number) => { id: string; "aria-current": true | undefined };
  onOpen: (host: HostResponse, index: number) => void;
  onTag: (tag: string) => void;
}

const SKELETONS = 8;
const checkbox = "size-4 rounded border-border accent-accent";

export function PhoneList(props: PhoneListProps) {
  const { hosts, colVis, canSelect, selectedIds } = props;
  if (props.isError) return <Message tone="text-danger">Failed to load hosts.</Message>;
  if (props.isLoading) {
    return (
      <div aria-label="Loading hosts">
        {Array.from({ length: SKELETONS }, (_, i) => (
          <div key={i} className={cn(tableStyles.row, "space-y-2 px-3 py-3")}>
            <Skeleton className="h-3 w-40" />
            <Skeleton className="h-3 w-28" />
          </div>
        ))}
      </div>
    );
  }
  if (hosts.length === 0) return <Message tone="text-text-muted">No hosts found.</Message>;

  // Columns the user added, and the one the list is sorted by, under the two lines.
  const extra = HOST_COLUMNS.filter((c) => colVis[c.key] && !PHONE_COLUMNS.includes(c.key));
  return (
    <>
      {canSelect && selectedIds.size > 0 && (
        <label className={cn(tableStyles.row, "flex items-center gap-2 px-3 py-2 text-xs text-text-secondary")}>
          <input
            type="checkbox"
            checked={props.pageSelected}
            ref={(el) => { if (el) el.indeterminate = !props.pageSelected; }}
            onChange={props.onToggleAll}
            className={checkbox}
          />
          Select all hosts on this page
        </label>
      )}
      <ul>
        {hosts.map((host, index) => (
          <li
            key={host.id}
            {...props.rowProps(index)}
            onClick={() => props.onOpen(host, index)}
            className={cn(
              tableStyles.row, tableStyles.rowInteractive,
              "flex text-xs",
              props.isFocused(index) && tableStyles.rowFocused,
            )}
          >
            {canSelect && (
              <label className="flex shrink-0 items-start py-2.5 pl-3" onClick={(e) => e.stopPropagation()}>
                <input
                  type="checkbox"
                  aria-label={`Select ${host.ip_address ?? "host"}`}
                  checked={selectedIds.has(host.id ?? "")}
                  onChange={(e) => props.onToggle(host.id ?? "", e.target.checked)}
                  className={checkbox}
                />
              </label>
            )}
            <div className="min-w-0 flex-1 px-3 py-2">
              <Summary host={host} colVis={colVis} />
              {extra.length > 0 && (
                <dl className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 pl-4 text-[11px]">
                  {extra.map((column) => (
                    <div key={column.key} className="flex min-w-0 max-w-full items-center gap-1">
                      <dt className="shrink-0 text-text-muted">{column.label}</dt>
                      <dd className="min-w-0 truncate text-text-secondary">
                        {column.key === "tags"
                          ? <HostTagList host={host} onFilter={props.onTag} />
                          : <HostValue host={host} column={column.key} />}
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </div>
          </li>
        ))}
      </ul>
    </>
  );
}

/** The two lines: name and type, then device and address. */
function Summary({ host, colVis }: { host: HostResponse; colVis: Record<string, boolean> }) {
  const name = colVis.hostname ? hostDisplayName(host) : null;
  const more = (host.addresses?.length ?? 0) - 1;
  const address = (
    <span className="font-mono" title={host.addresses?.map((a) => a.ip_address).join(", ")}>
      {host.ip_address ?? "—"}{more > 0 && ` +${more}`}
    </span>
  );
  return (
    <>
      <div className="flex items-center gap-2">
        <StatusDot status={host.status} />
        <span className="min-w-0 flex-1 truncate font-medium text-text-primary">{name ?? address}</span>
        {colVis.device_type && <span className="shrink-0 text-text-secondary"><HostType type={host.device_type} /></span>}
      </div>
      <div className="mt-0.5 flex items-center gap-2 pl-4 text-text-muted">
        <span className="min-w-0 flex-1">{colVis.products && <ProductLabel host={host} kind="hardware" />}</span>
        {name && <span className="shrink-0">{address}</span>}
      </div>
    </>
  );
}

function Message({ tone, children }: { tone: string; children: ReactNode }) {
  return <p className={cn(tableStyles.message, tone)}>{children}</p>;
}
