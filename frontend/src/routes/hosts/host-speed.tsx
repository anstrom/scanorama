export function HostSpeed({ ms }: { ms?: number | null }) {
  if (ms == null) return <span title="No response time recorded">—</span>;
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap" title="Average round-trip time · Slow above 100 ms">
      <span className="tabular-nums">{ms} ms</span>
      {ms > 100 && (
        <span className="rounded border border-warning/20 bg-warning/10 px-1.5 py-0.5 text-[10px] font-medium text-warning">
          Slow
        </span>
      )}
    </span>
  );
}
