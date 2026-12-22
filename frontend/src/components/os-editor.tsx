import { useState } from "react";
import { Pencil } from "lucide-react";
import { useSetHostOS, type OSOverride } from "../api/hooks/use-hosts";
import type { components } from "../api/types";
import { getErrorMessage } from "../api/errors";
import { cn } from "../lib/utils";
import { useCan } from "../lib/permissions";
import { controlStyles } from "../lib/table-styles";
import { OS_FAMILIES, isOSFamily } from "../lib/os-families";
import { MetaRow } from "../routes/hosts/meta-row";
import { Button } from "./button";
import { useToast } from "./toast-provider";

/** nmap's last OS match, kept while the OS is set manually. */
type DetectedOS = components["schemas"]["handlers.DetectedOSResponse"];

/** The reason stored when a user confirms a detected OS as it is. */
const CONFIRM_REASON = "Confirmed by user";

/** The longest OS name or version the API accepts. */
const MAX_OS_TEXT = 100;

interface OSEditorProps {
  hostId: string;
  family?: string | null;
  name?: string | null;
  version?: string | null;
  /** "manual" when a user set the OS; anything else is detected. */
  source?: string | null;
  /** nmap's accuracy for a detected OS. */
  confidence?: number | null;
  /** nmap's last match, reported next to a manual OS. */
  detected?: DetectedOS | null;
}

/** Whether the API accepts text as an OS name or version; it counts code points. */
function fitsAPI(text?: string | null): boolean {
  return [...(text ?? "")].length <= MAX_OS_TEXT;
}

/** "Microsoft Xbox 360 Dashboard (Embedded, 100%)" */
function describeDetected(d: DetectedOS): string {
  const extra = [d.family, d.confidence != null ? `${d.confidence}%` : null].filter(Boolean);
  const head = d.name || d.family || "";
  return extra.length > 0 && d.name ? `${head} (${extra.join(", ")})` : head;
}

/**
 * Shows a host's OS and lets the user set it by hand. A manual OS survives
 * scans; "Automatic" hands it back to detection and restores nmap's last
 * match. "Confirm" keeps a detected OS as a manual one.
 */
export function OSEditor({
  hostId,
  family,
  name,
  version,
  source,
  confidence,
  detected,
}: OSEditorProps) {
  const { toast } = useToast();
  const { mutateAsync, isPending } = useSetHostOS();
  const canEdit = useCan("PUT", `/hosts/${hostId}/os`);
  const manual = source === "manual";
  // nmap names can be longer than a manual OS allows.
  const canConfirm = canEdit && !manual && fitsAPI(name) && fitsAPI(version);
  const [editing, setEditing] = useState(false);
  const [draftFamily, setDraftFamily] = useState(isOSFamily(family) ? family : OS_FAMILIES[0]);
  const [draftName, setDraftName] = useState(name ?? "");
  const [draftVersion, setDraftVersion] = useState(version ?? "");

  const guessDiffers =
    manual &&
    detected != null &&
    (detected.name !== (name ?? undefined) || detected.family !== (family ?? undefined));

  function startEditing() {
    setDraftFamily(isOSFamily(family) ? family : OS_FAMILIES[0]);
    setDraftName(name ?? "");
    setDraftVersion(version ?? "");
    setEditing(true);
  }

  async function confirm() {
    if (!isOSFamily(family)) return;
    try {
      await mutateAsync({
        hostId,
        os: { family, name: name ?? "", version: version ?? "", reason: CONFIRM_REASON },
      });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to confirm the OS."));
      return;
    }
    toast.success("OS confirmed.");
  }

  async function save(os: OSOverride) {
    try {
      await mutateAsync({ hostId, os });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to update the OS."));
      return;
    }
    setEditing(false);
    toast.success(os === "automatic" ? "OS is detected automatically again." : "OS set manually.");
  }

  if (editing && canEdit) {
    return (
      <form
        className="space-y-2"
        aria-label="Edit OS"
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.stopPropagation(); // keep the host panel open
            setEditing(false);
          }
        }}
        onSubmit={(e) => {
          e.preventDefault();
          void save({ family: draftFamily, name: draftName.trim(), version: draftVersion.trim() });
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
            maxLength={MAX_OS_TEXT}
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
            maxLength={MAX_OS_TEXT}
            placeholder="e.g. 17.4"
            onChange={(e) => setDraftVersion(e.target.value)}
            className={cn(controlStyles.field, "flex-1")}
          />
        </label>
        <div className="flex items-center gap-2 justify-end">
          <Button type="button" variant="ghost" className="text-xs h-7 px-2" onClick={() => setEditing(false)}>
            Cancel
          </Button>
          <Button type="submit" loading={isPending} className="text-xs h-7 px-2">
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
            <span className="flex items-center gap-1.5">
              {family}
              {canConfirm && isOSFamily(family) && (
                <Button
                  variant="secondary"
                  size="sm"
                  aria-label="Confirm OS"
                  title="Keep this OS as set manually. An inferred device type is recalculated."
                  disabled={isPending}
                  onClick={() => void confirm()}
                >
                  Confirm
                </Button>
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
      {!manual && confidence != null && (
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
