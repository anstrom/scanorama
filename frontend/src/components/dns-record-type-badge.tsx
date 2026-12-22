import { cn } from "../lib/utils";

// Address records name a host; aliases and the rest are muted so a host's
// own names stand out in mixed lists.
const TYPE_CLASSES: Record<string, string> = {
  A: "bg-accent/15 text-accent",
  AAAA: "bg-accent/15 text-accent",
  CNAME: "bg-warning/15 text-warning",
};

/** A DNS record type (A, AAAA, CNAME, TXT, SRV) as a small monospace badge. */
export function DNSRecordTypeBadge({ type }: { type?: string }) {
  const t = (type ?? "").toUpperCase();
  if (!t) return null;
  return (
    <span
      className={cn(
        "inline-flex items-center px-1.5 py-0.5 rounded font-mono text-[10px] font-medium",
        TYPE_CLASSES[t] ?? "bg-text-muted/15 text-text-muted",
      )}
    >
      {t}
    </span>
  );
}
