// Geometry of the address map: every network is a building with one window per
// address, or per block of addresses in a large network.

/** Distance between windows, and the size of one, in pixels. */
export const PITCH_X = 8;
export const PITCH_Y = 12;
const WINDOW_W = 6;
const WINDOW_H = 9;
const GONE_H = 3;
export const PAD = 5;
/** Windows per floor for up to a /24; larger networks get wider, not taller. */
const FLOOR = 16;
const MAX_FLOORS = 16;
/** One or two networks get low, wide buildings that fill the panel. */
const FEW_NETWORKS = 2;
const LOW_FLOORS = 8;
const MAX_LOW_COLUMNS = 64;
/** How far one or two buildings are enlarged: to this size, and never beyond the limit. */
const SKYLINE_W = 960;
const SKYLINE_H = 210;
const MAX_SCALE = 1.75;
/** Space on both sides of a building, and the least width its label needs. */
export const BUILDING_MARGIN = 16;
export const MIN_LABEL_WIDTH = 128;

export interface BuildingLayout {
  cells: number;
  columns: number;
  width: number;
  height: number;
}

export function buildingLayout(cellCount: number, low = false): BuildingLayout {
  const lowColumns = Math.ceil(cellCount / LOW_FLOORS);
  const wide = low && lowColumns <= MAX_LOW_COLUMNS ? lowColumns : Math.ceil(cellCount / MAX_FLOORS);
  const columns =
    cellCount <= FLOOR
      ? Math.max(cellCount, 1)
      : Math.max(FLOOR, wide);
  const floors = Math.max(Math.ceil(cellCount / columns), 1);
  return {
    cells: cellCount,
    columns,
    width: columns * PITCH_X + 2 * PAD,
    height: floors * PITCH_Y + 2 * PAD,
  };
}

export interface SkylineLayout {
  few: boolean;
  scale: number;
  height: number;
  buildings: BuildingLayout[];
}

/** The buildings of all networks; one or two are enlarged to fill the panel. */
export function skylineLayout(cellCounts: readonly number[]): SkylineLayout {
  const few = cellCounts.length <= FEW_NETWORKS;
  const buildings = cellCounts.map((n) => buildingLayout(n, few));
  const height = Math.max(0, ...buildings.map((b) => b.height));
  const width = buildings.reduce(
    (sum, b) => sum + Math.max(b.width, MIN_LABEL_WIDTH) + 2 * BUILDING_MARGIN,
    0,
  );
  const fill = Math.min(SKYLINE_W / width, SKYLINE_H / height);
  const scale = few ? Math.min(MAX_SCALE, Math.max(1, fill)) : 1;
  return { few, scale, height: height * scale, buildings };
}

/** The top left corner of a window. */
export function windowPosition(layout: BuildingLayout, offset: number) {
  return {
    x: PAD + (offset % layout.columns) * PITCH_X + (PITCH_X - WINDOW_W) / 2,
    y: PAD + Math.floor(offset / layout.columns) * PITCH_Y + (PITCH_Y - WINDOW_H) / 2,
  };
}

/** The window at a point of the building, or null outside the windows. */
export function offsetAt(layout: BuildingLayout, x: number, y: number): number | null {
  const column = Math.floor((x - PAD) / PITCH_X);
  const floor = Math.floor((y - PAD) / PITCH_Y);
  if (column < 0 || column >= layout.columns || floor < 0) return null;
  const offset = floor * layout.columns + column;
  return offset < layout.cells ? offset : null;
}

export type WindowShape = "full" | "outline" | "sill" | "slash";

/** One SVG path that draws the same shape in every listed window. */
export function windowsPath(
  layout: BuildingLayout,
  offsets: readonly number[],
  shape: WindowShape,
): string {
  return offsets
    .map((offset) => {
      const { x, y } = windowPosition(layout, offset);
      switch (shape) {
        case "full":
          return `M${x} ${y}h${WINDOW_W}v${WINDOW_H}h-${WINDOW_W}z`;
        case "outline":
          return `M${x + 0.5} ${y + 0.5}h${WINDOW_W - 1}v${WINDOW_H - 1}h-${WINDOW_W - 1}z`;
        case "sill":
          return `M${x} ${y + WINDOW_H - GONE_H}h${WINDOW_W}v${GONE_H}h-${WINDOW_W}z`;
        case "slash":
          return `M${x} ${y + WINDOW_H}l${WINDOW_W} -${WINDOW_H}`;
      }
    })
    .join("");
}

const IPV4_BITS = 32;

/**
 * The address of a window without a host, or its block in CIDR notation; null
 * for IPv6, whose networks only have windows for known hosts.
 */
export function cellAddress(cidr: string, cellPrefix: number, offset: number): string | null {
  const octets = (cidr.split("/")[0] ?? "").split(".").map(Number);
  if (octets.length !== 4 || octets.some((o) => !Number.isInteger(o))) return null;
  const base = octets.reduce((n, o) => n * 256 + o, 0);
  const address = base + offset * 2 ** (IPV4_BITS - cellPrefix);
  const text = [24, 16, 8, 0].map((shift) => Math.floor(address / 2 ** shift) % 256).join(".");
  return cellPrefix === IPV4_BITS ? text : `${text}/${cellPrefix}`;
}
