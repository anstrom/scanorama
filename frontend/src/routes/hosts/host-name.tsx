import { useRef, useState } from "react";
import { Pencil } from "lucide-react";
import { useUpdateCustomName, useUpdateHost } from "../../api/hooks/use-hosts";
import { InlineEditText } from "../../components/inline-edit-text";
import { useToast } from "../../components/toast-provider";
import { hostDisplayName } from "../../lib/identity-sources";
import { useCan } from "../../lib/permissions";
import type { HostResponse } from "./types";

type NameField = "custom_name" | "hostname";

// The custom override outranks even a manually set hostname. Edit the winning
// field in the header and keep the other one with the ranked name sources.
export function HostName({ host, header = false }: { host: HostResponse; header?: boolean }) {
  const hostId = host.id ?? "";
  const customName = host.custom_name ?? (host.display_name_source === "custom" ? host.display_name : undefined);
  const hasOverride = !!customName;
  const showOverride = header ? hasOverride : !hasOverride;
  // A refresh during an edit must never redirect a save to the other field.
  const [editing, setEditing] = useState<NameField>();
  const field = editing ?? (showOverride ? "custom_name" : "hostname");
  const override = field === "custom_name";
  const label = override ? "Custom name" : "Hostname";
  const canEdit = useCan(override ? "PATCH" : "PUT", `/hosts/${hostId}${override ? "/custom-name" : ""}`);
  const update = useUpdateHost();
  const rename = useUpdateCustomName();
  const { toast } = useToast();
  const trigger = useRef<HTMLButtonElement>(null);
  const value = (override ? customName : host.hostname) ?? "";
  const shown = header ? hostDisplayName(host) || host.ip_address || "Host" : value || "—";

  if (editing && canEdit) {
    return (
      <InlineEditText
        className="min-w-0 wrap-anywhere"
        value={value}
        editLabel={label}
        maxCharacters={override ? 255 : undefined}
        onClose={() => {
          setEditing(undefined);
          requestAnimationFrame(() => trigger.current?.focus());
        }}
        onSave={async (name) => {
          if (override) await rename.mutateAsync({ hostId, customName: name || null });
          else await update.mutateAsync({ hostId, body: { hostname: name } });
          toast.success(`${label} ${name ? "updated" : "cleared"}.`);
        }}
      />
    );
  }

  return (
    <div className="flex min-w-0 items-center gap-1">
      {header ? (
        <h2 className="truncate font-semibold text-text-primary" title={shown}>{shown}</h2>
      ) : (
        <>
          <span className="w-28 shrink-0 text-text-muted">{label}</span>
          <span className="break-all">{shown}</span>
        </>
      )}
      {canEdit && hostId && host.ip_address && (
        <button type="button" ref={trigger} aria-label={header ? "Edit host name" : `Edit ${label.toLowerCase()}`}
          title={`Edit ${label.toLowerCase()}`} onClick={() => setEditing(field)}
          className="shrink-0 rounded p-1 text-text-muted hover:bg-surface-raised hover:text-text-primary">
          <Pencil className="size-3.5" aria-hidden />
        </button>
      )}
    </div>
  );
}
