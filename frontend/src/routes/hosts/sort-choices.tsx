import { useId } from "react";
import type { HostSortColumn } from "../../api/hooks/use-hosts";
import type { SortOrder } from "../../components/sort-header";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { SORT_LABELS } from "./columns";

interface SortChoicesProps {
  sortBy: HostSortColumn;
  sortOrder: SortOrder;
  onChange: (column: HostSortColumn, order: SortOrder) => void;
}

/** The list's order, for phones, where no column headers show. */
export function SortChoices({ sortBy, sortOrder, onChange }: SortChoicesProps) {
  const id = useId();
  return (
    <div className="grid w-52 grid-cols-[auto_1fr] items-center gap-2 px-3 pb-2 text-text-muted">
      <label htmlFor={`${id}-by`}>Sort by</label>
      <select id={`${id}-by`} value={sortBy} className={cn(controlStyles.field, "w-full min-w-0")}
        onChange={(e) => onChange(e.target.value as HostSortColumn, sortOrder)}>
        {Object.entries(SORT_LABELS).map(([column, label]) => <option key={column} value={column}>{label}</option>)}
      </select>
      <label htmlFor={`${id}-order`}>Order</label>
      <select id={`${id}-order`} value={sortOrder} className={cn(controlStyles.field, "w-full min-w-0")}
        onChange={(e) => onChange(sortBy, e.target.value as SortOrder)}>
        <option value="asc">Ascending</option>
        <option value="desc">Descending</option>
      </select>
    </div>
  );
}
