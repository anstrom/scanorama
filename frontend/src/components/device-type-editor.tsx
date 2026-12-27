import { useState } from "react";
import { Pencil, RefreshCw } from "lucide-react";
import { useReclassifyDeviceType, useSetDeviceType } from "../api/hooks/use-hosts";
import type { components } from "../api/types";
import { getErrorMessage } from "../api/errors";
import { cn, overLimit } from "../lib/utils";
import { useCan } from "../lib/permissions";
import { controlStyles } from "../lib/table-styles";
import {
  DEVICE_TYPES,
  DEVICE_TYPE_META,
  deviceTypeProvenance,
  isDeviceType,
  toDeviceType,
} from "../lib/device-types";
import { Button } from "./button";
import { ConfirmControl } from "./confirm-control";
import { DeviceTypeBadge } from "./device-type-badge";
import { MAX_OVERRIDE_REASON, ManualReason, ReasonField } from "./override-reason";
import { useToast } from "./toast-provider";

/** Select value meaning "no manual override; let the classifier decide". */
const AUTOMATIC = "";

/** One signal behind an inferred device type, as the API returns it. */
type DeviceTypeEvidence = components["schemas"]["handlers.DeviceTypeEvidenceResponse"];
type EvidenceSource = NonNullable<DeviceTypeEvidence["source"]>;

/** How each evidence source reads in the panel ("from OS guess: ..."). */
const EVIDENCE_LABELS: Record<EvidenceSource, string> = {
  os_guess: "OS guess",
  os_manual: "OS set or confirmed",
  vendor: "MAC vendor",
  mac_prefix: "MAC prefix",
  hostname: "hostname",
  port: "open port",
  port_category: "port category",
  closed_port: "closed port",
  mdns: "mDNS service",
  mdns_model: "mDNS model",
  banner: "banner",
  snmp_sysdescr: "SNMP description",
  snmp_sysobjectid: "SNMP object ID",
  http_title: "web page title",
  openwrt: "OpenWrt",
};

interface DeviceTypeEditorProps {
  hostId: string;
  type?: string | null;
  source?: string | null;
  confidence?: number | null;
  /** Signals behind an inferred or confirmed type, most points first. */
  evidence?: DeviceTypeEvidence[] | null;
  /** Why a manual type was set. */
  reason?: string | null;
  /**
   * The props may miss the stored reason, so offer no changes: saving would
   * remove it.
   */
  readOnly?: boolean;
}

/**
 * Shows a host's device type and lets the user override it. Choosing
 * "Automatic" clears a manual override so the classifier takes over again.
 * Choosing a type opens a draft with an optional reason, saved on "Save".
 * "Confirm" keeps the inferred type; clearing the "Confirmed" tick hands it back.
 */
