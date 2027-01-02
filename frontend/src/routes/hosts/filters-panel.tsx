// The Hosts page's filters: the two selects in the bar and the panel with the others.

import { useId, type ReactNode } from "react";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import {
  CLASSIFICATION_LABELS, CONFLICT_LABELS, SCANNING_LABELS, STATUS_LABELS, TYPE_LABELS,
} from "./list-filters";
import type { HostsSearch } from "./search";

type Options = Record<string, string>;

interface BarSelectProps {
  name: string;
  /** What the filter narrows; the control shows it with the value, "Status: Up". */
  label: string;
  anyLabel: string;
  value: string;
  options: Options;
  onChange: (value: string) => void;
}

function BarSelect({ name, label, anyLabel, value, options, onChange }: BarSelectProps) {
  return (
    <select
      aria-label={name}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      className={cn(controlStyles.field, "shrink-0", value && "border-accent font-medium")}
    >
      <option value="">{anyLabel}</option>
      {Object.entries(options).map(([key, text]) => (
        <option key={key} value={key}>{key === value ? `${label}: ${text}` : text}</option>
      ))}
    </select>
  );
}

interface FilterProps {
  search: HostsSearch;
  /** Applies a choice to the list filters. */
  onChange: (patch: Partial<HostsSearch>) => void;
}

/** A select's value as a search param; the selects offer only valid ones. */
const param = <K extends keyof HostsSearch>(key: K, value: string) =>
  ({ [key]: value || undefined }) as Partial<HostsSearch>;

/** Status and Type, which wide windows keep in the bar. */
export function StatusAndType({ search, onChange }: FilterProps) {
  return (
    <>
      <BarSelect name="Filter by status" label="Status" anyLabel="Any status" value={search.status ?? ""}
        options={STATUS_LABELS} onChange={(v) => onChange(param("status", v))} />
      <BarSelect name="Filter by device type" label="Type" anyLabel="Any type" value={search.type ?? ""}
        options={TYPE_LABELS} onChange={(v) => onChange(param("type", v))} />
    </>
  );
}

interface FieldSelectProps {
  label: string;
  anyLabel?: string;
  value: string;
  options: Options;
  onChange: (value: string) => void;
}

function FieldSelect({ label, anyLabel = "Any", value, options, onChange }: FieldSelectProps) {
  const id = useId();
  return (
    <div className="min-w-0">
      <label htmlFor={id} className="mb-1 block text-text-muted">{label}</label>
      <select id={id} value={value} onChange={(e) => onChange(e.target.value)} className={cn(controlStyles.field, "w-full")}>
        <option value="">{anyLabel}</option>
        {Object.entries(options).map(([key, text]) => <option key={key} value={key}>{text}</option>)}
      </select>
    </div>
  );
}

interface FiltersPanelProps extends FilterProps {
  osFamilies: string[];
  vendor: string;
  onVendor: (text: string) => void;
  /** Phones have no room for Status and Type in the bar. */
  withStatusAndType: boolean;
  onClearAll: () => void;
  builderOpen: boolean;
  onToggleBuilder: () => void;
  /** The builder for the user's own conditions, while it is open. */
  children?: ReactNode;
}

export function FiltersPanel({
  search, onChange, osFamilies, vendor, onVendor, withStatusAndType, onClearAll,
  builderOpen, onToggleBuilder, children,
}: FiltersPanelProps) {
  const vendorId = useId();
  return (
    <div className="space-y-3 rounded-lg border border-border bg-surface p-3 text-xs">
      <div className="grid grid-cols-2 gap-x-3 gap-y-2.5 sm:grid-cols-3">
        {withStatusAndType && (
          <>
            <FieldSelect label="Status" value={search.status ?? ""} options={STATUS_LABELS}
              onChange={(v) => onChange(param("status", v))} />
            <FieldSelect label="Type" value={search.type ?? ""} options={TYPE_LABELS}
              onChange={(v) => onChange(param("type", v))} />
          </>
        )}
        <div className="min-w-0">
          <label htmlFor={vendorId} className="mb-1 block text-text-muted">Maker</label>
          <input id={vendorId} type="text" placeholder="Any" value={vendor}
            onChange={(e) => onVendor(e.target.value)} className={cn(controlStyles.field, "w-full")} />
        </div>
        <FieldSelect label="Operating system" value={search.os ?? ""}
          options={Object.fromEntries(osFamilies.map((family) => [family, family]))}
          onChange={(v) => onChange(param("os", v))} />
        <FieldSelect label="Identification" value={search.class ?? ""} options={CLASSIFICATION_LABELS}
          onChange={(v) => onChange(param("class", v))} />
        <FieldSelect label="Automatic scanning" anyLabel="On or paused" value={search.scanning ?? ""}
          options={SCANNING_LABELS} onChange={(v) => onChange(param("scanning", v))} />
        <FieldSelect label="MAC address" value={search.conflicts ?? ""} options={CONFLICT_LABELS}
          onChange={(v) => onChange(param("conflicts", v))} />
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <button type="button" aria-expanded={builderOpen} onClick={onToggleBuilder}
          className={cn(
            "h-7 rounded border border-border-strong px-2.5 text-text-secondary transition-colors hover:bg-surface-raised hover:text-text-primary",
            builderOpen && "bg-surface-raised text-text-primary",
          )}>
          Combine your own conditions…
        </button>
        <button type="button" onClick={onClearAll} className="h-7 text-text-muted hover:text-text-primary">
          Clear all
        </button>
      </div>
      {children}
    </div>
  );
}
