import { useId, useState } from "react";
import { X } from "lucide-react";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useDialogDismiss } from "../../hooks/use-dialog-dismiss";
import { useAllNetworks } from "../../api/hooks/use-networks";
import {
  useCreateDNSZone,
  useUpdateDNSZone,
  type DNSZone,
  type DNSZoneProvider,
} from "../../api/hooks/use-dns-zones";
import { cn, overLimit } from "../../lib/utils";
import { LengthError } from "../../components/length-error";
import { isAzureProvider } from "./dns-zone-format";
import {
  buildDNSZoneRequest,
  hasKeepableSecret,
  initialForm,
  MAX_INTERVAL,
  MAX_NAME_LENGTH,
  PROVIDER_OPTIONS,
  TSIG_ALGORITHMS,
  type DNSZoneFormState,
} from "./dns-zone-form";

// ── Field helpers ─────────────────────────────────────────────────────────────

const inputClass = cn(
  "w-full px-3 py-1.5 text-xs rounded border border-border",
  "bg-surface text-text-primary placeholder:text-text-muted",
  "focus:outline-none focus:ring-1 focus:ring-border",
  "disabled:opacity-50",
);

function Field({
  id,
  label,
  optional,
  hint,
  children,
}: {
  id: string;
  label: string;
  optional?: boolean;
  hint?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-xs font-medium text-text-primary">
        {label}
        {optional && (
          <span className="text-text-muted font-normal"> (optional)</span>
        )}
      </label>
      {children}
      {hint && (
        <p id={`${id}-hint`} className="text-xs text-text-muted">
          {hint}
        </p>
      )}
    </div>
  );
}

// ── Modal ─────────────────────────────────────────────────────────────────────

export interface DNSZoneModalProps {
  /** The zone to edit; omit to add one. */
  zone?: DNSZone;
  onClose: () => void;
}

