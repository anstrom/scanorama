import { useUpdateHost } from "../../api/hooks/use-hosts";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { cn } from "../../lib/utils";
import type { HostResponse, HostWithDetails } from "./types";

/** A host's hostname in the hosts table: editable inline when allowed. */
export function HostnameCell({
  host,
  editable,
}: {
  host: HostResponse;
  editable: boolean;
}) {
  const { mutateAsync: updateHost } = useUpdateHost();
  const { toast } = useToast();
  const placeholder = (host as HostWithDetails).display_name ?? "—";

  if (!editable) {
    return (
      <span
        className={cn(
          "text-xs break-all",
          host.hostname ? "text-text-secondary" : "text-text-muted italic",
        )}
      >
        {host.hostname || placeholder}
      </span>
    );
  }
  return (
    <InlineEditText
      value={host.hostname ?? ""}
      placeholder={placeholder}
      onSave={async (val) => {
        await updateHost({ hostId: host.id ?? "", body: { hostname: val } });
        toast.success("Hostname updated.");
      }}
    />
  );
}
