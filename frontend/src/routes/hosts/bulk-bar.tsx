import { DeviceAction } from "./device-addresses";
import { useState } from "react";
import { Play, Plus, Sparkles, Trash2 } from "lucide-react";
import { Button } from "../../components/button";

/** The most hosts one bulk request may change (the API's cap). */
const MAX_BULK_HOSTS = 500;

/** The space a moved menu keeps to the right edge of the page, in pixels. */
const MENU_EDGE_GAP = 8;

/**
 * Ref of a menu that hangs from its button's left edge: moves it left when it
 * would pass the right edge of the page. The bar wraps, so where the button
 * ends up is only known once it is laid out.
 */
function keepInPage(menu: HTMLDivElement | null) {
  if (!menu) return;
  const place = () => {
    menu.style.left = "0px";
    const room = document.documentElement.clientWidth - MENU_EDGE_GAP;
    const past = Math.ceil(menu.getBoundingClientRect().right - room);
    if (past > 0) menu.style.left = `${-past}px`;
  };
  place();
  window.addEventListener("resize", place);
  return () => window.removeEventListener("resize", place);
}

/**
 * The bar above the hosts table while hosts are selected. An action left
 * undefined (the session may not take it) is not shown.
 */
export function BulkActionBar({
  selectedCount,
  addressCount,
  onTags,
  joinIds,
  pageCount,
  pageSelected,
  totalMatching,
  allMatching,
  groups,
  deleting,
  addingToGroup,
  onToggleAllMatching,
  onDeviceType,
  onOS,
  onScan,
  onSmartScan,
  onAddToGroup,
  onDelete,
  onClear,
}: {
  selectedCount: number;
  addressCount: number;
  onTags?: () => void;
  joinIds?: string[];
  /** Hosts on the current page. */
  pageCount: number;
  pageSelected: boolean;
  totalMatching: number;
  /** The selection stands for every host matching the filters. */
  allMatching: boolean;
  groups: Array<{ id: string; name: string; color?: string }>;
  deleting: boolean;
  addingToGroup: boolean;
  onToggleAllMatching: () => void;
  onDeviceType?: () => void;
  onOS?: () => void;
  onScan?: () => void;
  onSmartScan?: () => void;
  onAddToGroup?: (groupId: string) => void;
  onDelete?: () => void;
  onClear: () => void;
}) {
  const [groupOpen, setGroupOpen] = useState(false);
  const canActOnAll = !!(onDeviceType || onOS || onSmartScan || onDelete || onScan || onAddToGroup || onTags);

  return (
    <div className="flex items-center gap-3 px-4 py-2 rounded-lg border border-border bg-surface-raised text-xs flex-wrap">
      <span className="text-text-secondary font-medium">
        {allMatching
          ? `All ${totalMatching} matching hosts selected`
          : `${selectedCount} selected`}
      </span>
      {addressCount > 0 && <span>{addressCount} {addressCount === 1 ? "address" : "addresses"}</span>}
      {onTags && <Button onClick={onTags} size="sm">Edit tags…</Button>}
      {canActOnAll && pageSelected && totalMatching > pageCount &&
        (totalMatching <= MAX_BULK_HOSTS ? (
          <button
            type="button"
            onClick={onToggleAllMatching}
            className="text-accent hover:underline"
          >
            {allMatching
              ? `Select only this page (${pageCount})`
              : `Select all ${totalMatching} matching hosts`}
          </button>
        ) : (
          <span className="text-text-muted">
            {totalMatching} hosts match; narrow the filter to {MAX_BULK_HOSTS} or fewer to change them
            all at once.
          </span>
        ))}
      {!allMatching && joinIds && joinIds.length > 1 && (
        <DeviceAction key={joinIds.join(",")} edit={{ ids: joinIds }} done={onClear} />
      )}
      {onDeviceType && (
        <Button onClick={onDeviceType} className="text-xs h-7 px-2">
          Set device type…
        </Button>
      )}
      {onOS && (
        <Button onClick={onOS} className="text-xs h-7 px-2">
          Set OS…
        </Button>
      )}
      {onScan && (
        <Button
          icon={<Play className="h-3.5 w-3.5" />}
          onClick={onScan}
          className="text-xs h-7 px-2"
        >
          Scan selected
        </Button>
      )}
      {onSmartScan && (
        <Button
          icon={<Sparkles className="h-3.5 w-3.5" />}
          onClick={onSmartScan}
          className="text-xs h-7 px-2"
        >
          Smart scan…
        </Button>
      )}
      {onAddToGroup && groups.length > 0 && (
        <div className="relative">
          <Button
            icon={<Plus className="h-3.5 w-3.5" />}
            onClick={() => setGroupOpen((o) => !o)}
            loading={addingToGroup}
            className="text-xs h-7 px-2"
          >
            Add to group
          </Button>
          {groupOpen && (
            <div ref={keepInPage} className="absolute left-0 top-full mt-1 z-30 w-44 bg-surface border border-border rounded-md shadow-lg py-1 max-h-48 overflow-y-auto">
              {groups.map((g) => (
                <button
                  key={g.id}
                  type="button"
                  onClick={() => {
                    setGroupOpen(false);
                    onAddToGroup(g.id);
                  }}
                  className="w-full text-left px-3 py-1.5 text-xs hover:bg-surface-raised flex items-center gap-2"
                >
                  <span
                    className="h-2 w-2 rounded-full shrink-0"
                    style={{ backgroundColor: g.color ?? "#64748b" }}
                  />
                  <span className="truncate">{g.name}</span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}
      {onDelete && (
        <Button
          variant="danger"
          icon={<Trash2 className="h-3.5 w-3.5" />}
          loading={deleting}
          onClick={onDelete}
          className="text-xs h-7 px-2"
        >
          Delete selected…
        </Button>
      )}
      <button
        type="button"
        onClick={onClear}
        className="text-text-muted hover:text-text-primary transition-colors"
      >
        Clear
      </button>
    </div>
  );
}
