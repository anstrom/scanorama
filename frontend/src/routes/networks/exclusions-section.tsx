import { useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import { Button } from "../../components/button";
import {
  useNetworkExclusions,
  useDeleteExclusion,
} from "../../api/hooks/use-networks";
import { Skeleton } from "../../components";
import { AddExclusionModal } from "../../components/add-exclusion-modal";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import type { NetworkExclusionResponse } from "./constants";

// ── Exclusions section (used in detail panel) ─────────────────────────────────

interface ExclusionsSectionProps {
  networkId: string;
}

export function ExclusionsSection({ networkId }: ExclusionsSectionProps) {
  const [showAdd, setShowAdd] = useState(false);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const { toast } = useToast();
  const canAdd = useCan("POST", `/networks/${networkId}/exclusions`);
  const canDelete = useCan("DELETE", "/exclusions/x");

  const { data: exclusions, isLoading, isError } = useNetworkExclusions(networkId);
  const { mutateAsync: deleteExclusion, isPending: isDeleting } =
    useDeleteExclusion();

  const list: NetworkExclusionResponse[] = exclusions ?? [];

  async function handleDelete(id: string) {
    try {
      await deleteExclusion(id);
      toast.success("Exclusion removed");
      setConfirmDeleteId(null);
    } catch (err) {
      toast.error(
        err instanceof Error ? err.message : "Failed to remove exclusion.",
      );
      setConfirmDeleteId(null);
    }
  }

  return (
    <section>
      <div className="flex items-center justify-between mb-3">
        <h3 className="text-xs font-medium text-text-primary">Exclusions</h3>
        {canAdd && (
          <button
            type="button"
            onClick={() => setShowAdd(true)}
            className="flex items-center gap-1 text-xs text-accent hover:text-accent/80 transition-colors"
          >
            <Plus className="h-3 w-3" />
            Add
          </button>
        )}
      </div>

      {isLoading ? (
        <div className="space-y-2">
          {[1, 2].map((i) => (
            <Skeleton key={i} className="h-8 w-full rounded" />
          ))}
        </div>
      ) : isError && list.length === 0 ? (
        <p className="text-xs text-danger">Failed to load exclusions.</p>
      ) : list.length === 0 ? (
        <p className="text-xs text-text-muted">No exclusions configured.</p>
      ) : (
        <div className="space-y-1.5">
          {list.map((ex) => (
            <div
              key={ex.id}
              className="flex items-center justify-between gap-2 px-3 py-2 rounded bg-surface-raised border border-border/50"
            >
              <div className="min-w-0">
                <p className="text-xs font-mono text-text-primary truncate">
                  {ex.excluded_cidr}
                </p>
                {ex.reason && (
                  <p className="text-[11px] text-text-muted truncate">
                    {ex.reason}
                  </p>
                )}
              </div>
              {confirmDeleteId === ex.id ? (
                <div className="flex items-center gap-1.5 shrink-0">
                  <button
                    type="button"
                    onClick={() => setConfirmDeleteId(null)}
                    className="text-[11px] text-text-muted hover:text-text-secondary"
                  >
                    Cancel
                  </button>
                  <Button
                    variant="danger"
                    size="sm"
                    onClick={() => void handleDelete(ex.id ?? "")}
                    loading={isDeleting}
                    className="h-5 px-2 text-[11px]"
                  >
                    Delete
                  </Button>
                </div>
              ) : canDelete ? (
                <button
                  type="button"
                  onClick={() => setConfirmDeleteId(ex.id ?? null)}
                  className="shrink-0 text-text-muted hover:text-danger transition-colors"
                  aria-label="Delete exclusion"
                >
                  <Trash2 className="h-3 w-3" />
                </button>
              ) : null}
            </div>
          ))}
        </div>
      )}

      {showAdd && (
        <AddExclusionModal
          networkId={networkId}
          onClose={() => setShowAdd(false)}
        />
      )}
    </section>
  );
}
