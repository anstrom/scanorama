import { getErrorMessage } from "../../api/errors";
import { useUpdateHost } from "../../api/hooks/use-hosts";
import { Skeleton } from "../../components";
import { useToast } from "../../components/toast-provider";
import { EVIDENCE_LABELS } from "../../lib/device-types";
import { controlStyles } from "../../lib/table-styles";
import type { HostResponse } from "./types";

const choices = ["automatic", "physical", "virtual", "unknown"] as const;

export function HardwareSection({ host, loading, canEdit }: {
  host: HostResponse;
  loading: boolean;
  canEdit: boolean;
}) {
  const { mutateAsync, isPending } = useUpdateHost();
  const { toast } = useToast();
  const manual = host.hardware_source === "manual";
  const evidence = host.hardware_evidence ?? [];

  async function setHardware(value: string) {
    const hardware = choices.find(choice => choice === value);
    if (!host.id || !hardware) return;
    try {
      await mutateAsync({ hostId: host.id, body: { hardware } });
      toast.success(hardware === "automatic" ? "Automatic hardware detection restored." : "Hardware updated.");
    } catch (err) {
      toast.error(`Failed to update hardware: ${getErrorMessage(err)}`);
    }
  }

  function explanation() {
    if (manual) return "Manual";
    if (host.hardware_confidence) return `Inferred · ${host.hardware_confidence}/100`;
    if (evidence.length > 1) return "Conflicting evidence";
    if (evidence.length === 1) return "Virtual interface only";
    if (host.ip_vacated) return "Vacated address";
    if (host.is_vip) return "Floating address";
    return "Insufficient evidence";
  }

  return (
    <section aria-label="Hardware form">
      <h3 className="text-xs font-medium text-text-primary mb-3">Hardware form</h3>
      {loading ? <Skeleton className="h-6 w-40" /> : (
        <div className="flex flex-wrap items-center gap-2 text-xs text-text-secondary">
          <span className="capitalize text-text-primary">{host.hardware ?? "unknown"}</span>
          <span>{explanation()}</span>
          {canEdit && (
            <select
              aria-label="Hardware classification"
              className={controlStyles.field}
              disabled={isPending}
              value={manual ? (host.hardware ?? "unknown") : "automatic"}
              onChange={(event) => void setHardware(event.target.value)}
            >
              {choices.map(choice => (
                <option key={choice} value={choice}>{choice[0].toUpperCase() + choice.slice(1)}</option>
              ))}
            </select>
          )}
          {evidence.length > 0 && (
            <p className="w-full break-all text-text-muted">
              {evidence.map(e => `${e.source ? EVIDENCE_LABELS[e.source] : "signal"} · ${e.detail}`).join(" / ")}
            </p>
          )}
        </div>
      )}
    </section>
  );
}
