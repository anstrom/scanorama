// The bar above the hosts list: search, filters, view and the "More" menu.

import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { ArrowUpDown, Columns3, Download, List, ListChecks, RefreshCw, ScanLine, Search } from "lucide-react";
import { Button } from "../../components/button";
import { ColumnChoices } from "../../components/column-choices";
import { FilterBuilder } from "../../components/filter-builder";
import { FiltersButton } from "../../components/filters-button";
import { MoreMenu, type MoreMenuItem } from "../../components/more-menu";
import { downloadExport, type ExportFormat, type ExportParams } from "../../lib/export-url";
import { serializeFilter, type FilterGroup } from "../../lib/filter-expr";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { ActiveFilters } from "./active-filters";
import { HOST_COLUMNS } from "./columns";
import { FiltersPanel, StatusAndType } from "./filters-panel";
import { DEFAULT_HOST_ORDER, DEFAULT_HOST_SORT, HOST_FILTER_KEYS, type HostsSearch } from "./search";
import { SortChoices } from "./sort-choices";
import { ViewSwitch } from "./view-switch";

interface HostsToolbarProps {
  /** False on phones, where all but the search moves behind "Filters" and "More". */
  wide: boolean;
  search: HostsSearch;
  onChange: (patch: Partial<HostsSearch>) => void;
  /** The search box and the maker filter as typed; the URL follows after a pause. */
  text: string;
  onText: (text: string) => void;
  vendor: string;
  onVendor: (text: string) => void;
  osFamilies: string[];
  /** The advanced filter in the URL. */
  activeFilter: FilterGroup | null;
  tags: string[];
  groups: { id: string; name: string }[];
  /** How many hosts match, while a filter is in use and the list is loaded. */
  count: string | undefined;
  exportParams: ExportParams;
  colVis: Record<string, boolean>;
  onToggleColumn: (key: string) => void;
  /** Left out when the session may not do it. */
  onNewScan?: () => void;
  onReclassify?: () => void;
}

