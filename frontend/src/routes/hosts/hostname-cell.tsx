import { useUpdateHost } from "../../api/hooks/use-hosts";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { hostDisplayName } from "../../lib/identity-sources";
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
  const name = host.display_name === host.ip_address ? undefined : hostDisplayName(host);
  const shown = name ?? "—";
  const title = host.hostname && host.hostname !== shown ? `${shown}\nHostname: ${host.hostname}` : shown;

  if (!editable) {
    return (
      <span
        title={title}
        className={cn("block max-w-52 truncate text-xs", name ? "text-text-secondary" : "text-text-muted italic")}
      >
        {shown}
      </span>
    );
  }
  return (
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
  );
}
