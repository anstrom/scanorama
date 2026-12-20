import { useEffect, useRef, useState, type FormEvent } from "react";
import { X } from "lucide-react";
import type { components } from "../api/types";
import {
  useCorrectDeviceAddress,
  useDevices,
  type DeviceAddressCorrection,
} from "../api/hooks/use-devices";
import { getErrorMessage } from "../api/errors";
import { Button } from "../components/button";
import { useToast } from "../components/toast-provider";
import { useCan } from "../lib/permissions";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import { controlStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

type Assignment = components["schemas"]["db.DeviceAddressAssignment"];
type DeviceSummary = components["schemas"]["db.DeviceSummary"];

const MAX_CORRECTION_REASON = 500;
const MAX_DEVICE_NAME = 255;
const MAX_MATCHES = 10;

const field = cn(controlStyles.field, "mt-1 w-full");

/** Only an open assignment with a reviewed revision (zero included) can be corrected. */
function isCorrectable(a: Assignment): boolean {
  return (
    !a.ended_at &&
    !!a.id &&
    !!a.host_id &&
    typeof a.identity_revision === "number"
  );
}

/** The live row no longer matches what the operator is reviewing. */
function changedSince(reviewed: Assignment, live: Assignment | undefined) {
  return (
    !live ||
    !isCorrectable(live) ||
    live.identity_revision !== reviewed.identity_revision ||
    live.host_id !== reviewed.host_id ||
    live.ip_address !== reviewed.ip_address ||
    live.current_mac !== reviewed.current_mac
  );
}

/** Opens a review for a current assignment the session may correct. */
export function CorrectAddressButton({
  deviceId,
  assignment,
  onReview,
}: {
  deviceId: string;
  assignment: Assignment;
  onReview: (assignment: Assignment) => void;
}) {
  const allowed = useCan(
    "POST",
    `/devices/${deviceId}/hosts/${assignment.host_id ?? ""}/correct`,
  );
  if (!allowed || !isCorrectable(assignment)) return null;
  return (
    <button
      type="button"
      className="text-accent hover:underline"
      aria-label={`Correct ${assignment.ip_address ?? "address"}`}
      onClick={() => onReview(assignment)}
    >
      Correct
    </button>
  );
}

function matchesSearch(device: DeviceSummary, term: string) {
  if (!term) return true;
  return [device.name, device.id, ...(device.tags ?? [])].some((v) =>
    v?.toLowerCase().includes(term),
  );
}

/** Searchable choice of an existing device, excluding sourceId. */
export function TargetPicker({
  sourceId,
  target,
  onSelect,
  label = "Destination device",
}: {
  sourceId?: string;
  target?: DeviceSummary;
  onSelect: (device: DeviceSummary | undefined) => void;
  label?: string;
}) {
  const devices = useDevices();
  const [search, setSearch] = useState("");
  const term = search.trim().toLowerCase();
  // GET /devices returns the whole inventory, so the search spans every page.
  const matches = (devices.data ?? []).filter(
    (d) => d.id && d.id !== sourceId && matchesSearch(d, term),
  );
  const shown = matches.slice(0, MAX_MATCHES);
  const selected = shown.find((device) => device.id === target?.id);
  useEffect(() => {
    if (target && (!selected || selected.name !== target.name)) onSelect(undefined);
  }, [target, selected, onSelect]);
  return (
    <div className="space-y-1">
      <label>
        {label}
        <input
          type="search"
          className={field}
          placeholder="Search by name, tag or device ID"
          value={search}
          onChange={(e) => {
            setSearch(e.target.value);
            onSelect(undefined);
          }}
        />
      </label>
      {devices.isLoading ? (
        <p className="text-text-muted">Loading devices…</p>
      ) : devices.isError ? (
        <p role="alert" className="text-danger">
          Could not load devices.{" "}
          <button
            type="button"
            className="text-accent hover:underline"
            onClick={() => void devices.refetch()}
          >
            Retry
          </button>
        </p>
      ) : matches.length === 0 ? (
        <p className="text-text-muted">
          {sourceId ? "No other device matches." : "No device matches."}
        </p>
      ) : (
        <>
          <div
            role="radiogroup"
            aria-label={label}
            className="max-h-48 space-y-0.5 overflow-auto rounded border border-border p-1"
          >
            {shown.map((d) => (
              <label
                key={d.id}
                className="flex cursor-pointer items-center gap-2 rounded px-2 py-1 hover:bg-surface-raised"
              >
                <input
                  type="radio"
                  name="target-device"
                  checked={target?.id === d.id}
                  onChange={() => onSelect(d)}
                />
                <bdi className="text-text-primary">{d.name}</bdi>
                <span className="block break-all font-mono text-xs text-text-muted">
                  {d.id}
                </span>
                <span className="text-text-muted">
                  {d.host_count ?? 0} address
                  {d.host_count === 1 ? "" : "es"}
                </span>
              </label>
            ))}
          </div>
          {matches.length > shown.length && (
            <p className="text-text-muted">
              Showing {shown.length} of {matches.length} matches. Refine the
              search to see more.
            </p>
          )}
        </>
      )}
    </div>
  );
}

function Implications({
  ip,
  source,
  destination,
  split,
}: {
  ip: string;
  source: string;
  destination: string;
  split: boolean;
}) {
  return (
    <ul className="list-disc space-y-1 pl-4">
      <li>
        <span className="font-mono">{ip}</span> leaves <bdi>{source}</bdi> now.
        Its earlier assignment, observations and service history stay with{" "}
        <bdi>{source}</bdi>.
      </li>
      <li>
        {split ? (
          <>
            A new device named <bdi>{destination}</bdi> is created. It holds
            only this address and inherits no notes, tags or classification.
          </>
        ) : (
          <>
            <bdi>{destination}</bdi> takes over the address and keeps its own
            name, notes, tags and classification.
          </>
        )}
      </li>
      <li>The reason is recorded in the device decision audit.</li>
    </ul>
  );
}

export function AddressCorrectionDialog({
  deviceId,
  deviceName,
  assignment,
  live,
  onClose,
}: {
  deviceId: string;
  deviceName: string;
  /** The row as it was when the review opened; the request binds to it. */
  assignment: Assignment;
  /** The same row in the latest data, to close a review that went stale. */
  live: Assignment | undefined;
  onClose: () => void;
}) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useCorrectDeviceAddress();
  const submitting = useRef(false);
  const [mode, setMode] = useState<"move" | "split">("move");
  const [target, setTarget] = useState<DeviceSummary>();
  const [name, setName] = useState("");
  const [reason, setReason] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [error, setError] = useState<string>();
  const dismiss = () => {
    if (!submitting.current) onClose();
  };
  const dialogProps = useDialogDismiss(dismiss);

  const ip = assignment.ip_address ?? "";
  const mac = assignment.current_mac;
  const split = mode === "split";
  const destination = split ? name.trim() : (target?.name ?? "");
  const ready =
    reason.trim() !== "" && (split ? name.trim() !== "" : !!target?.id);

  const stale = changedSince(assignment, live);
  useEffect(() => {
    if (!stale || submitting.current || isPending) return;
    toast.error(
      `The assignment for ${ip} changed. Review closed; open it again to see the current state.`,
    );
    onClose();
    // Close once when the row changes, not when callbacks are recreated.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stale, isPending]);

  function review(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (ready) setConfirming(true);
  }

  async function confirm() {
    const { id: assignmentId, host_id: hostId, identity_revision } = assignment;
    if (stale || submitting.current || !ready) return;
    if (!assignmentId || !hostId || identity_revision === undefined) return;
    submitting.current = true;
    setError(undefined);
    const body: DeviceAddressCorrection = {
      assignment_id: assignmentId,
      identity_revision,
      reason: reason.trim(),
      ...(split
        ? { new_device_name: name.trim() }
        : { target_device_id: target?.id }),
    };
    try {
      await mutateAsync({
        deviceId,
        hostId,
        body,
      });
    } catch (err) {
      submitting.current = false;
      // A conflict also refreshes assignments. Close only if the reviewed row changed.
      setError(getErrorMessage(err, "Failed to correct the address."));
      return;
    }
    toast.success(
      split
        ? `${ip} split into new device ${destination}.`
        : `${ip} moved to ${destination}.`,
    );
    onClose();
  }

  const title = `Correct ${ip}`;
  return (
    <>
      <div
        className="fixed inset-0 z-40 bg-black/50"
        onClick={dismiss}
        aria-hidden="true"
      />
      <div
        role="dialog"
        {...dialogProps}
        aria-modal="true"
        aria-label={title}
        className="fixed inset-0 z-50 m-auto h-fit max-h-[90dvh] w-[calc(100%-2rem)] max-w-lg overflow-auto rounded-lg border border-border bg-surface text-xs text-text-secondary shadow-xl"
      >
        <div className="flex items-center justify-between border-b border-border px-5 py-3">
          <h2 className="text-sm font-semibold text-text-primary">{title}</h2>
          <Button
            type="button"
            variant="ghost"
            onClick={dismiss}
            disabled={isPending}
            aria-label="Close review"
          >
            <X className="size-4" />
          </Button>
        </div>
        <dl
          aria-label="Reviewed assignment"
          className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 px-5 pt-4 [overflow-wrap:anywhere]"
        >
          <dt className="text-text-muted">IP address</dt>
          <dd className="font-mono text-text-primary">{ip}</dd>
          <dt className="text-text-muted">MAC</dt>
          <dd className={mac ? "font-mono text-text-primary" : ""}>
            {mac || "No MAC recorded"}
          </dd>
          <dt className="text-text-muted">From</dt>
          <dd>
            <bdi className="text-text-primary">{deviceName}</bdi>
          </dd>
          {confirming && (
            <>
              <dt className="text-text-muted">To</dt>
              <dd>
                <bdi className="text-text-primary">{destination}</bdi>
                {split ? (
                  " (new device)"
                ) : (
                  <span className="block break-all font-mono text-xs text-text-muted">
                    {target?.id}
                  </span>
                )}
              </dd>
              <dt className="text-text-muted">Reason</dt>
              <dd className="whitespace-pre-wrap">{reason.trim()}</dd>
            </>
          )}
        </dl>
        {confirming ? (
          <div className="space-y-3 p-5">
            <Implications
              ip={ip}
              source={deviceName}
              destination={destination}
              split={split}
            />
            {mac && (
              <p>
                If the source device owns this MAC, its MAC record moves with
                the address.
              </p>
            )}
            {error && (
              <p role="alert" className="text-danger">
                {error}
              </p>
            )}
            <div className="flex justify-end gap-2 border-t border-border pt-3">
              <Button
                type="button"
                variant="secondary"
                onClick={() => {
                  setTarget(undefined);
                  setConfirming(false);
                  setError(undefined);
                }}
                disabled={isPending}
              >
                Back
              </Button>
              <Button
                type="button"
                onClick={() => void confirm()}
                disabled={isPending}
              >
                {isPending
                  ? "Saving…"
                  : split
                    ? "Confirm split"
                    : "Confirm move"}
              </Button>
            </div>
          </div>
        ) : (
          <form onSubmit={review}>
            <fieldset className="grid min-w-0 gap-3 p-5">
              <legend className="sr-only">Correction</legend>
              <div
                role="radiogroup"
                aria-label="Correction"
                className="flex gap-4"
              >
                <label className="flex items-center gap-1.5">
                  <input
                    type="radio"
                    name="correction"
                    checked={!split}
                    onChange={() => setMode("move")}
                  />
                  Move to an existing device
                </label>
                <label className="flex items-center gap-1.5">
                  <input
                    type="radio"
                    name="correction"
                    checked={split}
                    onChange={() => {
                      setTarget(undefined);
                      setMode("split");
                    }}
                  />
                  Split into a new device
                </label>
              </div>
              {split ? (
                <label>
                  New device name
                  <input
                    className={field}
                    required
                    maxLength={MAX_DEVICE_NAME}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                  />
                </label>
              ) : (
                <TargetPicker
                  sourceId={deviceId}
                  target={target}
                  onSelect={setTarget}
                />
              )}
              <label>
                Reason
                <textarea
                  className={cn(field, "h-16 py-1.5")}
                  required
                  maxLength={MAX_CORRECTION_REASON}
                  value={reason}
                  onChange={(e) => setReason(e.target.value)}
                />
                <span className="text-text-muted">
                  {reason.length}/{MAX_CORRECTION_REASON}
                </span>
              </label>
            </fieldset>
            <div className="flex justify-end gap-2 border-t border-border px-5 py-3">
              <Button type="button" variant="secondary" onClick={dismiss}>
                Cancel
              </Button>
              <Button type="submit" disabled={!ready}>
                Review change
              </Button>
            </div>
          </form>
        )}
      </div>
    </>
  );
}
