import { useId, useState } from "react";
import { X } from "lucide-react";
import {
  useBulkSetDeviceType,
  useBulkSetHostOS,
  useReclassifyAllDeviceTypes,
  type BulkHostScope,
  type HostListFilters,
  type OSFamily,
} from "../../api/hooks/use-hosts";
import { getErrorMessage } from "../../api/errors";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { DEVICE_TYPES, DEVICE_TYPE_META, isDeviceType } from "../../lib/device-types";
import { MAX_OS_NAME, MAX_OS_VERSION, OS_FAMILIES, isOSFamily } from "../../lib/os-families";
import { controlStyles } from "../../lib/table-styles";
import { cn, overLimit } from "../../lib/utils";
import { LengthError } from "../../components/length-error";
import { addressCount, hostCount } from "./host-count";

/** Select value meaning "clear the overrides and detect automatically". */
const AUTOMATIC = "automatic";

/** A small dialog shell shared by the bulk action dialogs. */
export function Dialog({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: React.ReactNode;
}) {
  const id = useId();
  const dismissProps = useDialogDismiss(onClose);
  return (
    <>
      <div className="fixed inset-0 bg-black/50 z-40" onClick={onClose} aria-hidden="true" />
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        className="fixed z-50 inset-0 m-auto w-full max-w-sm h-fit bg-surface border border-border rounded-lg shadow-xl"
      >
        <div className="flex items-center justify-between px-5 py-3 border-b border-border">
          <h2 id={`${id}-title`} className="text-sm font-semibold text-text-primary">
            {title}
          </h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close dialog"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="px-5 py-4 space-y-4 text-xs">{children}</div>
      </div>
    </>
  );
}

/** Says which hosts a bulk change applies to. */
export function ScopeNote({ scope, count }: { scope: BulkHostScope; count: number }) {
  return (
    <p className="text-text-muted">
      Applies to {count} {count === 1 ? "address" : "addresses"}
      {"filters" in scope ? ", every host matching the current filter." : " selected on this page."}
    </p>
  );
}

interface BulkDialogProps {
  scope: BulkHostScope;
  /** How many hosts scope covers, as shown to the user. */
  count: number;
  onClose: () => void;
  onDone: () => void;
}

/** Sets one device type on many hosts, or hands them back to the classifier. */
export function BulkDeviceTypeDialog({ scope, count, onClose, onDone }: BulkDialogProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useBulkSetDeviceType();
  const [value, setValue] = useState<string>(AUTOMATIC);

  async function apply() {
    const deviceType = isDeviceType(value) ? value : AUTOMATIC;
    try {
      const res = await mutateAsync({ scope, deviceType });
      const n = res?.updated ?? count;
      toast.success(
        deviceType === AUTOMATIC
          ? `${hostCount(n)} reclassified automatically.`
          : `${hostCount(n)} set to ${DEVICE_TYPE_META[deviceType].label}.`,
      );
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to set the device type."));
      return;
    }
    onDone();
  }

  return (
    <Dialog title="Set device type" onClose={onClose}>
      <ScopeNote scope={scope} count={count} />
      <label className="flex items-center gap-2">
        <span className="text-text-muted w-20 shrink-0">Device type</span>
        <select
          value={value}
          onChange={(e) => setValue(e.target.value)}
          className={cn(controlStyles.field, "flex-1")}
        >
          <option value={AUTOMATIC}>Automatic (clear manual and confirmed types)</option>
          {DEVICE_TYPES.map((t) => (
            <option key={t} value={t}>
              {DEVICE_TYPE_META[t].label}
            </option>
          ))}
        </select>
      </label>
      <div className="flex justify-end gap-2">
        <Button variant="secondary" type="button" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" loading={isPending} onClick={() => void apply()}>
          Apply to {hostCount(count)}
        </Button>
      </div>
    </Dialog>
  );
}

