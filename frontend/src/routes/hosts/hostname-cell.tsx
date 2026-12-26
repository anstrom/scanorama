import { useUpdateHost } from "../../api/hooks/use-hosts";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { cn } from "../../lib/utils";
import type { HostResponse } from "./types";

/** Display-name sources that are real DNS names: a zone record, a certificate
 * name DNS resolves to the host, or a PTR record of its address. For the source
 * hostname, the display name is the hostname field without an mDNS .local. */
const DNS_NAME_SOURCES = new Set(["cert", "dns_zone", "ptr", "hostname"]);

/**
 * A host's name in the hosts table. A real DNS name takes precedence over the
 * hostname field, unless a user typed that: then it is the display name;
 * editing still edits the hostname field. Editable inline when allowed.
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
  const { display_name: displayName, display_name_source: source } = host;
  const placeholder = displayName ?? "—";
  const dnsName = source && DNS_NAME_SOURCES.has(source) ? displayName : undefined;
  const shown = dnsName || host.hostname;
  const title =
    dnsName && host.hostname && host.hostname !== dnsName ? `${dnsName}\nHostname: ${host.hostname}` : shown || displayName;

  if (!editable) {
    return (
      <span
        title={title}
        className={cn("block max-w-64 truncate text-xs", shown ? "text-text-secondary" : "text-text-muted italic")}
      >
        {shown || placeholder}
      </span>
    );
  }
  return (
    <InlineEditText
      className="max-w-64 [&>button:first-child]:truncate"
      value={host.hostname ?? ""}
      displayValue={dnsName}
      title={title}
      placeholder={placeholder}
      onSave={async (val) => {
        await updateHost({ hostId: host.id ?? "", body: { hostname: val } });
        toast.success("Hostname updated.");
      }}
    />
  );
}
