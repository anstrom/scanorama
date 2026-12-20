import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useDetachHost } from "../../api/hooks/use-devices";
import { useCan } from "../../lib/permissions";
import { DeviceDecisions } from "./device-decisions";
import { IdentifyHostDialog } from "./identify-host-dialog";
import { isIdentifiable } from "./identifiable";
import type { HostWithDetails } from "./types";

// ──────────────────────────────────────────────
// Device card section
// ──────────────────────────────────────────────

export function DeviceSection({ h }: { h: HostWithDetails }) {
  const { toast } = useToast();
  const { mutateAsync: detachHost, isPending: isDetaching } = useDetachHost();
  const canDetach = useCan("DELETE", `/devices/${h.device_id ?? "x"}/hosts/${h.id ?? "x"}`);
  // useCan is false in the panel's read-only scope: history or detail not loaded.
  const mayIdentify = useCan("POST", `/hosts/${h.id ?? "x"}/identify`);
  const canIdentify = mayIdentify && isIdentifiable(h);
  // The host as it was when the review opened.
  const [reviewing, setReviewing] = useState<HostWithDetails>();

  async function handleDetach() {
    try {
      await detachHost({ deviceId: h.device_id!, hostId: h.id ?? "" });
      toast.success("Host detached from device.");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to detach host.");
    }
  }

  return (
    <section data-testid="device-section">
      <h3 className="text-xs font-medium text-text-primary mb-3">Device</h3>
      {!h.device_id ? (
        <div className="space-y-2 text-xs">
          <p className="text-text-muted">No device assigned.</p>
          {canIdentify && (
            <>
              <p className="text-text-secondary">
                Create a device for this address or link it to an existing one. Only this IP address is
                linked. MAC ownership stays as it is.
              </p>
              <Button variant="secondary" size="sm" onClick={() => setReviewing(h)}>
                Identify device
              </Button>
            </>
          )}
        </div>
      ) : (
        <div className="bg-surface rounded border border-border p-3 text-xs flex items-center justify-between gap-2">
          <Link
            to="/devices/$id"
            params={{ id: h.device_id }}
            className="font-medium text-accent hover:underline truncate"
          >
            {h.device_name ?? h.device_id}
          </Link>
          {canDetach && (
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void handleDetach()}
              loading={isDetaching}
            >
              Detach
            </Button>
          )}
        </div>
      )}
      {h.id && <DeviceDecisions key={h.id} hostId={h.id} />}
      {reviewing && mayIdentify && (
        <IdentifyHostDialog host={reviewing} live={h} onClose={() => setReviewing(undefined)} />
      )}
    </section>
  );
}