/** Sets one manual OS on many hosts, or restores their detected OS. */
export function BulkOSDialog({ scope, count, onClose, onDone }: BulkDialogProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useBulkSetHostOS();
  const [family, setFamily] = useState<OSFamily | "firmware" | typeof AUTOMATIC>(AUTOMATIC);
  const [name, setName] = useState("");
  const [version, setVersion] = useState("");
  const automatic = family === AUTOMATIC;
  // Automatic sends no name or version.
  const tooLong = !automatic && (overLimit(name, MAX_OS_NAME) || overLimit(version, MAX_OS_VERSION));

  async function apply() {
    const os = automatic
      ? AUTOMATIC
      : { ...(family !== "firmware" && { family }), name: name.trim(), version: version.trim() };
    try {
      const res = await mutateAsync({ scope, os });
      const n = res?.updated ?? count;
      toast.success(
        automatic ? `Detected OS restored on ${hostCount(n)}.` : `OS set on ${hostCount(n)}.`,
      );
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to set the OS."));
      return;
    }
    onDone();
  }

  return (
    <Dialog title="Set OS" onClose={onClose}>
      <ScopeNote scope={scope} count={count} />
      <label className="flex items-center gap-2">
        <span className="text-text-muted w-20 shrink-0">Family</span>
        <select
          value={family}
          onChange={(e) => {
            const v = e.target.value;
            setFamily(v === "firmware" || isOSFamily(v) ? v : AUTOMATIC);
          }}
          className={cn(controlStyles.field, "flex-1")}
        >
          <option value={AUTOMATIC}>Automatic (use detected OS)</option>
          <option value="firmware">Firmware without a family</option>
          {OS_FAMILIES.map((f) => (
            <option key={f} value={f}>
              {f}
            </option>
          ))}
        </select>
      </label>
      {!automatic && (
        <>
          <label className="flex items-center gap-2">
            <span className="text-text-muted w-20 shrink-0">Name</span>
            <input
              type="text"
              value={name}
              placeholder={family === "firmware" ? "Catalog name, e.g. DSM" : "OS name"}
              onChange={(e) => setName(e.target.value)}
              className={cn(controlStyles.field, "flex-1")}
            />
          </label>
          <label className="flex items-center gap-2">
            <span className="text-text-muted w-20 shrink-0">Version</span>
            <input
              type="text"
              value={version}
              onChange={(e) => setVersion(e.target.value)}
              className={cn(controlStyles.field, "flex-1")}
            />
          </label>
          <LengthError label="Name" value={name} max={MAX_OS_NAME} />
          <LengthError label="Version" value={version} max={MAX_OS_VERSION} />
        </>
      )}
      <div className="flex justify-end gap-2">
        <Button variant="secondary" type="button" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" loading={isPending} disabled={tooLong || (family === "firmware" && !name.trim())} onClick={() => void apply()}>
          Apply to {hostCount(count)}
        </Button>
      </div>
    </Dialog>
  );
}

/** Asks before deleting the selected hosts; there is no undo. */
export function BulkDeleteDialog({
  count,
  addresses,
  deleting,
  onClose,
  onConfirm,
}: {
  count: number;
  addresses: string[];
  deleting: boolean;
  onClose: () => void;
  onConfirm: () => void;
}) {
  return (
    <Dialog title={`Delete ${hostCount(count)}?`} onClose={onClose}>
      <p className="text-text-secondary">
        This deletes the {count} {count === 1 ? "address" : "addresses"} listed below and what was recorded about{" "}
        {count === 1 ? "it" : "them"}. It cannot be undone.
      </p>
      <ul className="max-h-56 overflow-auto font-mono">{addresses.map((ip, index) =>
        <li key={index}>{ip}</li>)}</ul>
      <div className="flex justify-end gap-2">
        <Button variant="secondary" type="button" onClick={onClose}>
          Cancel
        </Button>
        <Button variant="danger" type="button" loading={deleting} onClick={onConfirm}>
          Delete {hostCount(count)}
        </Button>
      </div>
    </Dialog>
  );
}

/**
 * Re-runs the device type classifier in the background for every host the
 * current filter selects; manual and confirmed types are kept.
 */
export function ReclassifyAllDialog({
  filters,
  count,
  onClose,
}: {
  filters: HostListFilters;
  /** All addresses of matching devices, including manual and confirmed types. */
  count: number;
  onClose: () => void;
}) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useReclassifyAllDeviceTypes();

  async function start() {
    try {
      const res = await mutateAsync(filters);
      const n = res?.queued ?? 0;
      toast.success(
        n > 0
          ? `Reclassifying ${addressCount(n)} in the background.`
          : "No host with an inferred device type matches.",
      );
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to start reclassification."));
      return;
    }
    onClose();
  }

  return (
    <Dialog title="Reclassify device types" onClose={onClose}>
      <p className="text-text-secondary">
        Re-run the device type classifier for the {addressCount(count)} matching the current filter.
        Device types set manually or confirmed are kept. This runs in the background; types update
        as it goes.
      </p>
      <div className="flex justify-end gap-2">
        <Button variant="secondary" type="button" onClick={onClose}>
          Cancel
        </Button>
        <Button type="button" loading={isPending} onClick={() => void start()}>
          Reclassify
        </Button>
      </div>
    </Dialog>
  );
}
