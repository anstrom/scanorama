// The Hosts page's search box and filter selects.

import { Search } from "lucide-react";
import { DEVICE_TYPES, DEVICE_TYPE_META, isDeviceType, type DeviceType } from "../../lib/device-types";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { CLASSIFICATION_FILTERS, isClassificationFilter, type ClassificationFilter } from "./list-filters";
import type { HostStatus, HostsSearch } from "./search";

interface FilterControlsProps {
  search: string;
  onSearch: (text: string) => void;
  status: HostStatus | "all";
  conflicts: HostsSearch["conflicts"];
  scanning: HostsSearch["scanning"];
  os: string;
  osFamilies: string[];
  deviceType: DeviceType | "";
  classification: ClassificationFilter;
  vendor: string;
  onVendor: (text: string) => void;
  /** Applies a select's choice to the list filters. */
  onChange: (patch: Partial<HostsSearch>) => void;
}

export function FilterControls({
  search,
  onSearch,
  status,
  scanning,
  conflicts,
  os,
  osFamilies,
  deviceType,
  classification,
  vendor,
  onVendor,
  onChange,
}: FilterControlsProps) {
  return (
    <>
      <div className="relative flex-1 min-w-40 max-w-sm">
        <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
        <input
          type="text"
          placeholder="Search by IP or name…"
          value={search}
          onChange={(e) => onSearch(e.target.value)}
          className={cn(controlStyles.field, "w-full pl-8")}
          aria-label="Search hosts"
        />
      </div>

      <select
        value={status}
        onChange={(e) => {
          const v = e.target.value as HostStatus | "all";
          onChange({ status: v === "all" ? undefined : v });
        }}
        className={controlStyles.field}
        aria-label="Filter by status"
      >
        <option value="all">All statuses</option>
        <option value="up">Up</option>
        <option value="down">Down</option>
        <option value="unknown">Unknown</option>
        <option value="gone">Gone</option>
      </select>

      <select
        value={scanning ?? ""}
        onChange={(e) => {
          const value = e.target.value;
          onChange({ scanning: value === "active" || value === "paused" ? value : undefined });
        }}
        className={controlStyles.field}
        aria-label="Filter by scanning state"
      >
        <option value="">All scanning states</option>
        <option value="active">Active</option>
        <option value="paused">Paused</option>
      </select>

      <select
        value={conflicts ?? ""}
        onChange={(e) => {
          const value = e.target.value;
          onChange({ conflicts: value === "pending" || value === "none" ? value : undefined });
        }}
        className={controlStyles.field}
        aria-label="Filter by MAC conflicts"
      >
        <option value="">Any MAC state</option>
        <option value="pending">Pending MAC conflicts</option>
        <option value="none">No MAC conflicts</option>
      </select>

      <select
        value={os}
        onChange={(e) => onChange({ os: e.target.value || undefined })}
        // As wide as its longest option, and the URL's os value is one of them.
        className={cn(controlStyles.field, "max-w-full sm:max-w-48")}
        aria-label="Filter by OS family"
      >
        <option value="">All OS families</option>
        {osFamilies.map((family) => (
          <option key={family} value={family}>
            {family}
          </option>
        ))}
      </select>

      <select
        value={deviceType}
        onChange={(e) => onChange({ type: isDeviceType(e.target.value) ? e.target.value : undefined })}
        className={controlStyles.field}
        aria-label="Filter by device type"
      >
        <option value="">All types</option>
        {DEVICE_TYPES.map((t) => (
          <option key={t} value={t}>
            {DEVICE_TYPE_META[t].label}
          </option>
        ))}
      </select>

      <select
        value={classification}
        onChange={(e) => {
          const v = e.target.value;
          onChange({ class: isClassificationFilter(v) && v !== "" ? v : undefined });
        }}
        className={controlStyles.field}
        aria-label="Filter by classification"
      >
        {Object.entries(CLASSIFICATION_FILTERS).map(([value, f]) => (
          <option key={value} value={value}>
            {f.label}
          </option>
        ))}
      </select>

      <input
        type="text"
        placeholder="Filter by vendor…"
        value={vendor}
        onChange={(e) => onVendor(e.target.value)}
        className={cn(controlStyles.field, "min-w-36")}
        aria-label="Filter by vendor"
      />
    </>
  );
}