export function DeviceTypeEditor({
  hostId,
  type,
  source,
  confidence,
  evidence,
  reason,
  readOnly,
}: DeviceTypeEditorProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useSetDeviceType();
  const { mutateAsync: reclassify, isPending: isReclassifying } = useReclassifyDeviceType();
  const canSet = useCan("PUT", `/hosts/${hostId}/device-type`) && !readOnly;
  const canReclassify = useCan("POST", `/hosts/${hostId}/device-type/reclassify`);
  const manual = source === "manual";
  const current = manual ? toDeviceType(type) : AUTOMATIC;
  const shown = toDeviceType(type);
  const confirmed = source === "confirmed";
  const canConfirm = canSet && source === "inferred" && shown !== "unknown";
  const savedReason = manual ? (reason ?? "") : "";
  const [draft, setDraft] = useState<{
    type: string;
    reason: string;
    focusReason: boolean;
  } | null>(null);
  const editing = canSet ? draft : null;
  const tooLong = editing != null && overLimit(editing.reason, MAX_OVERRIDE_REASON);
  const draftChanged =
    editing != null &&
    (editing.type !== current || editing.reason.trim() !== savedReason.trim());

  async function handleConfirm() {
    try {
      await mutateAsync({ hostId, deviceType: shown, confirm: true });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to confirm the device type."));
      return;
    }
    toast.success(`Device type confirmed as ${DEVICE_TYPE_META[shown].label}.`);
  }

  async function handleChange(value: string) {
    if (value === current) {
      setDraft(null);
    } else if (value === AUTOMATIC) {
      await save(value);
    } else {
      // The stored reason stays in the field, so it is only dropped on purpose.
      setDraft({ type: value, reason: editing?.reason ?? savedReason, focusReason: false });
    }
  }

  async function save(value: string, why = "") {
    const deviceType = isDeviceType(value) ? value : null;
    const trimmed = why.trim();
    try {
      await mutateAsync({ hostId, deviceType, ...(trimmed && { reason: trimmed }) });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to update device type."));
      return;
    }
    setDraft(null);
    toast.success(
      deviceType
        ? `Device type set to ${DEVICE_TYPE_META[deviceType].label}.`
        : "Device type is detected automatically again.",
    );
  }

  async function handleReclassify() {
    let label: string;
    try {
      const host = await reclassify(hostId);
      label = DEVICE_TYPE_META[toDeviceType(host?.device_type)].label;
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to reclassify the device type."));
      return;
    }
    toast.success(`Reclassified: ${label}.`);
  }

  return (
    <div
      className="space-y-1.5"
      // On the wrapper: the type select is part of the draft but not of the form.
      data-unsaved-draft={draftChanged || undefined}
      onKeyDown={(e) => {
        if (editing && e.key === "Escape") {
          e.stopPropagation(); // keep the host panel open
          setDraft(null);
        }
      }}
    >
      <div className="flex items-center gap-2">
        <DeviceTypeBadge type={type} source={source} confidence={confidence} />
        {!editing && (confirmed || canConfirm) && (
          <ConfirmControl
            what="Device type"
            confirmed={confirmed}
            disabled={!canSet || isPending || isReclassifying}
            onConfirm={() => void handleConfirm()}
            onClear={() => void save(AUTOMATIC)}
          />
        )}
        {canSet && (
          <>
            <label className="sr-only" htmlFor={`device-type-${hostId}`}>
              Device type
            </label>
            <select
              id={`device-type-${hostId}`}
              value={editing?.type ?? current}
              disabled={isPending}
              onChange={(e) => void handleChange(e.target.value)}
              className={cn(controlStyles.field, "ml-auto disabled:opacity-50")}
            >
              <option value={AUTOMATIC}>Automatic</option>
              {DEVICE_TYPES.map((t) => (
                <option key={t} value={t}>
                  {DEVICE_TYPE_META[t].label}
                </option>
              ))}
            </select>
          </>
        )}
      </div>
      <div className="flex items-center gap-2 text-[11px] text-text-muted">
        <span>{deviceTypeProvenance(source, confidence)}</span>
        {!manual && !confirmed && canReclassify && (
          <button
            type="button"
            onClick={() => void handleReclassify()}
            disabled={isReclassifying}
            title="Run the classifier on this host's stored signals now"
            className="ml-auto inline-flex items-center gap-1 hover:text-accent disabled:opacity-50 transition-colors"
          >
            <RefreshCw className={cn("h-3 w-3", isReclassifying && "animate-spin")} aria-hidden="true" />
            Reclassify
          </button>
        )}
      </div>
      {savedReason && !editing && <ManualReason reason={savedReason} />}
      {manual && canSet && !editing && (
        <button
          type="button"
          onClick={() => setDraft({ type: current, reason: savedReason, focusReason: true })}
          className="inline-flex items-center gap-1 text-[11px] text-text-muted hover:text-accent transition-colors"
        >
          <Pencil className="h-3 w-3" aria-hidden="true" />
          {savedReason ? "Edit reason" : "Add reason"}
        </button>
      )}
      {editing && (
        <form
          className="space-y-2"
          aria-label="Set device type"
          onSubmit={(e) => {
            e.preventDefault();
            if (tooLong) return;
            void save(editing.type, editing.reason);
          }}
        >
          <ReasonField
            autoFocus={editing.focusReason}
            value={editing.reason}
            onChange={(value) => setDraft({ ...editing, reason: value })}
          />
          <div className="flex items-center gap-2 justify-end">
            <Button type="button" variant="ghost" className="text-xs h-7 px-2" onClick={() => setDraft(null)}>
              Cancel
            </Button>
            <Button type="submit" loading={isPending} disabled={tooLong} className="text-xs h-7 px-2">
              Save
            </Button>
          </div>
        </form>
      )}
      {!manual && evidence && evidence.length > 0 && (
        <ul aria-label="Device type evidence" className="space-y-0.5 text-[11px] text-text-muted">
          {evidence.map((e, i) => (
            <li key={`${e.source}-${e.detail}-${i}`} className="flex gap-2">
              <span className="min-w-0 break-words">
                from {e.source ? EVIDENCE_LABELS[e.source] : "signal"}: {e.detail}
              </span>
              {e.points != null && (
                <span className="ml-auto shrink-0 tabular-nums">+{e.points}</span>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
