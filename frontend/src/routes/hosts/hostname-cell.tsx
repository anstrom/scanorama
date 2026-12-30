import { useId, useState } from "react";
import { useUpdateHost } from "../../api/hooks/use-hosts";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { hostDisplayName, identitySourceLabel } from "../../lib/identity-sources";
import { cn } from "../../lib/utils";
import type { HostResponse } from "./types";

/**
 * A host's name in the hosts table: its display name, as everywhere else, or
 * a dash when it has none. Editing edits the hostname
 * field, one of the names the display name is chosen from; the tooltip has it
 * when it is not the name shown.
 */
export function HostnameCell({
  host,
  editable,
}: {
  host: HostResponse;
  editable: boolean;
}) {
  const { mutateAsync: updateHost } = useUpdateHost();
  const { toast } = useToast();
  const name = hostDisplayName(host);
  const shown = name ?? "—";
  const title = host.hostname && host.hostname !== shown ? `${shown}\nHostname: ${host.hostname}` : shown;

  const [expanded, setExpanded] = useState(false);
  const listId = useId();
  const others = host.other_names ?? [];
  const primary = editable ? (
    <InlineEditText
      className="max-w-52 [&>button:first-child]:truncate"
      value={host.hostname ?? ""}
      displayValue={name ?? ""}
      editLabel="Hostname"
      title={title}
      placeholder={shown}
      onSave={async (val) => {
        await updateHost({ hostId: host.id ?? "", body: { hostname: val } });
        toast.success("Hostname updated.");
      }}
    />
  ) : (
    <span
      title={title}
      className={cn("block max-w-52 truncate text-xs", name ? "text-text-secondary" : "text-text-muted italic")}
    >
      {shown}
    </span>
  );

  if (!others.length) return primary;
  const count = `${others.length} more ${others.length === 1 ? "name" : "names"}`;
  return (
    <div className="max-w-64">
      <div className="flex items-center gap-1">
        {primary}
        <button
          type="button"
          className="shrink-0 rounded px-1 text-xs text-text-muted hover:bg-surface-raised hover:text-text-primary"
          aria-label={`${expanded ? "Hide" : "Show"} ${count}`}
          aria-expanded={expanded}
          aria-controls={listId}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "−" : `+${others.length}`}
        </button>
      </div>
      <ul
        id={listId}
        hidden={!expanded}
        className="mt-1 max-h-48 space-y-1 overflow-y-auto whitespace-normal [overflow-wrap:anywhere] text-xs text-text-secondary"
      >
        {expanded && others.map(({ name, sources }) => (
          <li key={name}>
            {name} <span className="text-text-muted">{sources.map(identitySourceLabel).join(", ")}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
