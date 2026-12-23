import { memo, useMemo, useState, type MouseEvent, type PointerEvent, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import type { AddressCell, AddressMap, AddressMapNetwork } from "../../api/hooks/use-overview";
import { cn } from "../../lib/utils";
import {
  BUILDING_MARGIN,
  MIN_LABEL_WIDTH,
  cellAddress,
  offsetAt,
  skylineLayout,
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
import { DigitalRain } from "./digital-rain";
import { plural } from "./text";

type CellState = NonNullable<AddressCell["state"]>;

const STATE_TEXT: Record<CellState, string> = {
  answered: "Answered last time",
  new: "First found this week",
  no_answer: "Did not answer last time",
  gone: "Gone",
};

const SINGLE_ADDRESS_PREFIX = 32;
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

function activityText(discovering: boolean, scanning: boolean): string | null {
  if (discovering) return scanning ? "Discovery and scan running" : "Discovery running";
  return scanning ? "Scan running" : null;
}

interface Hover {
  offset: number;
  left: number;
  top: number;
}

/** The window under the pointer; the building may be drawn larger or smaller than its layout. */
function pointed(event: MouseEvent<SVGSVGElement>, layout: BuildingLayout) {
  const box = event.currentTarget.getBoundingClientRect();
  const scale = box.width / layout.width || 1;
  const offset = offsetAt(layout, (event.clientX - box.left) / scale, (event.clientY - box.top) / scale);
  return { box, scale, offset };
}

function Building({
  network,
  layout,
  scale,
  skyline,
  shrinks,
  scanning,
}: {
  network: AddressMapNetwork;
  layout: BuildingLayout;
  scale: number;
  skyline: number;
  shrinks: boolean;
  scanning: boolean;
}) {
  const navigate = useNavigate();
  const [hover, setHover] = useState<Hover | null>(null);
  const cells = useMemo(
    () => new Map((network.cells ?? []).map((c) => [c.offset ?? 0, c])),
    [network.cells],
  );
  const name = network.name || network.cidr;
  const activity = activityText(network.discovery_started_at !== undefined, scanning);
  const hovered = hover ? cells.get(hover.offset) : undefined;
  const tooltip = hover && describeCell(network, hover.offset, hovered);
  const mark = hover && windowPosition(layout, hover.offset);

  function track(event: PointerEvent<SVGSVGElement>) {
    const { box, scale: drawn, offset } = pointed(event, layout);
    if (offset === (hover?.offset ?? null)) return;
    if (offset === null) return setHover(null);
    const { x, y } = windowPosition(layout, offset);
    setHover({
      offset,
      left: Math.min(Math.max(box.left + x * drawn, TOOLTIP_MARGIN), window.innerWidth - TOOLTIP_MARGIN),
      top: box.top + y * drawn,
    });
  }

  function open(event: MouseEvent<SVGSVGElement>) {
    const { offset } = pointed(event, layout);
    const cell = offset === null ? undefined : cells.get(offset);
    if (!cell) return;
    void navigate({
      to: "/hosts",
      search: cell.host_id ? { hostId: cell.host_id } : { net: cell.address },
    });
  }

  return (
    <li
      className={cn("max-w-full", !shrinks && "shrink-0")}
      style={{ minWidth: MIN_LABEL_WIDTH + 2 * BUILDING_MARGIN }}
    >
      {/* The ground reaches past the building on both sides; the list cuts it off. */}
      <div
        className={cn(
          "relative flex items-end border-b border-map-gone px-4",
          "lg:before:absolute lg:before:top-full lg:before:-inset-x-[100vw] lg:before:border-b lg:before:border-map-gone",
          shrinks && "max-md:h-auto! before:absolute before:top-full before:-inset-x-[100vw] before:border-b before:border-map-gone",
        )}
        style={{ height: skyline + 1 }}
      >
        <svg
          role="img"
          aria-label={`Address map of ${name}`}
          viewBox={`0 0 ${layout.width} ${layout.height}`}
          width={layout.width * scale}
          height={layout.height * scale}
          data-no-transition
          className={cn("block max-w-full h-auto", hovered && "cursor-pointer")}
          onPointerMove={track}
          onPointerLeave={() => setHover(null)}
          onClick={open}
        >
          <Windows network={network} layout={layout} />
          {activity !== null && <DigitalRain layout={layout} />}
          {mark && (
            <rect
              x={mark.x - 1}
              y={mark.y - 1}
              width={8}
              height={11}
              className="fill-none stroke-text-primary"
            />
          )}
          {activity !== null && (
            <rect
              width={3}
              height={layout.height}
              className="map-sweep fill-map-host opacity-50 pointer-events-none"
              style={{ "--sweep-distance": `${layout.width - 3}px` } as React.CSSProperties}
            />
          )}
        </svg>
      </div>
      <div className="pt-2 pl-4 pr-1 text-xs text-text-secondary"
        style={{ maxWidth: Math.max(layout.width * scale, MIN_LABEL_WIDTH) + 2 * BUILDING_MARGIN }}
      >
        <Link
          to="/hosts"
          search={{ net: network.cidr }}
          className="block w-fit max-w-full truncate text-sm font-semibold [font-stretch:112%] text-text-primary hover:underline underline-offset-3 rounded focus:outline-none focus-visible:ring-2 focus-visible:ring-accent/50"
        >
          {name}
        </Link>
        <p className="break-all">{network.cidr}</p>
        <p>{networkSummary(network)}</p>
        {activity !== null && <p>{activity}</p>}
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

/**
 * Every network as a building, side by side and centered on one ground line.
 * Many networks scroll sideways on a narrow screen, where the list draws the
 * ground beside them; one or two shrink to fit.
 */
export function Skyline({
  networks,
  scanning,
}: {
  networks: AddressMapNetwork[];
  /** IDs of the networks a scan is running on. */
  scanning: ReadonlySet<string>;
}) {
  const layout = useMemo(() => skylineLayout(networks.map((n) => n.cell_count ?? 0)), [networks]);
  return (
    <ul
      aria-label="Networks"
      className={cn(
        "flex gap-y-6 -mx-4 md:-mx-7 lg:mx-0 lg:justify-center lg:overflow-x-clip",
        layout.few
          ? "justify-center overflow-x-clip max-md:flex-wrap"
          : cn(
              "max-lg:overflow-x-auto max-lg:pb-2 md:max-lg:px-3 lg:flex-wrap",
              "max-lg:before:grow max-lg:before:h-(--ground) max-lg:before:border-b max-lg:before:border-map-gone",
              "max-lg:after:grow max-lg:after:h-(--ground) max-lg:after:border-b max-lg:after:border-map-gone",
            ),
      )}
      style={{ "--ground": `${layout.height + 1}px` } as React.CSSProperties}
    >
      {networks.map((n, i) => {
        const building = layout.buildings[i];
        return (
          building && (
            <Building
              key={n.id}
              network={n}
              layout={building}
              scale={layout.scale}
              skyline={layout.height}
              shrinks={layout.few}
              scanning={scanning.has(n.id ?? "")}
            />
          )
        );
      })}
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
