import { useState } from "react";
import { Pencil } from "lucide-react";
import { useSetHostOS, type HostOSChange } from "../api/hooks/use-hosts";
import type { components } from "../api/types";
import { getErrorMessage } from "../api/errors";
import { cn, overLimit } from "../lib/utils";
import { LengthError } from "./length-error";
import { useCan } from "../lib/permissions";
import { controlStyles } from "../lib/table-styles";
import { MAX_OS_NAME, MAX_OS_VERSION, OS_FAMILIES, isOSFamily } from "../lib/os-families";
import { MetaRow } from "../routes/hosts/meta-row";
import { Button } from "./button";
import { ConfirmControl } from "./confirm-control";
import { MAX_OVERRIDE_REASON, ManualReason, ReasonField } from "./override-reason";
import { useToast } from "./toast-provider";

/** nmap's last OS match, kept while the OS is manual or confirmed. */
type DetectedOS = components["schemas"]["handlers.DetectedOSResponse"];

interface OSEditorProps {
  hostId: string;
  family?: string | null;
  name?: string | null;
  version?: string | null;
  /** "manual" when a user set the OS, "confirmed" when a user confirmed the
   * detected one; anything else is detected. */
  source?: string | null;
  /** nmap's accuracy for a detected OS. */
  confidence?: number | null;
  /** nmap's last match, reported next to a manual or confirmed OS. */
  detected?: DetectedOS | null;
  /** Why a manual OS was set. */
  reason?: string | null;
}

/** "Microsoft Xbox 360 Dashboard (Embedded, 100%)" */
function describeDetected(d: DetectedOS): string {
  const extra = [d.family, d.confidence != null ? `${d.confidence}%` : null].filter(Boolean);
  const head = d.name || d.family || "";
  return extra.length > 0 && d.name ? `${head} (${extra.join(", ")})` : head;
}

/**
 * Shows a host's OS and lets the user set it by hand, or confirm the detected
 * one. Scans keep a manual and a confirmed OS;
 * "Automatic", or clearing the tick, hands it back to detection and restores
 * nmap's last match.
 */
