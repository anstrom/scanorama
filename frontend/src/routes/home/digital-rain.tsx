import { memo } from "react";
import { PAD, PITCH_X, PITCH_Y, type BuildingLayout } from "./building";

const GLYPHS = "ｱｲｳｴｵｶｷｸｹｺｻｼｽｾﾀﾁﾂﾃﾄﾅﾆﾇﾈﾊﾋﾌﾍﾎﾏﾐﾑﾒﾓﾔﾕﾖﾗﾘﾙﾚ0123456789";
const MIN_TAIL = 5;
const TAIL_RANGE = 6;
const SECONDS_PER_FLOOR = 0.09;
/** Floors a column can start further up, so that some stay dark for a while. */
const MAX_GAP = 10;

/** A number that looks random but is the same on every render. */
function noise(a: number, b: number): number {
  return Math.abs(Math.imul(a * 31 + b + 7, 0x9e3779b1) >> 8);
}

/**
 * Columns of glyphs falling over a building while its network is scanned. Only
 * the Terminal theme shows it (theme-terminal.css); the others have the sweep.
 */
export const DigitalRain = memo(function DigitalRain({ layout }: { layout: BuildingLayout }) {
  const floors = Math.round((layout.height - 2 * PAD) / PITCH_Y);
  return (
    <g aria-hidden="true" data-testid="digital-rain" className="map-rain pointer-events-none">
      <rect width={layout.width} height={layout.height} className="fill-map-wall opacity-50" />
      {Array.from({ length: layout.columns }, (_, column) => {
        const tail = MIN_TAIL + (noise(column, 1) % TAIL_RANGE);
        const steps = floors + tail + (noise(column, 2) % MAX_GAP);
        const seconds = steps * SECONDS_PER_FLOOR * (1 + (noise(column, 3) % 10) / 10);
        return (
          <g
            key={column}
            className="map-rain-drop"
            style={
              {
                "--rain-distance": `${steps * PITCH_Y}px`,
                animationDuration: `${seconds}s`,
                animationDelay: `${-((noise(column, 4) % 100) / 100) * seconds}s`,
                animationTimingFunction: `steps(${steps})`,
              } as React.CSSProperties
            }
          >
            {Array.from({ length: tail }, (_, i) => (
              <text
                key={i}
                x={PAD + (column + 0.5) * PITCH_X}
                y={PAD - i * PITCH_Y - 2}
                textAnchor="middle"
                fontSize={10}
                opacity={1 - i / tail}
                className={i === 0 ? "fill-text-primary" : "fill-action"}
              >
                {GLYPHS[noise(column, 10 + i) % GLYPHS.length]}
              </text>
            ))}
          </g>
        );
      })}
    </g>
  );
});