export function HostsToolbar({
  wide, search, onChange, text, onText, vendor, onVendor, osFamilies, activeFilter, tags, groups,
  count, exportParams, colVis, onToggleColumn, onNewScan, onReclassify,
}: HostsToolbarProps) {
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [builderOpen, setBuilderOpen] = useState(false);
  const filtersButton = useRef<HTMLButtonElement>(null);
  const filtersPanel = useRef<HTMLDivElement>(null);
  const filtersPanelId = useId();
  const showCoverage = search.view === "coverage";
  const filtered = HOST_FILTER_KEYS.some((key) => search[key] !== undefined);

  // The filters without a control or label of their own in the bar.
  const panelFilters = [
    search.vendor, search.os, search.class, search.scanning, search.conflicts, activeFilter,
    ...(wide ? [] : [search.status, search.type]),
  ].filter(Boolean).length;

  function toggleFilters() {
    setFiltersOpen(!filtersOpen);
    if (!filtersOpen && activeFilter) setBuilderOpen(true);
  }
  // The panel is not next to its button in the Tab order, so it takes the focus.
  useEffect(() => {
    if (filtersOpen) filtersPanel.current?.focus();
  }, [filtersOpen]);
  function closeFiltersOnEscape(event: KeyboardEvent) {
    if (event.key !== "Escape" || !filtersOpen) return;
    event.preventDefault();
    event.stopPropagation();
    setFiltersOpen(false);
    filtersButton.current?.focus();
  }
  function clearFilter(key: keyof HostsSearch) {
    // The label with the focus goes away.
    filtersButton.current?.focus();
    onChange({ [key]: undefined });
  }
  /** Clears every filter; the search text has its own box. */
  function clearAllFilters() {
    onVendor("");
    const used = HOST_FILTER_KEYS.filter((key) => key !== "q" && search[key] !== undefined);
    if (used.length > 0) onChange(Object.fromEntries(used.map((key) => [key, undefined])));
  }

  const exportHosts = (format: ExportFormat) => () =>
    downloadExport("/api/v1/hosts/export", exportParams, format);
  const exportNote = "The OS column includes the version when known.";
  const moreItems: MoreMenuItem[] = [
    ...(!wide && onNewScan ? [{ label: "New scan", icon: ScanLine, onSelect: onNewScan }] : []),
    ...(!wide ? [{
      label: showCoverage ? "List" : "Coverage",
      icon: showCoverage ? List : ListChecks,
      onSelect: () => onChange({ view: showCoverage ? undefined : "coverage" }),
    }] : []),
    ...(!wide && !showCoverage ? [{
      label: "Sort",
      icon: ArrowUpDown,
      panel: <SortChoices sortBy={search.sort ?? DEFAULT_HOST_SORT} sortOrder={search.order ?? DEFAULT_HOST_ORDER}
        onChange={(sort, order) => onChange({ sort, order })} />,
    }] : []),
    ...(!showCoverage ? [{
      label: "Choose columns",
      icon: Columns3,
      panel: <ColumnChoices columns={HOST_COLUMNS} visibility={colVis} onToggle={onToggleColumn} />,
    }] : []),
    { label: "Export as CSV", icon: Download, title: exportNote, onSelect: exportHosts("csv") },
    { label: "Export as JSON", icon: Download, title: exportNote, onSelect: exportHosts("json") },
    ...(onReclassify ? [{
      label: "Reclassify hosts",
      icon: RefreshCw,
      title: "Re-run the device type classifier for the hosts matching the filter",
      onSelect: onReclassify,
    }] : []),
  ];

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-32 flex-1">
          <Search className="absolute left-2.5 top-1/2 -translate-y-1/2 h-3.5 w-3.5 text-text-muted pointer-events-none" />
          <input
            type="text"
            placeholder={wide ? "Search name, address or device…" : "Search hosts"}
            value={text}
            onChange={(e) => onText(e.target.value)}
            className={cn(controlStyles.field, "w-full pl-8")}
            aria-label="Search hosts"
          />
        </div>
        {wide && <StatusAndType search={search} onChange={onChange} />}
        <FiltersButton
          ref={filtersButton}
          count={panelFilters}
          open={filtersOpen}
          panelId={filtersPanelId}
          onClick={toggleFilters}
          onKeyDown={closeFiltersOnEscape}
        />
        {!wide && <MoreMenu items={moreItems} />}
      </div>

      {(wide || filtered) && (
        <div className="flex flex-wrap items-center gap-2">
          {wide && (
            <ViewSwitch
              coverage={showCoverage}
              onChange={(coverage) => onChange({ view: coverage ? "coverage" : undefined })}
            />
          )}
          <ActiveFilters
            search={search}
            activeFilter={activeFilter}
            withStatusAndType={!wide}
            onClear={clearFilter}
          />
          {count && (
            <span role="status" className="text-xs text-text-muted tabular-nums">
              {count}
            </span>
          )}
          {wide && (
            <div className="ml-auto flex items-center gap-2">
              <MoreMenu items={moreItems} />
              {onNewScan && (
                <Button
                  onClick={onNewScan}
                  icon={<ScanLine className="h-3.5 w-3.5" />}
                  className="h-7"
                >
                  New scan
                </Button>
              )}
            </div>
          )}
        </div>
      )}

      {/* Hidden rather than removed, so that closing it keeps conditions not applied yet. */}
      <div
        ref={filtersPanel}
        id={filtersPanelId}
        role="group"
        aria-label="Filters"
        tabIndex={-1}
        hidden={!filtersOpen}
        onKeyDown={closeFiltersOnEscape}
        className="focus:outline-none"
      >
        <FiltersPanel
          search={search}
          onChange={onChange}
          osFamilies={osFamilies}
          vendor={vendor}
          onVendor={onVendor}
          withStatusAndType={!wide}
          onClearAll={clearAllFilters}
          builderOpen={builderOpen}
          onToggleBuilder={() => setBuilderOpen(!builderOpen)}
        >
          {builderOpen && (
            <FilterBuilder
              value={activeFilter}
              onApply={(filter) => onChange({ filter: serializeFilter(filter) })}
              tagSuggestions={tags}
              groupOptions={groups.map((g) => ({ id: g.id, name: g.name }))}
            />
          )}
        </FiltersPanel>
      </div>
    </div>
  );
}
