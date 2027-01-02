import { useCatalog } from "../../api/hooks/use-catalog";
import type { FilterGroup } from "../../lib/filter-expr";
import { FilterChip } from "./filter-chip";
import {
  CLASSIFICATION_LABELS, CONFLICT_LABELS, SCANNING_LABELS, STATUS_LABELS, TYPE_LABELS,
} from "./list-filters";
import type { HostsSearch } from "./search";

function ProductName({ value }: { value: string }) {
  const { data } = useCatalog();
  const product = data?.products.find((p) => (p.host_filter ?? p.id) === value);
  return product?.name ?? (value.startsWith("~") ? "Local product" : value);
}

interface ActiveFiltersProps {
  search: HostsSearch;
  activeFilter: FilterGroup | null;
  /** Whether Status and Type need a label; wide windows show them on their own control. */
  withStatusAndType: boolean;
  onClear: (key: keyof HostsSearch) => void;
}

/** A label for each filter in use, which removes it. */
export function ActiveFilters({ search, activeFilter, withStatusAndType, onClear }: ActiveFiltersProps) {
  return (
    <>
      {withStatusAndType && search.status && (
        <FilterChip label="Status" onClear={() => onClear("status")}>{STATUS_LABELS[search.status]}</FilterChip>
      )}
      {withStatusAndType && search.type && (
        <FilterChip label="Type" onClear={() => onClear("type")}>{TYPE_LABELS[search.type]}</FilterChip>
      )}
      {search.vendor && <FilterChip label="Maker" onClear={() => onClear("vendor")}>{search.vendor}</FilterChip>}
      {search.os && <FilterChip label="Operating system" onClear={() => onClear("os")}>{search.os}</FilterChip>}
      {search.class && (
        <FilterChip label="Identification" onClear={() => onClear("class")}>{CLASSIFICATION_LABELS[search.class]}</FilterChip>
      )}
      {search.scanning && (
        <FilterChip label="Automatic scanning" onClear={() => onClear("scanning")}>{SCANNING_LABELS[search.scanning]}</FilterChip>
      )}
      {search.conflicts && (
        <FilterChip label="MAC address" onClear={() => onClear("conflicts")}>{CONFLICT_LABELS[search.conflicts]}</FilterChip>
      )}
      {search.product && (
        <FilterChip label="Product" onClear={() => onClear("product")}><ProductName value={search.product} /></FilterChip>
      )}
      {search.net && (
        <FilterChip label="Network" onClear={() => onClear("net")}><span className="font-mono">{search.net}</span></FilterChip>
      )}
      {activeFilter && (
        <FilterChip label="Your own conditions" onClear={() => onClear("filter")}>{activeFilter.conditions.length}</FilterChip>
      )}
    </>
  );
}
