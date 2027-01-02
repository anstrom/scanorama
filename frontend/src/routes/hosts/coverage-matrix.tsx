// The coverage view's table: one row per host, with what is known of it.

import { AddressList } from "./device-addresses";
import type { MouseEvent } from "react";
import { ChevronDown, ChevronUp, ChevronsUpDown } from "lucide-react";
import { useHostCoverage, useHostCoverageDetails } from "../../api/hooks/use-host-coverage";
import type { HostListFilters, HostSortColumn } from "../../api/hooks/use-hosts";
import { DataTable, TableHead, TableMessage, Td, Th } from "../../components/data-table";
import { DeviceTypeBadge } from "../../components/device-type-badge";
import type { SortOrder } from "../../components/sort-header";
import { Skeleton } from "../../components";
import type { FilterCondition, FilterGroup } from "../../lib/filter-expr";
import { tableStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import {
  CertificatesCell,
  DeviceCell,
  MACCell,
  NameCell,
  OSCoverageCell,
  PortScanCoverageCell,
  ServicesCell,
} from "./coverage-cells";
import { MISSING_DATA, SCAN_GAPS, hasCondition, toggleCondition } from "./coverage-filter";
import { HostAlertBadges } from "./list-parts";
import type { HostResponse } from "./types";
import { useApplyFilter } from "./use-apply-filter";

const COLUMN_COUNT = 10;
const SKELETON_ROWS = 8;

interface CoverageMatrixProps {
  hosts: HostResponse[];
  isLoading: boolean;
  isError: boolean;
  /** The list's filters, activeFilter included. */
  filters: HostListFilters;
  activeFilter: FilterGroup | null;
  /** False while the filters are not final yet. */
  enabled: boolean;
  onFilter: (filter: FilterGroup | null) => void;
  sortBy: HostSortColumn;
  sortOrder: SortOrder;
  onSort: (column: HostSortColumn) => void;
  canSelect: boolean;
  selectedIds: Set<string>;
  pageSelected: boolean;
  onToggleAll: () => void;
  onToggle: (id: string, checked: boolean) => void;
  isFocused: (index: number) => boolean;
  rowProps: (index: number) => { id: string; "aria-current": true | undefined };
  onOpen: (host: HostResponse, index: number) => void;
}

export function CoverageMatrix(props: CoverageMatrixProps) {
  const { hosts, filters, activeFilter, enabled, canSelect, selectedIds, pageSelected } = props;
  const coverage = useHostCoverage(filters, enabled).data;
  const details = useHostCoverageDetails(hosts.flatMap((h) => h.id ?? []));
  const detailById = new Map(details.data?.hosts?.map((d) => [d.host_id, d]));
  const apply = useApplyFilter(props.onFilter);

  /** A header's coverage: how many of total have the value, filtering to the rest. */
  function gap(name: string, condition: FilterCondition, missing?: number, total?: number) {
    if (missing === undefined || total === undefined) return undefined;
    return {
      name,
      known: total - missing,
      total,
      pressed: hasCondition(activeFilter, condition),
      onToggle: () => apply(toggleCondition(activeFilter, condition)),
    };
  }
  function missingGap(key: (typeof MISSING_DATA)[number]["key"]) {
    const data = MISSING_DATA.find((m) => m.key === key)!;
    return gap(data.label, data.condition, coverage?.missing?.[key], key === "os" ? coverage?.os_general : coverage?.total);
  }
  const [neverScanned, , unknownServices] = SCAN_GAPS;

  const sort = (column: HostSortColumn) => ({
    order: props.sortBy === column ? props.sortOrder : undefined,
    onSort: () => props.onSort(column),
  });

  return (
    <>
      {details.isError && (
        <p role="alert" className="px-3 py-2 text-xs text-danger">
          Could not load services and certificates.
        </p>
      )}
      <DataTable aria-label="Host coverage matrix">
        <TableHead>
          <Th className={tableStyles.checkCell}>
            {canSelect && (
              <input
                type="checkbox"
                aria-label="Select all hosts on this page"
                checked={pageSelected}
                ref={(el) => {
                  if (el) el.indeterminate = selectedIds.size > 0 && !pageSelected;
                }}
                onChange={props.onToggleAll}
                className="rounded border-border cursor-pointer accent-accent"
              />
            )}
          </Th>
          <MatrixTh label="IP Address" sort={sort("ip_address")} />
          <MatrixTh label="Name" sort={sort("display_name")} gap={missingGap("name")} />
          <MatrixTh label="MAC / vendor" gap={missingGap("mac")} />
          <MatrixTh label="OS" sort={sort("os_family")} gap={missingGap("os")} />
          <MatrixTh label="Device type" sort={sort("device_type")} gap={missingGap("device_type")} />
          <MatrixTh
            label="Ports scanned"
            sort={sort("last_port_scan")}
            gap={gap("Ports scanned", neverScanned!.condition, coverage?.missing?.ports, coverage?.total)}
          />
          <MatrixTh
            label="Services identified"
            gap={gap("Services", unknownServices!.condition, coverage?.missing?.services, coverage?.with_open_ports)}
          />
          <MatrixTh label="Certificates" />
          <MatrixTh label="Score" sort={sort("knowledge_score")} />
        </TableHead>
        <tbody>
          {props.isError ? (
            <TableMessage colSpan={COLUMN_COUNT} tone="danger">
              Failed to load hosts.
            </TableMessage>
          ) : props.isLoading ? (
            Array.from({ length: SKELETON_ROWS }, (_, i) => (
              <tr key={i} className={tableStyles.row}>
                <Td colSpan={COLUMN_COUNT}>
                  <Skeleton className="h-3 w-full" />
                </Td>
              </tr>
            ))
          ) : hosts.length === 0 ? (
            <TableMessage colSpan={COLUMN_COUNT}>No hosts found.</TableMessage>
          ) : (
            hosts.map((host, index) => {
              const detail = detailById.get(host.id);
              return (
                <tr
                  key={host.id}
                  {...props.rowProps(index)}
                  onClick={() => props.onOpen(host, index)}
                  className={cn(
                    tableStyles.row,
                    tableStyles.rowInteractive,
                    props.isFocused(index) && tableStyles.rowFocused,
                  )}
                >
                  <Td className={tableStyles.checkCell} onClick={(e: MouseEvent) => e.stopPropagation()}>
                    {canSelect && (
                      <input
                        type="checkbox"
                        aria-label={`Select ${host.ip_address ?? "host"}`}
                        checked={selectedIds.has(host.id ?? "")}
                        onChange={(e) => props.onToggle(host.id ?? "", e.target.checked)}
                        className="rounded border-border cursor-pointer accent-accent"
                      />
                    )}
                  </Td>
                  <Td className="font-mono text-text-primary whitespace-nowrap">
                    <AddressList host={host} />
                    <HostAlertBadges host={host} />
                  </Td>
                  <Td>
                    <NameCell host={host} />
                  </Td>
                  <Td>
                    <MACCell host={host} />
                  </Td>
                  <Td className="text-text-secondary">
                    <OSCoverageCell host={host} />
                  </Td>
                  <Td>
                    <DeviceCell host={host} label={<DeviceTypeBadge type={host.device_type} />} />
                  </Td>
                  <Td className="text-text-secondary">
                    <PortScanCoverageCell host={host} />
                  </Td>
                  <Td className="text-text-secondary">
                    <ServicesCell host={host} detail={detail} failed={details.isError} />
                  </Td>
                  <Td className="text-text-secondary">
                    <CertificatesCell detail={detail} failed={details.isError} />
                  </Td>
                  <Td className="text-text-secondary tabular-nums">{host.knowledge_score ?? "—"}</Td>
                </tr>
              );
            })
          )}
        </tbody>
      </DataTable>
    </>
  );
}

interface MatrixThProps {
  label: string;
  /** Set on columns the API can sort by; order is set while sorted by it. */
  sort?: { order: SortOrder | undefined; onSort: () => void };
  gap?: { name: string; known: number; total: number; pressed: boolean; onToggle: () => void };
}

function MatrixTh({ label, sort, gap }: MatrixThProps) {
  const SortIcon = !sort?.order ? ChevronsUpDown : sort.order === "asc" ? ChevronUp : ChevronDown;
  const missing = gap ? gap.total - gap.known : 0;
  return (
    <th
      // A long label wraps before it pushes the last columns out of the frame.
      className={cn(tableStyles.th, "align-bottom whitespace-normal")}
      aria-label={label}
      aria-sort={sort ? (sort.order ? (sort.order === "asc" ? "ascending" : "descending") : "none") : undefined}
    >
      {sort ? (
        <button
          type="button"
          onClick={sort.onSort}
          className="inline-flex items-center gap-1 text-left uppercase hover:text-text-primary"
        >
          {label}
          <SortIcon className={cn("h-3 w-3 shrink-0", !sort.order && "opacity-30")} aria-hidden />
        </button>
      ) : (
        <span className="block">{label}</span>
      )}
      {gap && (
        <button
          type="button"
          aria-label={`${gap.name}: known for ${gap.known} of ${gap.total} hosts, filter to the ${missing} missing`}
          aria-pressed={gap.pressed}
          disabled={missing === 0 && !gap.pressed}
          onClick={gap.onToggle}
          className={cn(
            "block rounded border px-1 text-[11px] font-normal tabular-nums disabled:opacity-60",
            gap.pressed ? "border-accent bg-accent/10 text-accent" : "border-border enabled:underline",
          )}
        >
          {gap.known}/{gap.total}
        </button>
      )}
    </th>
  );
}
