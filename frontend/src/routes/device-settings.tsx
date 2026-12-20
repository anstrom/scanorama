import { useState, type FormEvent } from "react";
import { X } from "lucide-react";
import type { components } from "../api/types";
import { useUpdateDevice } from "../api/hooks/use-devices";
import { getErrorMessage } from "../api/errors";
import { Button } from "../components/button";
import { TagInput } from "../components/tag-input";
import { useToast } from "../components/toast-provider";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import {
  DEVICE_TYPES,
  deviceTypeLabel,
  isDeviceType,
} from "../lib/device-types";
import { OS_FAMILIES, isOSFamily } from "../lib/os-families";
import { controlStyles } from "../lib/table-styles";
import { cn } from "../lib/utils";

type Device = components["schemas"]["db.DeviceDetail"];
type Update = components["schemas"]["db.UpdateDeviceInput"];

function changes(original: Device, draft: Device, pendingTag: string): Update {
  const body: Update = {};
  if (draft.name !== original.name) body.name = draft.name?.trim();
  if (draft.notes !== original.notes) body.notes = draft.notes;
  const tags = draft.tags ?? [];
  if (pendingTag && !tags.includes(pendingTag))
    body.tags = [...tags, pendingTag];
  else if (draft.tags !== original.tags) body.tags = tags;
  if (
    draft.manual_device_type !== original.manual_device_type ||
    draft.manual_device_type_reason !== original.manual_device_type_reason
  ) {
    body.manual_device_type = draft.manual_device_type ?? "unset";
    if (draft.manual_device_type)
      body.manual_device_type_reason = draft.manual_device_type_reason;
  }
  if (
    draft.manual_os_family !== original.manual_os_family ||
    draft.manual_os_name !== original.manual_os_name ||
    draft.manual_os_version !== original.manual_os_version ||
    draft.manual_os_reason !== original.manual_os_reason
  ) {
    body.manual_os_family = draft.manual_os_family ?? "unset";
    if (draft.manual_os_family) {
      body.manual_os_name = draft.manual_os_name;
      body.manual_os_version = draft.manual_os_version;
      body.manual_os_reason = draft.manual_os_reason;
    }
  }
  return body;
}

const field = cn(controlStyles.field, "mt-1 w-full");

