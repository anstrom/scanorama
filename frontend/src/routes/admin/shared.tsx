import { cn } from "../../lib/utils";

// ── Helpers ────────────────────────────────────────────────────────────────────

function healthColorClass(status: string): string {
  const s = status.toLowerCase();
  if (s === "healthy" || s === "active") return "bg-success/15 text-success";
  if (s === "degraded") return "bg-warning/15 text-warning";
  if (s === "unhealthy" || s === "error") return "bg-danger/15 text-danger";
  return "bg-text-muted/15 text-text-muted";
}

export function HealthBadge({ status }: { status: string }) {
  return (
    <span
      className={cn(
        "inline-flex items-center px-2 py-0.5 rounded text-xs font-medium",
        healthColorClass(status),
      )}
    >
      {status}
    </span>
  );
}

export function InfoRow({
  icon: Icon,
  label,
  value,
  mono = false,
}: {
  icon: React.ElementType;
  label: string;
  value: React.ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="flex items-start gap-2">
      <Icon className="h-3.5 w-3.5 text-text-muted shrink-0 mt-0.5" />
      <div className="flex flex-col gap-0.5 min-w-0">
        <span className="text-[10px] uppercase tracking-wide text-text-muted">
          {label}
        </span>
        <span
          className={cn(
            "text-xs text-text-primary truncate",
            mono && "font-mono",
          )}
        >
          {value ?? "—"}
        </span>
      </div>
    </div>
  );
}
