import { useState } from "react";
import { DecisionPreview } from "./decision-preview";
import { Skeleton } from "../../components/skeleton";
import { AlertTriangle } from "lucide-react";
import { useNavigate } from "@tanstack/react-router";
import {
  useHostMACConflicts,
  useResolveHostMACConflict,
} from "../../api/hooks/use-host-dhcp-identity";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { getErrorMessage } from "../../api/errors";
import { useCan } from "../../lib/permissions";
import { formatRelativeTime } from "../../lib/utils";

export function MACConflictsSection({
  hostId,
  ipAddress,
  storedMac,
  supportEnded,
}: {
  hostId: string;
  ipAddress?: string;
  storedMac?: string;
  supportEnded?: boolean;
}) {
  const { data: conflicts = [], isLoading, isError, refetch } = useHostMACConflicts(hostId);
  const [open, setOpen] = useState(false);
  const [review, setReview] = useState<{ mac: string; action: "same_host" | "new_host" }>();
  const { mutateAsync: resolveConflict, isPending } =
    useResolveHostMACConflict();
  const { toast } = useToast();
  const navigate = useNavigate({ from: "/hosts" });
  const canResolve = useCan(
    "POST",
    `/hosts/${hostId}/mac-conflicts/x/resolve`,
  );

  const support = supportEnded && <span className="text-xs text-warning">Support ended</span>;
  if (isLoading) return support || <Skeleton className="h-3 w-24" />;
  if (isError) return (
    <div role="alert" className="flex items-center gap-2 text-xs text-danger">
      {support} Could not load MAC conflicts.
      <Button variant="secondary" size="sm" onClick={() => void refetch()}>Retry</Button>
    </div>
  );
  if (conflicts.length === 0) return support || null;

  async function handleResolve(
    mac: string,
    action: "same_host" | "new_host",
  ) {
    try {
      const res = await resolveConflict({ hostId, mac, action });
      setReview(undefined);
      if (action === "same_host") {
        toast.success(`Updated host MAC to ${mac}.`);
      } else {
        toast.success(`Created new host at ${ipAddress ?? "this IP"}.`);
        if (res?.new_host_id) {
          void navigate({
            to: "/hosts",
            search: (prev) => ({ ...prev, hostId: res.new_host_id }),
          });
        }
      }
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to resolve MAC conflict."));
    }
  }

  return (
    <section
      aria-label="MAC conflicts"
      className="pb-2 text-xs"
    >
      <div className="flex flex-wrap items-center gap-2 text-warning">
        <button type="button" className="flex items-center gap-1.5 font-medium hover:underline"
          aria-expanded={open} onClick={() => setOpen(!open)}>
          <AlertTriangle className="size-3.5" aria-hidden />
          Review MAC conflict{conflicts.length > 1 && "s"}
        </button>
        {support}
      </div>
      <div hidden={!open} className="space-y-2 pt-2">
        <p className="text-text-secondary">
          Discovery saw an unrecognized MAC at this address
          {storedMac ? (
            <>
              {" "}
              (stored MAC: <span className="font-mono">{storedMac}</span>)
            </>
          ) : null}
          . This host&apos;s metadata and last-seen time are held unchanged until
          discovery sees a MAC address known for this host here again, which ends
          the conflict, or until you resolve it. Port scans leave it unchanged too,
          unless a MAC address known for this host answers them. To resolve it,
          choose whether this is the same machine or a new device that took over
          this DHCP lease.
        </p>
        <ul className="space-y-2">
          {conflicts.map((conflict) => {
            const mac = conflict.reported_mac ?? "";
            return (
              <li
                key={mac}
                className="space-y-2 rounded border border-border/60 bg-surface p-2.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="min-w-0">
                    <span className="font-mono font-medium text-text-primary">
                      {mac}
                    </span>
                    {conflict.vendor && (
                      <span className="ml-2 text-text-muted">
                        {conflict.vendor}
                      </span>
                    )}
                  </div>
                  {conflict.last_seen && (
                    <span className="text-[11px] text-text-muted whitespace-nowrap">
                      {formatRelativeTime(conflict.last_seen)}
                    </span>
                  )}
                </div>
                {canResolve && review && review.mac === mac ? (
                  <DecisionPreview
                    hostId={hostId}
                    decision={review}
                    saving={isPending}
                    onConfirm={() => void handleResolve(mac, review.action)}
                    onCancel={() => setReview(undefined)}
                  />
                ) : canResolve && mac && (
                  <div className="flex flex-wrap gap-2">
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={isPending}
                      onClick={() => setReview({ mac, action: "same_host" })}
                    >
                      Same host (update MAC)
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      disabled={isPending}
                      onClick={() => setReview({ mac, action: "new_host" })}
                    >
                      New host took this IP
                    </Button>
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      </div>
    </section>
  );
}