export function DNSZoneModal({ zone, onClose }: DNSZoneModalProps) {
  const id = useId();
  const dismissProps = useDialogDismiss(onClose);
  const { toast } = useToast();
  const isEdit = !!zone;
  const [form, setForm] = useState<DNSZoneFormState>(() => initialForm(zone));
  const [error, setError] = useState<string | null>(null);

  const { data: allNetworks, isLoading: networksLoading } = useAllNetworks();
  const networks = (allNetworks ?? []).filter(
    (n) => n.is_active || n.id === zone?.network_id,
  );
  // Without an option of its own, a set scope would show as Global.
  const scopeUnlisted =
    form.networkId !== "" && !networks.some((n) => n.id === form.networkId);

  const create = useCreateDNSZone();
  const update = useUpdateDNSZone();
  const isPending = create.isPending || update.isPending;

  const azure = isAzureProvider(form.provider);
  const keepsStoredSecret = isEdit && hasKeepableSecret(zone, form.provider);

  function set<K extends keyof DNSZoneFormState>(key: K, value: DNSZoneFormState[K]) {
    setForm((f) => ({ ...f, [key]: value }));
  }

  // A zone without a TSIG key has no secret: removing the key name also drops
  // a typed secret and clears the stored one. A new key name undoes the clear.
  function setTsigName(tsigName: string) {
    setForm((f) => {
      const had = f.tsigName.trim() !== "";
      const has = tsigName.trim() !== "";
      if (had === has) return { ...f, tsigName };
      if (has) return { ...f, tsigName, clearSecret: false };
      return {
        ...f,
        tsigName,
        secret: "",
        clearSecret: hasKeepableSecret(zone, f.provider),
      };
    });
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    const built = buildDNSZoneRequest(form, zone);
    if ("error" in built) {
      setError(built.error);
      return;
    }
    try {
      if (zone?.id) {
        await update.mutateAsync({ id: zone.id, body: built.body });
        toast.success(`Zone "${built.body.name}" updated`);
      } else {
        await create.mutateAsync(built.body);
        toast.success(`Zone "${built.body.name}" added`);
      }
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not save the zone.");
    }
  }

  const secretLabel = azure ? "Client secret" : "TSIG secret";
  const storedHint = !azure && form.tsigName.trim() === ""
    ? "Secret stored — it is cleared when the zone has no TSIG key name."
    : "Secret stored — leave blank to keep.";
  const secretHint = keepsStoredSecret
    ? zone.credential_error || storedHint
    : azure
      ? "The service principal's client secret. It is stored encrypted and never shown again."
      : "The base64 TSIG key. It is stored encrypted and never shown again.";

  return (
    <>
      <div className="fixed inset-0 bg-black/50 z-50" onClick={onClose} aria-hidden="true" />
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        className={cn(
          "fixed z-50 inset-0 m-auto",
          "w-full max-w-lg h-fit max-h-[90vh]",
          "bg-surface border border-border rounded-lg shadow-xl",
          "flex flex-col",
        )}
      >
        <div className="flex items-center justify-between px-5 py-4 border-b border-border shrink-0">
          <h2 id={`${id}-title`} className="text-sm font-semibold text-text-primary">
            {isEdit ? "Edit DNS Zone" : "Add DNS Zone"}
          </h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close dialog"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <form
          onSubmit={(e) => void handleSubmit(e)}
          noValidate
          className="flex flex-col min-h-0"
        >
          <div className="px-5 py-4 space-y-4 overflow-y-auto">
            <div className="grid grid-cols-2 gap-3">
              <Field id={`${id}-name`} label="Display name">
                <input
                  id={`${id}-name`}
                  type="text"
                  value={form.name}
                  onChange={(e) => set("name", e.target.value)}
                  placeholder="Home LAN"
                  autoFocus
                  className={inputClass}
                />
                <LengthError label="Display name" value={form.name} max={MAX_NAME_LENGTH} />
              </Field>
              <Field id={`${id}-zone`} label="Zone name">
                <input
                  id={`${id}-zone`}
                  type="text"
                  value={form.zoneName}
                  onChange={(e) => set("zoneName", e.target.value)}
                  placeholder="home.lan"
                  className={cn(inputClass, "font-mono")}
                />
              </Field>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <Field id={`${id}-provider`} label="Provider">
                <select
                  id={`${id}-provider`}
                  value={form.provider}
                  onChange={(e) =>
                    setForm((f) => ({
                      ...f,
                      provider: e.target.value as DNSZoneProvider,
                      secret: "",
                      clearSecret: false,
                    }))
                  }
                  className={inputClass}
                >
                  {PROVIDER_OPTIONS.map((p) => (
                    <option key={p.value} value={p.value}>
                      {p.label}
                    </option>
                  ))}
                </select>
              </Field>
              <Field id={`${id}-network`} label="Network scope">
                <select
                  id={`${id}-network`}
                  value={form.networkId}
                  onChange={(e) => set("networkId", e.target.value)}
                  className={inputClass}
                >
                  <option value="">Global (all networks)</option>
                  {scopeUnlisted && (
                    <option value={form.networkId}>
                      {networksLoading ? "Loading network…" : "Unknown network"}
                    </option>
                  )}
                  {networks.map((n) => (
                    <option key={n.id} value={n.id}>
                      {n.name ? `${n.name} (${n.cidr ?? ""})` : n.cidr}
                      {!n.is_active && " – inactive"}
                    </option>
                  ))}
                </select>
              </Field>
            </div>

            {/* Provider settings */}
            {azure ? (
              <fieldset className="space-y-3 rounded border border-border/60 p-3">
                <legend className="px-1 text-[11px] uppercase tracking-wide text-text-muted">
                  Azure service principal
                </legend>
                <div className="grid grid-cols-2 gap-3">
                  <Field id={`${id}-tenant`} label="Tenant ID">
                    <input
                      id={`${id}-tenant`}
                      type="text"
                      value={form.tenantId}
                      onChange={(e) => set("tenantId", e.target.value)}
                      className={cn(inputClass, "font-mono")}
                    />
                  </Field>
                  <Field id={`${id}-client`} label="Client ID">
                    <input
                      id={`${id}-client`}
                      type="text"
                      value={form.clientId}
                      onChange={(e) => set("clientId", e.target.value)}
                      className={cn(inputClass, "font-mono")}
                    />
                  </Field>
                  <Field id={`${id}-subscription`} label="Subscription ID">
                    <input
                      id={`${id}-subscription`}
                      type="text"
                      value={form.subscriptionId}
                      onChange={(e) => set("subscriptionId", e.target.value)}
                      className={cn(inputClass, "font-mono")}
                    />
                  </Field>
                  <Field id={`${id}-rg`} label="Resource group">
                    <input
                      id={`${id}-rg`}
                      type="text"
                      value={form.resourceGroup}
                      onChange={(e) => set("resourceGroup", e.target.value)}
                      className={inputClass}
                    />
                  </Field>
                </div>
                <Field id={`${id}-secret`} label={secretLabel} hint={secretHint}>
                  <input
                    id={`${id}-secret`}
                    type="password"
                    autoComplete="new-password"
                    value={form.secret}
                    onChange={(e) => set("secret", e.target.value)}
                    aria-describedby={`${id}-secret-hint`}
                    className={cn(inputClass, "font-mono")}
                  />
                </Field>
              </fieldset>
            ) : (
              <fieldset className="space-y-3 rounded border border-border/60 p-3">
                <legend className="px-1 text-[11px] uppercase tracking-wide text-text-muted">
                  Zone transfer
                </legend>
                <Field
                  id={`${id}-server`}
                  label="Server"
                  hint="The primary that allows transfers, as host or host:port (port 53 when omitted)."
                >
                  <input
                    id={`${id}-server`}
                    type="text"
                    value={form.server}
                    onChange={(e) => set("server", e.target.value)}
                    placeholder="ns1.home.lan:53"
                    aria-describedby={`${id}-server-hint`}
                    className={cn(inputClass, "font-mono")}
                  />
                </Field>
                <div className="grid grid-cols-2 gap-3">
                  <Field id={`${id}-tsig-name`} label="TSIG key name" optional>
                    <input
                      id={`${id}-tsig-name`}
                      type="text"
                      value={form.tsigName}
                      onChange={(e) => setTsigName(e.target.value)}
                      placeholder="xfr-key"
                      className={cn(inputClass, "font-mono")}
                    />
                  </Field>
                  <Field id={`${id}-tsig-alg`} label="TSIG algorithm">
                    <select
                      id={`${id}-tsig-alg`}
                      value={form.tsigAlgorithm}
                      onChange={(e) => set("tsigAlgorithm", e.target.value)}
                      disabled={!form.tsigName.trim()}
                      className={inputClass}
                    >
                      {TSIG_ALGORITHMS.map((a) => (
                        <option key={a} value={a}>
                          {a}
                        </option>
                      ))}
                    </select>
                  </Field>
                </div>
                {(form.tsigName.trim() !== "" || keepsStoredSecret) && (
                  <>
                    <Field id={`${id}-secret`} label={secretLabel} hint={secretHint}>
                      <input
                        id={`${id}-secret`}
                        type="password"
                        autoComplete="new-password"
                        value={form.secret}
                        disabled={form.clearSecret}
                        onChange={(e) => set("secret", e.target.value)}
                        aria-describedby={`${id}-secret-hint`}
                        className={cn(inputClass, "font-mono")}
                      />
                    </Field>
                    {keepsStoredSecret && (
                      <label className="flex items-center gap-2 text-xs text-text-secondary cursor-pointer select-none">
                        <input
                          type="checkbox"
                          checked={form.clearSecret}
                          disabled={form.secret !== "" || form.tsigName.trim() === ""}
                          onChange={(e) => set("clearSecret", e.target.checked)}
                          className="h-3.5 w-3.5 rounded border-border accent-accent"
                        />
                        Clear stored secret
                      </label>
                    )}
                  </>
                )}
              </fieldset>
            )}

            <div className="grid grid-cols-2 gap-3 items-end">
              <Field
                id={`${id}-interval`}
                label="Sync interval (minutes)"
                hint="0 syncs only when you ask."
              >
                <input
                  id={`${id}-interval`}
                  type="number"
                  min={0}
                  max={MAX_INTERVAL}
                  value={form.interval}
                  onChange={(e) => set("interval", e.target.value)}
                  aria-describedby={`${id}-interval-hint`}
                  className={inputClass}
                />
              </Field>
              <label className="flex items-center gap-2 pb-6 text-xs text-text-primary cursor-pointer select-none">
                <input
                  type="checkbox"
                  checked={form.enabled}
                  onChange={(e) => set("enabled", e.target.checked)}
                  className="h-3.5 w-3.5 rounded border-border accent-accent"
                />
                Enabled (periodic sync)
              </label>
            </div>

            {error && (
              <p
                role="alert"
                className="rounded border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger break-words"
              >
                {error}
              </p>
            )}
          </div>

          <div className="flex items-center justify-end gap-2 px-5 py-3 border-t border-border shrink-0">
            <Button type="button" variant="secondary" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" loading={isPending} disabled={overLimit(form.name, MAX_NAME_LENGTH)}>
              {isEdit ? "Save changes" : "Add zone"}
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}
