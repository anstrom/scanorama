import { useState, useSyncExternalStore } from "react";
import { useUpdateHost } from "../../api/hooks/use-hosts";
import { Skeleton } from "../../components";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { authGeneration, subscribe } from "../../lib/auth";
import { cn } from "../../lib/utils";
import { isConflict } from "../../api/errors";
import type { HostWithDetails } from "./types";
import { openNotesEdit } from "./unsaved-notes";

function NotesEditor({ hostId, notes }: { hostId: string; notes: string }) {
  // A mutation of its own: notes are saved when their field loses focus, often
  // by a click on another control, which the panel's saves would disable.
  const { mutateAsync: updateHost } = useUpdateHost();
  const { toast } = useToast();
  const [edit] = useState(() => openNotesEdit(hostId));

  async function save(newNotes: string, expected: string) {
    edit.saving();
    try {
      // An empty string clears the stored notes.
      await updateHost({ hostId, body: { notes: newNotes, expected_notes: expected } });
    } catch (err) {
      // Someone else may be signed in by now.
      if (!edit.isCurrent()) throw err;
      // The panel may have closed, leaving no field to show the error in.
      toast.error(
        isConflict(err) && edit.canKeep()
          ? "Notes were not saved: they changed since you started editing. Your text is kept in the host's panel."
          : "Notes were not saved.",
      );
      throw err;
    }
    edit.saved();
    if (edit.isCurrent()) toast.success("Notes updated.");
  }

  return (
    <InlineEditText
      value={notes}
      placeholder="No notes."
      multiline
      onSave={save}
      initialDraft={edit.initialDraft}
      onDraftChange={(draft) => (draft ? edit.keep(draft) : edit.discard())}
    />
  );
}

export function HostNotesSection({
  host,
  canEdit,
  isLoading,
}: {
  host: HostWithDetails;
  canEdit: boolean;
  isLoading: boolean;
}) {
  const hostId = host.id ?? "";
  const generation = useSyncExternalStore(subscribe, authGeneration);

  return (
    <section data-testid="notes-section">
      <h3 className="text-xs font-medium text-text-primary mb-3">Notes</h3>
      {isLoading ? (
        <Skeleton className="h-10 w-full rounded" />
      ) : !canEdit ? (
        <p
          className={cn(
            "text-xs whitespace-pre-wrap break-words",
            host.notes ? "text-text-secondary" : "text-text-muted italic",
          )}
        >
          {host.notes || "No notes."}
        </p>
      ) : (
        <NotesEditor
          // A new editor for another host or sign-in: text typed in one must
          // not be shown or saved in the other.
          key={`${generation}:${hostId}`}
          hostId={hostId}
          notes={host.notes ?? ""}
        />
      )}
    </section>
  );
}
