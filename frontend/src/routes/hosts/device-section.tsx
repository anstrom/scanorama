import { Link } from "@tanstack/react-router";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useDetachHost } from "../../api/hooks/use-devices";
import { useCan } from "../../lib/permissions";
import type { HostWithDetails } from "./types";

// ──────────────────────────────────────────────
// Device card section
// ──────────────────────────────────────────────

export function DeviceSection({ h }: { h: HostWithDetails }) {
  const { toast } = useToast();
  const { mutateAsync: detachHost, isPending: isDetaching } = useDetachHost();
  const canDetach = useCan("DELETE", `/devices/${h.device_id ?? "x"}/hosts/${h.id ?? "x"}`);

  if (!h.device_id) {
    return (
      <section data-testid="device-section">
        <h3 className="text-xs font-medium text-text-primary mb-3">Device</h3>
        <p className="text-xs text-text-muted">No device assigned.</p>
      </section>
    );
  }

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
      <div className="bg-surface rounded border border-border p-3 text-xs flex items-center justify-between gap-2">
        <Link
          to="/devices/$id"
          params={{ id: h.device_id! }}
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
    </section>
  );
}
