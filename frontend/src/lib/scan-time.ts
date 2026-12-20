import { formatDuration } from "./utils";

export function formatPortTime(ms?: number, ports?: number): string {
  if (!ms || !ports || ms < 0 || ports < 0) return "—";
  const rate = ms / ports;
  if (rate < 0.1) return "<0.1 ms/port";
  return `${Number(rate.toFixed(1))} ms/port`;
}

export function formatScanTime(ms?: number, ports?: number): string {
  if (!ms) return "—";
  return ports
    ? `${formatDuration(ms)} · ${formatPortTime(ms, ports)}`
    : formatDuration(ms);
}
