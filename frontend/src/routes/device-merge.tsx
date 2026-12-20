import { useRef, useState, type ReactNode } from "react";
import { GitMerge, X } from "lucide-react";
import type { components } from "../api/types";
import { useDeviceMergePreview, useMergeDevices } from "../api/hooks/use-devices";
import { getErrorMessage, isConflict } from "../api/errors";
import { Button } from "../components/button";
import { useToast } from "../components/toast-provider";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { controlStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";
import { TargetPicker } from "./device-address-correction";

type DeviceSummary = components["schemas"]["db.DeviceSummary"];
type Preview = components["schemas"]["db.DeviceMergePreview"];
type MergeAddress = components["schemas"]["db.DeviceMergeAddress"];
type Settings = components["schemas"]["db.DeviceSettings"];

const MAX_MERGE_REASON = 500;
const field = cn(controlStyles.field, "mt-1 w-full");

const CONFLICT_LABEL: Record<string, string> = {
  notes: "Notes",
  manual_device_type: "Device type",
  manual_os: "Operating system",
};

/** Opens the merge review for a device the session may merge. */
export function MergeDeviceButton({ onReview }: { onReview: () => void }) {
  return (
    <button
      type="button"
      aria-label="Merge device"
      title="Merge device"
      onClick={onReview}
      className="p-1.5 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
    >
      <GitMerge className="h-3.5 w-3.5" />
    </button>
  );
}

function DeviceRef({ name, id }: { name?: string; id?: string }) {
  return (
    <>
      <bdi className="text-text-primary">{name || "Unnamed device"}</bdi>
      <span className="block break-all font-mono text-[10px] text-text-muted">{id}</span>
    </>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="space-y-1">
      <h3 className="font-medium text-text-primary">{title}</h3>
      {children}
    </section>
  );
}

function AddressList({ label, rows, empty }: { label: string; rows: MergeAddress[]; empty: string }) {
  if (rows.length === 0) return <p className="text-text-muted">{empty}</p>;
  return (
    <ul aria-label={label} className="space-y-0.5">
      {rows.map((a) => (
        <li key={a.host_id ?? a.ip_address} className="flex flex-wrap gap-x-2">
          <span className="font-mono text-text-primary">{a.stored_ip || a.ip_address}</span>
          {a.mac_address && <span className="font-mono text-text-muted">{a.mac_address}</span>}
          {a.stored_ip && <span className="text-danger">prefix needs review</span>}
          {!a.stored_ip && !a.assignment_id && <span className="text-danger">no open assignment</span>}
        </li>
      ))}
    </ul>
  );
}

function settingsRows(s: Settings | undefined): [string, string][] {
  if (!s) return [];
  const os = [s.manual_os_family, s.manual_os_name, s.manual_os_version].filter(Boolean).join(" · ");
  const rows: [string, string | undefined][] = [
    ["Type", s.manual_device_type],
    ["Type reason", s.manual_device_type_reason],
    ["OS", os],
    ["OS reason", s.manual_os_reason],
    ["Tags", s.tags?.join(", ")],
    ["Notes", s.notes],
  ];
  return rows.filter((r): r is [string, string] => !!r[1]);
}

/** Why the server would refuse this preview, before asking for a reason. */
function blockers(p: Preview): string[] {
  const out: string[] = [];
  if (p.conflicts?.includes("tags")) {
    out.push("Reduce the combined set to 100 distinct tags or fewer, then review again.");
  }
  const conflicts = (p.conflicts ?? []).filter((key) => key !== "tags");
  if (conflicts.length > 0) {
    out.push(
      `Both devices set ${conflicts.map((c) => CONFLICT_LABEL[c] ?? c).join(", ")} differently. ` +
        "Edit one device so they agree, then review again.",
    );
  }
  const addresses = p.addresses ?? [];
  if (addresses.some((a) => a.stored_ip)) {
    out.push("A moving address is a prefix. Review it on the address reviews page first.");
  }
  if (addresses.some((a) => !a.stored_ip && !a.assignment_id)) {
    out.push("A moving address has no open assignment. Review again later.");
  }
  if (!p.evidence_version) out.push("The preview has no evidence version. Review again.");
  return out;
}

function PreviewDetails({
  p,
  sourceName,
  targetName,
}: {
  p: Preview;
  sourceName: string;
  targetName: string;
}) {
  const macs = p.macs ?? [];
  const names = p.names ?? [];
  const shared = p.shared_macs ?? [];
  const pending = p.pending_mac_comparisons ?? 0;
  const result = settingsRows(p.result);
  return (
    <div className="space-y-3">
      <Section title="Addresses moving">
        <AddressList label="Addresses moving" rows={p.addresses ?? []} empty="No current addresses move." />
      </Section>
      <Section title="Addresses already on the target">
        <AddressList
          label="Addresses already on the target"
          rows={p.target_addresses ?? []}
          empty="The target has no current addresses."
        />
      </Section>
      <Section title="Known MACs and names moving">
        {macs.length === 0 && names.length === 0 ? (
          <p className="text-text-muted">None.</p>
        ) : (
          <ul className="flex flex-wrap gap-1">
            {macs.map((m) => (
              <li key={m} className="rounded bg-surface-raised px-1.5 py-0.5 font-mono">
                {m}
              </li>
            ))}
            {names.map((n) => (
              <li key={`${n.source}:${n.name}`} className="rounded bg-surface-raised px-1.5 py-0.5">
                <bdi>{n.name}</bdi> <span className="text-text-muted">({n.source})</span>
              </li>
            ))}
          </ul>
        )}
      </Section>
      <Section title="Target settings after the merge">
        {result.length === 0 ? (
          <p className="text-text-muted">No manual settings.</p>
        ) : (
          <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 [overflow-wrap:anywhere]">
            {result.map(([k, v]) => (
              <div key={k} className="contents">
                <dt className="text-text-muted">{k}</dt>
                <dd className="whitespace-pre-wrap text-text-primary">{v}</dd>
              </div>
            ))}
          </dl>
        )}
      </Section>
      {(shared.length > 0 || pending > 0) && (
        <div
          role="note"
          aria-label="Merge warnings"
          className="space-y-1 rounded border border-warning/40 p-2"
        >
          {shared.length > 0 && (
            <p>
              Shared MAC{shared.length === 1 ? "" : "s"}{" "}
              <span className="font-mono">{shared.join(", ")}</span> answered for several addresses, so{" "}
              {shared.length === 1 ? "it" : "they"} may not identify one device.
            </p>
          )}
          {pending > 0 && (
            <p>
              {pending} pending MAC comparison{pending === 1 ? "" : "s"} on moving addresses will need a fresh
              review after the merge.
            </p>
          )}
        </div>
      )}
      <Section title="History">
        <ul className="list-disc space-y-0.5 pl-4">
          <li>
            <bdi>{sourceName}</bdi> is retired into <bdi>{targetName}</bdi>, which keeps its ID and name.
          </li>
          <li>
            Past observations, services, retired addresses and dismissed suggestions stay recorded under{" "}
            <bdi>{sourceName}</bdi>, which stays readable and links to <bdi>{targetName}</bdi>.
          </li>
          <li>The merge cannot be undone here. The reason is recorded in the decision audit.</li>
        </ul>
      </Section>
    </div>
  );
}

/** Reviews and confirms one source-target pair. Remount it to change the pair. */
function MergeReview({
  source,
  target,
  onDone,
  onBusy,
}: {
  source: { id: string; name: string };
  target: { id: string; name: string };
  onDone: () => void;
  onBusy: (busy: boolean) => void;
}) {
  const { toast } = useToast();
  const preview = useDeviceMergePreview(source.id, target.id);
  const { mutateAsync, isPending } = useMergeDevices();
  const submitting = useRef(false);
  const [reason, setReason] = useState("");
  // The evidence version the operator confirmed; a different live one voids it.
  const [confirmed, setConfirmed] = useState<string>();
  const [error, setError] = useState<string>();

  const p = preview.data;
  const sourceName = p?.source?.name ?? source.name;
  const targetName = p?.target?.name ?? target.name;
  const version = p?.evidence_version;
  const refreshing = preview.isFetching && !isPending;
  const stale = confirmed !== undefined && confirmed !== version;
  const blocked = p ? blockers(p) : [];
  if (p && (p.source?.id !== source.id || p.target?.id !== target.id)) {
    blocked.push("The preview does not match the selected devices. Choose the devices again.");
  }
  const ready =
    !!p && blocked.length === 0 && !refreshing && !stale && confirmed === version && reason.trim() !== "";

  async function merge() {
    if (!ready || !confirmed || submitting.current) return;
    submitting.current = true;
    onBusy(true);
    setError(undefined);
    try {
      await mutateAsync({
        sourceId: source.id,
        targetId: target.id,
        evidenceVersion: confirmed,
        reason: reason.trim(),
      });
    } catch (err) {
      submitting.current = false;
      onBusy(false);
      setConfirmed(undefined);
      setError(
        isConflict(err)
          ? `${getErrorMessage(err)}. The devices changed or the merge is refused; review the refreshed preview.`
          : getErrorMessage(err, "Failed to merge the devices."),
      );
      void preview.refetch();
      return;
    }
    onBusy(false);
    toast.success(`${sourceName} merged into ${targetName}.`);
    onDone();
  }

  if (preview.isLoading) return <p className="text-text-muted">Loading merge preview…</p>;
  if (preview.isError || !p) {
    return (
      <p role="alert" className="text-danger">
        {getErrorMessage(preview.error, "Could not load the merge preview.")}{" "}
        <button type="button" className="text-accent hover:underline" onClick={() => void preview.refetch()}>
          Retry
        </button>
      </p>
    );
  }

  return (
    <div className="space-y-3">
      <dl
        aria-label="Merge direction"
        className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 border-t border-border pt-3"
      >
        <dt className="text-text-muted">Retired</dt>
        <dd>
          <DeviceRef name={sourceName} id={source.id} />
        </dd>
        <dt className="text-text-muted">Kept</dt>
        <dd>
          <DeviceRef name={targetName} id={target.id} />
        </dd>
      </dl>
      <PreviewDetails p={p} sourceName={sourceName} targetName={targetName} />
      {blocked.length > 0 && (
        <div role="alert" aria-label="Merge blocked" className="space-y-1 text-danger">
          {blocked.map((b) => (
            <p key={b}>{b}</p>
          ))}
        </div>
      )}
      {stale && (
        <p role="alert" className="text-danger">
          The devices changed since you confirmed. Review the updated preview and confirm again.
        </p>
      )}
      <label className="block">
        Reason
        <textarea
          className={cn(field, "h-16 py-1.5")}
          required
          maxLength={MAX_MERGE_REASON}
          value={reason}
          disabled={isPending}
          onChange={(e) => setReason(e.target.value)}
        />
        <span className="text-text-muted">
          {reason.length}/{MAX_MERGE_REASON}
        </span>
      </label>
      <label className="flex items-start gap-2">
        <input
          type="checkbox"
          className="mt-0.5"
          checked={!stale && confirmed !== undefined}
          disabled={blocked.length > 0 || refreshing || isPending}
          onChange={(e) => setConfirmed(e.target.checked ? version : undefined)}
        />
        <span>
          I reviewed this preview. Retire <bdi>{sourceName}</bdi> into <bdi>{targetName}</bdi>.
        </span>
      </label>
      {error && (
        <p role="alert" className="text-danger">
          {error}
        </p>
      )}
      <div className="flex justify-end border-t border-border pt-3">
        <Button type="button" variant="danger" onClick={() => void merge()} disabled={!ready || isPending}>
          {isPending ? "Merging…" : "Merge devices"}
        </Button>
      </div>
    </div>
  );
}

export function DeviceMergeDialog({
  deviceId,
  deviceName,
  onClose,
}: {
  deviceId: string;
  deviceName: string;
  onClose: () => void;
}) {
  const [retireThis, setRetireThis] = useState(true);
  const [other, setOther] = useState<DeviceSummary>();
  const [busy, setBusy] = useState(false);
  const dismiss = () => {
    if (!busy) onClose();
  };
  const dialogProps = useDialogDismiss(dismiss);

  const current = { id: deviceId, name: deviceName };
  const picked = other?.id ? { id: other.id, name: other.name ?? "" } : undefined;
  const source = retireThis ? current : picked;
  const target = retireThis ? picked : current;

  function setDirection(retire: boolean) {
    setOther(undefined);
    setRetireThis(retire);
  }

  return (
    <>
      <div className="fixed inset-0 z-40 bg-black/50" onClick={dismiss} aria-hidden="true" />
      <div
        role="dialog"
        {...dialogProps}
        aria-modal="true"
        aria-label="Merge devices"
        className="fixed inset-0 z-50 m-auto h-fit max-h-[90dvh] w-[calc(100%-2rem)] max-w-xl overflow-auto rounded-lg border border-border bg-surface text-xs text-text-secondary shadow-xl"
      >
        <div className="flex items-center justify-between border-b border-border px-5 py-3">
          <h2 className="text-sm font-semibold text-text-primary">Merge devices</h2>
          <Button type="button" variant="ghost" onClick={dismiss} disabled={busy} aria-label="Close merge">
            <X className="size-4" />
          </Button>
        </div>
        <div className="space-y-3 p-5">
          <fieldset disabled={busy} className="min-w-0 space-y-3">
            <legend className="sr-only">Direction</legend>
            <div role="radiogroup" aria-label="Direction" className="flex flex-wrap gap-4">
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="merge-direction"
                  checked={retireThis}
                  onChange={() => setDirection(true)}
                />
                Merge this device into another
              </label>
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="merge-direction"
                  checked={!retireThis}
                  onChange={() => setDirection(false)}
                />
                Merge another device into this one
              </label>
            </div>
            <TargetPicker
              sourceId={deviceId}
              target={other}
              onSelect={setOther}
              label={retireThis ? "Device to keep" : "Device to retire"}
            />
          </fieldset>
          {source && target && (
            <MergeReview
              key={`${source.id}:${target.id}`}
              source={source}
              target={target}
              onBusy={setBusy}
              onDone={onClose}
            />
          )}
        </div>
      </div>
    </>
  );
}
