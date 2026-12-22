import { RefreshCw } from "lucide-react";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import {
  useSyncDNSZone,
  type DNSZone,
  type DNSZoneSyncSummary,
} from "../../api/hooks/use-dns-zones";
import { useCan } from "../../lib/permissions";
import { cn } from "../../lib/utils";
import { describeSync } from "./dns-zone-format";

export type DNSZoneSyncOutcome =
  | { ok: true; summary?: DNSZoneSyncSummary }
  | { ok: false; message: string };

/**
 * Syncs one zone now. Each button has its own pending state, so syncing one
 * zone leaves the others' buttons alone. The outcome is toasted and passed
 * to onResult.
 */
export function DNSZoneSyncButton({
  zone,
  compact = false,
  onResult,
}: {
  zone: DNSZone;
  compact?: boolean;
  onResult?: (outcome: DNSZoneSyncOutcome) => void;
}) {
  const { mutateAsync: syncZone, isPending } = useSyncDNSZone();
  const { toast } = useToast();
  const canSync = useCan("POST", `/dns-zones/${zone.id ?? ""}/sync`);
  const label = zone.name ?? zone.zone_name ?? "zone";

  async function handleSync(e: React.MouseEvent) {
    // The row opens the detail panel on click; syncing must not.
    e.stopPropagation();
    try {
      const summary = await syncZone(zone.id ?? "");
      toast.success(`Synced "${label}": ${describeSync(summary)}`);
      onResult?.({ ok: true, summary });
    } catch (err) {
      const message = err instanceof Error ? err.message : "The sync failed.";
      toast.error(`Sync of "${label}" failed: ${message}`);
      onResult?.({ ok: false, message });
    }
  }

  if (!canSync) return null;
  if (compact) {
    return (
      <button
        type="button"
        onClick={(e) => void handleSync(e)}
        disabled={isPending}
        aria-label={isPending ? `Syncing ${label}` : `Sync ${label} now`}
        title={isPending ? "Syncing…" : "Sync now"}
        className={cn(
          "p-1 rounded text-text-muted transition-colors",
          "hover:text-accent hover:bg-surface-raised",
          "disabled:opacity-60 disabled:hover:bg-transparent",
        )}
      >
        <RefreshCw className={cn("h-3.5 w-3.5", isPending && "animate-spin")} />
      </button>
    );
  }
  return (
    <Button
      variant="secondary"
      onClick={(e) => void handleSync(e)}
      loading={isPending}
      className="text-xs h-7 px-3"
    >
      {!isPending && <RefreshCw className="h-3 w-3 mr-1" />}
      {isPending ? "Syncing…" : "Sync now"}
    </Button>
  );
}