export function OSEditor({
  hostId,
  family,
  name,
  version,
  source,
  confidence,
  detected,
  reason,
}: OSEditorProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useSetHostOS();
  const canEdit = useCan("PUT", `/hosts/${hostId}/os`);
  const manual = source === "manual";
  const confirmed = source === "confirmed";
  const decided = manual || confirmed;
  const [editing, setEditing] = useState(false);
  const [draftFamily, setDraftFamily] = useState(isOSFamily(family) ? family : OS_FAMILIES[0]);
  const [draftName, setDraftName] = useState(name ?? "");
  const [draftVersion, setDraftVersion] = useState(version ?? "");
  const savedReason = manual ? (reason ?? "") : "";
  const [draftReason, setDraftReason] = useState(savedReason);
  // The draft as it is saved: what the limits count and what counts as a change.
  const draft = { family: draftFamily, name: draftName.trim(), version: draftVersion.trim() };
  const trimmedReason = draftReason.trim();
  const tooLong =
    overLimit(draft.name, MAX_OS_NAME) ||
    overLimit(draft.version, MAX_OS_VERSION) ||
    overLimit(trimmedReason, MAX_OVERRIDE_REASON);

  const guessDiffers =
    decided &&
    detected != null &&
    (detected.name !== (name ?? undefined) || detected.family !== (family ?? undefined));

  const draftChanged =
    draft.family !== (isOSFamily(family) ? family : OS_FAMILIES[0]) ||
    draft.name !== (name ?? "").trim() ||
    draft.version !== (version ?? "").trim() ||
    trimmedReason !== savedReason.trim();

  function startEditing() {
    setDraftFamily(isOSFamily(family) ? family : OS_FAMILIES[0]);
    setDraftName(name ?? "");
    setDraftVersion(version ?? "");
    setDraftReason(savedReason);
    setEditing(true);
  }

  async function save(os: HostOSChange) {
    try {
      await mutateAsync({ hostId, os });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to update the OS."));
      return;
    }
    setEditing(false);
    toast.success(
      os === "automatic"
        ? "OS is detected automatically again."
        : "confirm" in os
          ? "OS confirmed."
          : "OS set manually.",
    );
  }

  /** Sends the OS as shown, so one a scan has changed meanwhile is not confirmed. */
  function confirmShown(shownFamily: string) {
    return save({
      confirm: true,
      family: shownFamily,
      name: name ?? undefined,
      version: version ?? undefined,
    });
  }

  if (editing && canEdit) {
    return (
      <form
        className="space-y-2"
        aria-label="Edit OS"
        data-unsaved-draft={draftChanged || undefined}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.stopPropagation(); // keep the host panel open
            setEditing(false);
          }
        }}
        onSubmit={(e) => {
          e.preventDefault();
          if (tooLong) return;
          void save({ ...draft, ...(trimmedReason && { reason: trimmedReason }) });
        }}
      >
        <label className="flex items-center gap-2 text-xs">
          <span className="text-text-muted w-28 shrink-0">Family</span>
          <select
            autoFocus
            value={draftFamily}
            onChange={(e) => {
              if (isOSFamily(e.target.value)) setDraftFamily(e.target.value);
            }}
            className={cn(controlStyles.field, "flex-1")}
          >
            {OS_FAMILIES.map((f) => (
              <option key={f} value={f}>
                {f}
              </option>
            ))}
          </select>
        </label>
        <label className="flex items-center gap-2 text-xs">
          <span className="text-text-muted w-28 shrink-0">Name</span>
          <input
            type="text"
            value={draftName}
            placeholder="e.g. Apple tvOS"
            onChange={(e) => setDraftName(e.target.value)}
            className={cn(controlStyles.field, "flex-1")}
          />
        </label>
        <label className="flex items-center gap-2 text-xs">
          <span className="text-text-muted w-28 shrink-0">Version</span>
          <input
            type="text"
            value={draftVersion}
            placeholder="e.g. 17.4"
            onChange={(e) => setDraftVersion(e.target.value)}
            className={cn(controlStyles.field, "flex-1")}
          />
        </label>
        <LengthError label="Name" value={draftName} max={MAX_OS_NAME} />
        <LengthError label="Version" value={draftVersion} max={MAX_OS_VERSION} />
        <ReasonField value={draftReason} onChange={setDraftReason} />
        <div className="flex items-center gap-2 justify-end">
          <Button type="button" variant="ghost" className="text-xs h-7 px-2" onClick={() => setEditing(false)}>
            Cancel
          </Button>
          <Button type="submit" loading={isPending} disabled={tooLong} className="text-xs h-7 px-2">
            Save
          </Button>
        </div>
      </form>
    );
  }

  return (
    <div className="space-y-2">
      <MetaRow
        label="Family"
        value={
          family ? (
            <span className="flex items-center gap-2">
              {family}
              {(confirmed || (canEdit && !manual)) && (
                <ConfirmControl
                  what="OS"
                  confirmed={confirmed}
                  disabled={!canEdit || isPending}
                  onConfirm={() => void confirmShown(family)}
                  onClear={() => void save("automatic")}
                />
              )}
              {manual && (
                <span className="px-1 rounded text-[10px] border border-border/60 text-text-muted">
                  set manually
                </span>
              )}
            </span>
          ) : undefined
        }
      />
      <MetaRow label="Name" value={name} />
      <MetaRow label="Version" value={version} />
      {savedReason && <ManualReason reason={savedReason} />}
      {!decided && confidence != null && (
        <MetaRow
          label="Confidence"
          value={
            <span className="flex items-center gap-1.5">
              <span className="tabular-nums">{confidence}%</span>
              <span className="w-20 h-1.5 rounded-full bg-surface-raised overflow-hidden">
                <span
                  className="block h-full rounded-full bg-accent/70"
                  style={{ width: `${confidence}%` }}
                />
              </span>
            </span>
          }
        />
      )}
      {guessDiffers && detected && (
        <p className="text-[11px] text-text-muted">nmap guessed: {describeDetected(detected)}</p>
      )}
      {canEdit && <div className="flex items-center gap-3 text-[11px] text-text-muted">
        <button
          type="button"
          onClick={startEditing}
          className="inline-flex items-center gap-1 hover:text-accent transition-colors"
        >
          <Pencil className="h-3 w-3" aria-hidden="true" />
          {manual || family ? "Edit OS" : "Set OS"}
        </button>
        {manual && (
          <button
            type="button"
            disabled={isPending}
            onClick={() => void save("automatic")}
            title="Clear the manual OS and use the detected one"
            className="hover:text-accent disabled:opacity-50 transition-colors"
          >
            Automatic
          </button>
        )}
      </div>}
    </div>
  );
}
