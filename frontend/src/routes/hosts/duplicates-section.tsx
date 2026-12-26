import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { GitMerge } from "lucide-react";
import {
  useDismissHostDuplicate,
  useHostDuplicates,
  useMergeHosts,
} from "../../api/hooks/use-host-dhcp-identity";
import { Button } from "../../components/button";
import { Skeleton } from "../../components/skeleton";
import { StatusBadge } from "../../components/status-badge";
import { useToast } from "../../components/toast-provider";
import { getErrorMessage } from "../../api/errors";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime } from "../../lib/utils";

const SIGNAL_LABEL: Record<string, string> = {
  mac: "MAC",
  name: "Name",
  ssh_key: "SSH key",
  certificate: "Certificate",
};

export function DuplicatesSection({ hostId }: { hostId: string }) {
  const { data: duplicates = [], isLoading, isError } =
    useHostDuplicates(hostId);
  const { mutateAsync: mergeHosts, isPending: isMerging } = useMergeHosts();
  const { mutateAsync: dismissDuplicate, isPending: isDismissing } =
    useDismissHostDuplicate();
  const { toast } = useToast();
  const [confirmAction, setConfirmAction] = useState<{
    id: string;
    kind: "merge" | "dismiss";
  }>();
  const canWrite = useCan("POST", `/hosts/${hostId}/merge`);

  if (isLoading) {
    return (
      <section className="mt-5 space-y-2" aria-label="Possible duplicates">
        <h3 className="text-xs font-medium text-text-primary">
          Possible Duplicates
        </h3>
        <Skeleton className="h-12 w-full" />
      </section>
    );
  }

  if (isError) {
    return (
      <section className="mt-5 space-y-1" aria-label="Possible duplicates">
        <h3 className="text-xs font-medium text-text-primary">
          Possible Duplicates
        </h3>
        <p className="text-xs text-danger">
          Failed to check for duplicate hosts.
        </p>
      </section>
    );
  }

  if (duplicates.length === 0) return null;

  async function handleMerge(sourceHostId: string, label: string) {
    try {
      await mergeHosts({ targetHostId: hostId, sourceHostId });
      setConfirmAction(undefined);
      toast.success(`Merged ${label} into this host.`);
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to merge hosts."));
    }
  }

  async function handleDismiss(otherId: string) {
    try {
      await dismissDuplicate({ hostId, otherId });
      setConfirmAction(undefined);
      toast.success("Marked as separate hosts.");
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to dismiss duplicate."));
    }
  }

  return (
    <section
      className="mt-5 space-y-2 text-xs"
      aria-label="Possible duplicates"
    >
      <h3 className="font-medium text-text-primary flex items-center gap-1.5">
        <GitMerge className="h-3.5 w-3.5 text-text-muted" aria-hidden="true" />
        Possible Duplicates ({duplicates.length})
      </h3>
      <p className="text-text-muted">
        Other hosts sharing a MAC address, mDNS or reverse-DNS name, SSH host
        key, or TLS certificate. A host seen during the same period as this
        one is listed only when both have the same MAC address. Merging moves
        history, ports, and tags into this host and removes the duplicate.
      </p>
      <ul className="space-y-2">
        {duplicates.map((match) => {
          const otherId = match.host_id ?? "";
          const label =
            match.custom_name || match.hostname || match.ip_address || otherId;
          const confirmingMerge =
            confirmAction?.id === otherId && confirmAction.kind === "merge";
          const confirmingDismiss =
            confirmAction?.id === otherId && confirmAction.kind === "dismiss";
          const confirming = confirmingMerge || confirmingDismiss;
          return (
            <li
              key={otherId}
              className="space-y-2 rounded border border-border p-2.5"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0">
                  <Link
                    to="/hosts"
                    search={{ hostId: otherId }}
                    className="font-mono text-accent hover:underline shrink-0"
                  >
                    {match.ip_address}
                  </Link>
                  {(match.custom_name || match.hostname) && (
                    <span className="text-text-secondary truncate">
                      {match.custom_name || match.hostname}
                    </span>
                  )}
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  {match.ip_vacated && (
                    <span className="rounded-full bg-warning/10 text-warning border border-warning/20 px-1.5 py-0.25 text-[10px]">
                      IP vacated
                    </span>
                  )}
                  <StatusBadge status={match.status ?? "unknown"} />
                </div>
              </div>
              <div className="flex flex-wrap gap-1">
                {(match.signals ?? []).map((sig) => {
                  const vals = sig.values ?? [];
                  const kindLabel = SIGNAL_LABEL[sig.kind ?? ""] ?? sig.kind;
                  const extra = vals.length > 1 ? ` +${vals.length - 1}` : "";
                  const allVals = vals.join(", ");
                  return (
                    <span
                      key={sig.kind}
                      title={allVals}
                      aria-label={
                        allVals ? `${kindLabel}: ${allVals}` : kindLabel
                      }
                      className="rounded bg-surface-raised border border-border/60 px-1.5 py-0.5 text-[11px] text-text-secondary"
                    >
                      {kindLabel}
                      {vals[0] ? `: ${vals[0]}${extra}` : ""}
                    </span>
                  );
                })}
              </div>
              {match.last_seen && (
                <p className="text-[11px] text-text-muted">
                  Last seen {formatRelativeTime(match.last_seen)}
                </p>
              )}
              {canWrite && otherId && !confirming && (
                <div className="flex flex-wrap gap-2 pt-1">
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={isMerging || isDismissing}
                    onClick={() =>
                      setConfirmAction({ id: otherId, kind: "merge" })
                    }
                  >
                    Merge into this host
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={isMerging || isDismissing}
                    onClick={() =>
                      setConfirmAction({ id: otherId, kind: "dismiss" })
                    }
                  >
                    Not the same
                  </Button>
                </div>
              )}
              {canWrite && confirmingMerge && (
                <div className="space-y-1.5 border-t border-border/60 pt-2">
                  <p className="text-text-secondary">
                    Merge <span className="font-mono">{match.ip_address}</span>{" "}
                    into this host and delete the duplicate record?
                  </p>
                  <div className="flex gap-2">
                    <Button
                      variant="danger"
                      size="sm"
                      loading={isMerging}
                      onClick={() => void handleMerge(otherId, label)}
                    >
                      Confirm merge
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={isMerging}
                      onClick={() => setConfirmAction(undefined)}
                    >
                      Cancel
                    </Button>
                  </div>
                </div>
              )}
              {canWrite && confirmingDismiss && (
                <div className="space-y-1.5 border-t border-border/60 pt-2">
                  <p className="text-text-secondary">
                    Hide <span className="font-mono">{match.ip_address}</span>{" "}
                    as a possible duplicate of this host?
                  </p>
                  <div className="flex gap-2">
                    <Button
                      variant="secondary"
                      size="sm"
                      loading={isDismissing}
                      onClick={() => void handleDismiss(otherId)}
                    >
                      Confirm separate
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={isDismissing}
                      onClick={() => setConfirmAction(undefined)}
                    >
                      Cancel
                    </Button>
                  </div>
                </div>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
