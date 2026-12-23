import { memo, useMemo, useState, type PointerEvent, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import type { AddressCell, AddressMap, AddressMapNetwork } from "../../api/hooks/use-overview";
import { cn } from "../../lib/utils";
import {
  buildingLayout,
  cellAddress,
  offsetAt,
  windowPosition,
  windowsPath,
  type BuildingLayout,
} from "./building";
import {
  GONE_HOSTS_SEARCH,
  answeredHostsSearch,
  newHostsSearch,
  noAnswerHostsSearch,
} from "./host-links";
import { plural } from "./text";

type CellState = NonNullable<AddressCell["state"]>;

const STATE_TEXT: Record<CellState, string> = {
  answered: "Answered last time",
  new: "First found this week",
  no_answer: "Did not answer last time",
  gone: "Gone",
};

const SINGLE_ADDRESS_PREFIX = 32;
const MIN_LABEL_WIDTH = 128;
/** Keeps a centered tooltip this far from the edges of the window. */
const TOOLTIP_MARGIN = 120;

const isBlock = (network: AddressMapNetwork) =>
  (network.cell_prefix ?? SINGLE_ADDRESS_PREFIX) < SINGLE_ADDRESS_PREFIX;

/** The windows of one building, one path per kind. */
const Windows = memo(function Windows({
  network,
  layout,
}: {
  network: AddressMapNetwork;
  layout: BuildingLayout;
}) {
  const paths = useMemo(() => {
    const byState: Record<CellState, number[]> = { answered: [], new: [], no_answer: [], gone: [] };
    const taken = new Set<number>();
    for (const cell of network.cells ?? []) {
      byState[cell.state ?? "no_answer"].push(cell.offset ?? 0);
      taken.add(cell.offset ?? 0);
    }
    const excluded: number[] = [];
    for (const run of network.excluded ?? []) {
      const start = run.offset ?? 0;
      for (let i = start; i < start + (run.count ?? 0); i++) {
        if (taken.has(i)) continue;
        taken.add(i);
        excluded.push(i);
      }
    }
    const free: number[] = [];
    for (let i = 0; i < layout.cells; i++) if (!taken.has(i)) free.push(i);
    return {
      free: windowsPath(layout, free, "full"),
      excluded: windowsPath(layout, excluded, "slash"),
      answered: windowsPath(layout, byState.answered, "full"),
      new: windowsPath(layout, byState.new, "full"),
      noAnswer: windowsPath(layout, byState.no_answer, "outline"),
      gone: windowsPath(layout, byState.gone, "sill"),
    };
  }, [network.cells, network.excluded, layout]);

  return (
    <>
      <rect width={layout.width} height={layout.height} className="fill-map-wall" />
      <path d={paths.free} className="fill-map-void" />
      <path d={paths.excluded} className="fill-none stroke-map-gone" />
      <path d={paths.answered} className="fill-map-host" />
      <path d={paths.new} className="fill-map-new" />
      <path d={paths.noAnswer} className="fill-none stroke-map-host opacity-75" />
      <path d={paths.gone} className="fill-map-gone" />
    </>
  );
});

function describeCell(network: AddressMapNetwork, offset: number, cell?: AddressCell) {
  if (cell) {
    const address = cell.address ?? "";
    if (isBlock(network)) {
      const state = cell.state === "new" ? ", some new" : cell.state === "gone" ? ", all gone" : "";
      return { title: address, detail: `${plural(cell.hosts ?? 0, "host")}${state}` };
    }
    const state = STATE_TEXT[cell.state ?? "no_answer"];
    return cell.name
      ? { title: cell.name, detail: `${address}. ${state}` }
      : { title: address, detail: state };
  }
  const address = cellAddress(
    network.cidr ?? "",
    network.cell_prefix ?? SINGLE_ADDRESS_PREFIX,
    offset,
  );
  if (address === null) return null;
  const excluded = (network.excluded ?? []).some(
    (run) => offset >= (run.offset ?? 0) && offset < (run.offset ?? 0) + (run.count ?? 0),
  );
  return { title: address, detail: excluded ? "Excluded from scans" : "Unused" };
}

/** "74 hosts, 1 new", plus what the map leaves out or draws differently. */
function networkSummary(network: AddressMapNetwork): string {
  const parts = [plural(network.host_count ?? 0, "host")];
  if (network.new_count) parts.push(`${network.new_count} new`);
  if (network.omitted_hosts) parts.push(`${network.omitted_hosts} not shown`);
  if (isBlock(network)) parts.push(`a window per /${network.cell_prefix}`);
  return parts.join(", ");
}

interface Hover {
  offset: number;
  left: number;
  top: number;
}

function Building({ network, skyline }: { network: AddressMapNetwork; skyline: number }) {
  const navigate = useNavigate();
  const [hover, setHover] = useState<Hover | null>(null);
  const layout = useMemo(() => buildingLayout(network.cell_count ?? 0), [network.cell_count]);
  const cells = useMemo(
    () => new Map((network.cells ?? []).map((c) => [c.offset ?? 0, c])),
    [network.cells],
  );
  const name = network.name || network.cidr;
  const hovered = hover ? cells.get(hover.offset) : undefined;
  const tooltip = hover && describeCell(network, hover.offset, hovered);
  const mark = hover && windowPosition(layout, hover.offset);

  function track(event: PointerEvent<SVGSVGElement>) {
    const box = event.currentTarget.getBoundingClientRect();
    const offset = offsetAt(layout, event.clientX - box.left, event.clientY - box.top);
    if (offset === (hover?.offset ?? null)) return;
    if (offset === null) return setHover(null);
    const { x, y } = windowPosition(layout, offset);
    setHover({
      offset,
      left: Math.min(Math.max(box.left + x, TOOLTIP_MARGIN), window.innerWidth - TOOLTIP_MARGIN),
      top: box.top + y,
    });
  }

  function open(event: PointerEvent<SVGSVGElement> | React.MouseEvent<SVGSVGElement>) {
    const box = event.currentTarget.getBoundingClientRect();
    const offset = offsetAt(layout, event.clientX - box.left, event.clientY - box.top);
    const cell = offset === null ? undefined : cells.get(offset);
    if (!cell) return;
    void navigate({
      to: "/hosts",
      search: cell.host_id ? { hostId: cell.host_id } : { net: cell.address },
    });
  }

  return (
    <li className="shrink-0" style={{ minWidth: MIN_LABEL_WIDTH }}>
      <div
        className="flex items-end border-b border-map-gone pr-8"
        style={{ height: skyline + 1 }}
      >
        <svg
          role="img"
          aria-label={`Address map of ${name}`}
          width={layout.width}
          height={layout.height}
          data-no-transition
          className={cn("block", hovered && "cursor-pointer")}
          onPointerMove={track}
          onPointerLeave={() => setHover(null)}
          onClick={open}
        >
          <Windows network={network} layout={layout} />
          {mark && (
            <rect
              x={mark.x - 1}
              y={mark.y - 1}
              width={8}
              height={11}
              className="fill-none stroke-text-primary"
            />
          )}
          {network.discovery_started_at && (
            <rect
              width={3}
              height={layout.height}
              className="map-sweep fill-map-host opacity-50 pointer-events-none"
              style={{ "--sweep-distance": `${layout.width - 3}px` } as React.CSSProperties}
            />
          )}
        </svg>
      </div>
      <div className="pt-2 pr-3 text-xs text-text-secondary" style={{ maxWidth: Math.max(layout.width, MIN_LABEL_WIDTH) + 12 }}>
        <Link
          to="/hosts"
          search={{ net: network.cidr }}
          className="block w-fit max-w-full truncate text-sm font-semibold [font-stretch:112%] text-text-primary hover:underline underline-offset-3 rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
        >
          {name}
        </Link>
        <p className="break-all">{network.cidr}</p>
        <p>{networkSummary(network)}</p>
        {network.discovery_started_at && <p>Discovery running</p>}
      </div>
      {tooltip && hover && (
        <div
          role="tooltip"
          className="fixed z-40 pointer-events-none max-w-60 -translate-x-1/2 -translate-y-full rounded border border-border-strong bg-surface-raised px-2 py-1 text-xs shadow-lg"
          style={{ left: hover.left, top: hover.top - 6 }}
        >
          <p className="font-medium text-text-primary truncate">{tooltip.title}</p>
          <p className="text-text-secondary">{tooltip.detail}</p>
        </div>
      )}
    </li>
  );
}

/** Every network as a building, side by side on one ground line. */
export function Skyline({ networks }: { networks: AddressMapNetwork[] }) {
  const skyline = Math.max(...networks.map((n) => buildingLayout(n.cell_count ?? 0).height));
  return (
    <ul
      aria-label="Networks"
      className="flex max-lg:overflow-x-auto lg:flex-wrap gap-y-6 max-lg:-mx-4 max-lg:px-4 md:max-lg:-mx-7 md:max-lg:px-7 max-lg:pb-2"
    >
      {networks.map((n) => (
        <Building key={n.id} network={n} skyline={skyline} />
      ))}
      <li aria-hidden="true" className="grow border-b border-map-gone" style={{ height: skyline + 1 }} />
    </ul>
  );
}

const KEY_MARK: Record<CellState | "free" | "excluded", string> = {
  answered: "h-[9px] bg-map-host",
  new: "h-[9px] bg-map-new",
  no_answer: "h-[9px] border border-map-host opacity-75",
  gone: "h-[3px] bg-map-gone",
  free: "h-[9px] bg-map-void",
  excluded: "h-[9px] bg-linear-to-br from-transparent from-45% via-map-gone via-45% to-transparent to-58%",
};

/** The mark a window has on the map, for the legend and the list of changes. */
export function WindowMark({ state }: { state: keyof typeof KEY_MARK }) {
  return <span aria-hidden="true" className={cn("inline-block w-1.5 shrink-0", KEY_MARK[state])} />;
}

function KeyEntry({ state, children }: { state: keyof typeof KEY_MARK; children: ReactNode }) {
  return (
    <li className="flex items-center gap-2">
      <WindowMark state={state} />
      {children}
    </li>
  );
}

export function MapLegend({ map }: { map: AddressMap }) {
  const since = map.new_since ?? "";
  const totals = map.totals ?? {};
  const outside = map.hosts_outside ?? 0;
  const hasExcluded = (map.networks ?? []).some((n) => (n.excluded ?? []).length > 0);
  const entries = [
    { state: "answered", label: "Answered last time", count: totals.answered, search: answeredHostsSearch(since) },
    { state: "new", label: "New this week", count: totals.new, search: newHostsSearch(since) },
    { state: "no_answer", label: "No answer", count: totals.no_answer, search: noAnswerHostsSearch(since) },
    { state: "gone", label: "Gone", count: totals.gone, search: GONE_HOSTS_SEARCH },
  ] as const;

  return (
    <div className="mt-4 space-y-1.5 text-xs text-text-secondary">
      <ul aria-label="Address map key" className="flex flex-wrap gap-x-5 gap-y-1.5">
        {entries.map(({ state, label, count = 0, search }) => (
          <KeyEntry key={state} state={state}>
            <Link
              to="/hosts"
              search={search}
              className="rounded hover:underline underline-offset-3 focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
            >
              {label} <b className="font-semibold text-text-primary tabular-nums">{count}</b>
            </Link>
          </KeyEntry>
        ))}
        <KeyEntry state="free">Unused address</KeyEntry>
        {hasExcluded && <KeyEntry state="excluded">Excluded from scans</KeyEntry>}
      </ul>
      {outside > 0 && (
        <p>
          The counts include {plural(outside, "host")} outside these networks.
        </p>
      )}
    </div>
  );
}