export function DeviceSettingsDialog({
  id,
  device,
  onClose,
}: {
  id: string;
  device: Device;
  onClose: () => void;
}) {
  const [original] = useState(device);
  const [draft, setDraft] = useState(original);
  const [error, setError] = useState<string>();
  const { mutateAsync, isPending } = useUpdateDevice();
  const { toast } = useToast();
  const stale = original.updated_at !== device.updated_at;
  const dismiss = () => {
    if (!isPending) onClose();
  };
  const dialogProps = useDialogDismiss(dismiss);
  function edit(fields: Device) {
    setDraft((prev) => ({ ...prev, ...fields }));
    setError(undefined);
  }
  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (stale || isPending || !draft.name?.trim()) return;
    const pendingTag = String(
      new FormData(event.currentTarget).get("tag") ?? "",
    )
      .trim()
      .toLowerCase();
    const body = changes(original, draft, pendingTag);
    if (!Object.keys(body).length) return onClose();
    try {
      await mutateAsync({ id, body });
    } catch (err) {
      setError(getErrorMessage(err, "Failed to update device."));
      return;
    }
    toast.success("Device updated.");
    onClose();
  }

  return (
    <>
      <div
        className="fixed inset-0 z-40 bg-black/50"
        onClick={dismiss}
        aria-hidden="true"
      />
      <div
        role="dialog"
        {...dialogProps}
        aria-modal="true"
        aria-label="Edit device"
        className="fixed inset-0 z-50 m-auto h-fit max-h-[90dvh] w-[calc(100%-2rem)] max-w-lg overflow-auto rounded-lg border border-border bg-surface text-xs text-text-secondary shadow-xl"
      >
        <div className="flex items-center justify-between px-5 py-3 border-b border-border">
          <h2 className="font-semibold text-sm text-text-primary">
            Edit device
          </h2>
          <Button
            type="button"
            variant="ghost"
            onClick={onClose}
            disabled={isPending}
            aria-label="Close editor"
          >
            <X className="size-4" />
          </Button>
        </div>
        <form onSubmit={save}>
          <fieldset
            className="grid min-w-0 gap-3 p-5"
            disabled={isPending || stale}
          >
            <p className="text-text-muted">
              These settings stay with the device when its IP changes. Address
              settings and scan exclusions stay separate.
            </p>
            <label>
              Name
              <input
                className={field}
                autoFocus
                required
                maxLength={255}
                value={draft.name ?? ""}
                onChange={(e) => edit({ name: e.target.value })}
              />
            </label>
            <label>
              Notes
              <textarea
                className={cn(field, "h-16 py-1.5")}
                value={draft.notes ?? ""}
                onChange={(e) => edit({ notes: e.target.value })}
              />
            </label>
            <div className="space-y-1">
              <label htmlFor="device-tag">Device tags</label>
              <TagInput
                inputId="device-tag"
                inputName="tag"
                tags={draft.tags ?? []}
                onChange={(tags) => edit({ tags })}
                placeholder="Type a tag and press Enter"
              />
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <label>
                Device type
                <select
                  className={field}
                  value={draft.manual_device_type ?? ""}
                  onChange={(e) => {
                    const value = e.target.value;
                    edit({
                      manual_device_type: isDeviceType(value)
                        ? value
                        : undefined,
                      manual_device_type_reason: undefined,
                    });
                  }}
                >
                  <option value="">Use attached hosts</option>
                  {DEVICE_TYPES.map((type) => (
                    <option key={type} value={type}>
                      {deviceTypeLabel(type)}
                    </option>
                  ))}
                </select>
              </label>
              {draft.manual_device_type && (
                <label>
                  Type reason
                  <input
                    className={field}
                    maxLength={500}
                    value={draft.manual_device_type_reason ?? ""}
                    onChange={(e) =>
                      edit({ manual_device_type_reason: e.target.value })
                    }
                  />
                </label>
              )}
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <label>
                OS family
                <select
                  className={field}
                  value={draft.manual_os_family ?? ""}
                  onChange={(e) => {
                    const value = e.target.value;
                    edit({
                      manual_os_family: isOSFamily(value) ? value : undefined,
                      manual_os_name: undefined,
                      manual_os_version: undefined,
                      manual_os_reason: undefined,
                    });
                  }}
                >
                  <option value="">Not set</option>
                  {OS_FAMILIES.map((family) => (
                    <option key={family}>{family}</option>
                  ))}
                </select>
              </label>
              {draft.manual_os_family && (
                <>
                  <label>
                    OS name
                    <input
                      className={field}
                      maxLength={100}
                      value={draft.manual_os_name ?? ""}
                      onChange={(e) => edit({ manual_os_name: e.target.value })}
                    />
                  </label>
                  <label>
                    OS version
                    <input
                      className={field}
                      maxLength={100}
                      value={draft.manual_os_version ?? ""}
                      onChange={(e) =>
                        edit({ manual_os_version: e.target.value })
                      }
                    />
                  </label>
                  <label>
                    OS reason
                    <input
                      className={field}
                      maxLength={500}
                      value={draft.manual_os_reason ?? ""}
                      onChange={(e) =>
                        edit({ manual_os_reason: e.target.value })
                      }
                    />
                  </label>
                </>
              )}
            </div>
          </fieldset>
          {stale ? (
            <p className="px-5 pb-3 text-danger" role="alert">
              This device changed. Reopen the editor to review the latest
              settings.
            </p>
          ) : (
            error && (
              <p className="px-5 pb-3 text-danger" role="alert">
                {error}
              </p>
            )
          )}
          <div className="flex justify-end gap-2 border-t border-border px-5 py-3">
            <Button
              type="button"
              variant="secondary"
              onClick={onClose}
              disabled={isPending}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              loading={isPending}
              disabled={stale || !draft.name?.trim()}
            >
              Save changes
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
