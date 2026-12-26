import { useUpdateHost } from "../../api/hooks/use-hosts";
import { Skeleton } from "../../components";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { cn } from "../../lib/utils";
import type { HostWithDetails } from "./types";

export function HostNotesSection({
  host,
  canEdit,
  isLoading,
}: {
  host: HostWithDetails;
  canEdit: boolean;
  isLoading: boolean;
}) {
  // A mutation of its own: notes are saved when their field loses focus, often
  // by a click on another control, which the panel's saves would disable.
  const { mutateAsync: updateHost } = useUpdateHost();
  const { toast } = useToast();

  async function save(notes: string) {
    try {
      // An empty string clears the stored notes.
      await updateHost({ hostId: host.id ?? "", body: { notes } });
    } catch (err) {
      // The panel may have closed, leaving no field to show the error in.
      toast.error("Notes were not saved.");
      throw err;
    }
    toast.success("Notes updated.");
  }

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
        <InlineEditText
          value={host.notes ?? ""}
          placeholder="No notes."
          multiline
          onSave={save}
        />
      )}
    </section>
  );
}
