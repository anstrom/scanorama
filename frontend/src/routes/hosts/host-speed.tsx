const highLatencyMs = 100;

export function HostSpeed({ ms }: { ms?: number | null }) {
  if (ms == null) return <span title="No response time recorded">—</span>;
  const high = ms > highLatencyMs;
  return (
    <span
      className={high ? "whitespace-nowrap tabular-nums font-medium text-warning" : "whitespace-nowrap tabular-nums"}
      title={high ? `Average round-trip time · High latency (> ${highLatencyMs} ms)` : "Average round-trip time"}
    >
      {ms} ms
    </span>
  );
}
