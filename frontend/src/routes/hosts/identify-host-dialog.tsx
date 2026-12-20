import { useEffect, useRef, useState, type FormEvent } from "react";
import { X } from "lucide-react";
import type { components } from "../../api/types";
import { getErrorMessage } from "../../api/errors";
import { useIdentifyHost, type HostIdentification } from "../../api/hooks/use-devices";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { TargetPicker } from "../device-address-correction";
import { isIdentifiable } from "./identifiable";
import type { HostWithDetails } from "./types";

type DeviceSummary = components["schemas"]["db.DeviceSummary"];

const MAX_REASON = 500;
const MAX_DEVICE_NAME = 255;

const field = cn(controlStyles.field, "mt-1 w-full");

/** The live host no longer matches what the operator is reviewing. */
function changedSince(reviewed: HostWithDetails, live: HostWithDetails) {
  return (
    live.id !== reviewed.id ||
    !isIdentifiable(live) ||
    live.identity_revision !== reviewed.identity_revision ||
    live.ip_address !== reviewed.ip_address
  );
}

export function IdentifyHostDialog({
  host,
  live,
  onClose,
}: {
  /** The host as it was when the review opened; the request binds to it. */
  host: HostWithDetails;
  /** The same host in the latest data, to close a review that went stale. */
  live: HostWithDetails;
  onClose: () => void;
}) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useIdentifyHost();
  // Guards against a second request before isPending re-renders.
  const submitting = useRef(false);
  const [mode, setMode] = useState<"create" | "link">("create");
  const [target, setTarget] = useState<DeviceSummary>();
  const [name, setName] = useState("");
  const [reason, setReason] = useState("");
  const [error, setError] = useState<string>();
  const dismiss = () => {
    if (!submitting.current) onClose();
  };
  const dialogProps = useDialogDismiss(dismiss);

  const ip = host.ip_address ?? "";
  const create = mode === "create";
  const destination = create ? name.trim() : (target?.name ?? "");
  const ready =
    reason.trim() !== "" && (create ? name.trim() !== "" : !!target?.id);

  const stale = changedSince(host, live);
  useEffect(() => {
    if (!stale || submitting.current || isPending) return;
    toast.error(
      `${ip} changed while you were reviewing it. Check the latest details and try again.`,
    );
    onClose();
    // Close once when the host changes, not when callbacks are recreated.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [stale, isPending]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const { id: hostId, identity_revision } = host;
    if (stale || submitting.current || !ready) return;
    if (!hostId || typeof identity_revision !== "number") return;
    submitting.current = true;
    setError(undefined);
    const body: HostIdentification = create
      ? { identity_revision, reason: reason.trim(), new_device_name: name.trim() }
      : { identity_revision, reason: reason.trim(), target_device_id: target?.id ?? "" };
    try {
      await mutateAsync({ hostId, body });
    } catch (err) {
      submitting.current = false;
      // The hook refreshes the host. Close only if its reviewed state changed.
      // A Keep separate decision can block one destination without changing the host.
      setError(getErrorMessage(err, "Failed to identify the device."));
      return;
    }
    toast.success(
      create
        ? `${ip} now belongs to new device ${destination}.`
        : `${ip} now belongs to ${destination}.`,
    );
    onClose();
  }

  const title = `Identify device for ${ip}`;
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
            aria-label="Close identify device"
          >
            <X className="size-4" />
          </Button>
        </div>
        <form noValidate onSubmit={(event) => void submit(event)}>
          <fieldset disabled={isPending} className="grid min-w-0 gap-3 p-5">
            <legend className="sr-only">Identify device</legend>
            <div role="radiogroup" aria-label="Device" className="flex flex-wrap gap-4">
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="identify-mode"
                  checked={create}
                  onChange={() => {
                    setTarget(undefined);
                    setMode("create");
                  }}
                />
                Create a new device
              </label>
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="identify-mode"
                  checked={!create}
                  onChange={() => setMode("link")}
                />
                Link to an existing device
              </label>
            </div>
            {create ? (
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
              <TargetPicker target={target} onSelect={setTarget} label="Existing device" />
            )}
            <label>
              Reason
              <textarea
                className={cn(field, "h-16 py-1.5")}
                required
                maxLength={MAX_REASON}
                value={reason}
                onChange={(e) => setReason(e.target.value)}
              />
              <span className="text-text-muted">
                {reason.length}/{MAX_REASON}
              </span>
            </label>
            <ul className="list-disc space-y-1 pl-4">
              <li>
                Only the address <span className="font-mono">{ip}</span> is linked
                {destination ? (
                  <>
                    {" "}to <bdi className="text-text-primary">{destination}</bdi>
                  </>
                ) : null}
                . Its observations and settings stay with this address.
              </li>
              <li>
                MAC ownership does not change. No MAC address is added to or moved
                to the device, and a shared MAC cannot identify it.
              </li>
              <li>The reason is recorded in the device decision audit.</li>
            </ul>
            {error && (
              <p role="alert" className="text-danger">
                {error}
              </p>
            )}
          </fieldset>
          <div className="flex justify-end gap-2 border-t border-border px-5 py-3">
            <Button type="button" variant="secondary" onClick={dismiss} disabled={isPending}>
              Cancel
            </Button>
            <Button type="submit" disabled={!ready || isPending}>
              {isPending ? "Saving…" : create ? "Create device" : "Link device"}
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
