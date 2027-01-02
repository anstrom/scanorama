import { useId, useRef, useState, type FormEvent } from "react";
import { Copy, KeyRound, Plus } from "lucide-react";
import { getErrorMessage } from "../../api/errors";
import type { HandlersManagedAPIKey, HandlersManagedAPIKeyRole, HandlersCreateAPIKeyRequest } from "../../api/generated";
import { useAPIKeys, useAPIKeyActions } from "../../api/hooks/use-api-keys";
import { Skeleton } from "../../components";
import { Button } from "../../components/button";
import { ConfirmAction } from "../../components/confirm-action";
import { useToast } from "../../components/toast-provider";
import { cn } from "../../lib/utils";

const ROLES = {
  readonly: { label: "Read-only", description: "View inventory, scans, profiles, networks, DNS zones, schedules, and server settings, and preview catalog contributions and local rules." },
  operator: { label: "Operator", description: "Read inventory and settings, run and stop scans and discovery, manage schedules, edit scan profiles, and sync DNS zones." },
  admin: { label: "Admin", description: "Manage the server, including settings, webhooks, alert rules, sessions, SNMP credentials, and API keys." },
} as const;

const ROLE_OPTIONS = Object.keys(ROLES) as HandlersManagedAPIKeyRole[];
const FIELD = "w-full rounded border border-border bg-surface px-2.5 py-2 text-sm text-text-primary focus:outline-none focus:ring-2 focus:ring-accent/50";
const PANEL = "space-y-3 border-b border-border bg-surface-raised/30 px-4 py-4";

function showDate(value?: string, empty = "Never") {
  if (!value) return empty;
  return new Date(value).toLocaleDateString(undefined, { dateStyle: "medium" });
}

function KeyForm({ entry, onCancel, onSave }: {
  entry?: HandlersManagedAPIKey;
  onCancel: () => void;
  onSave: (body: HandlersCreateAPIKeyRequest) => Promise<void>;
}) {
  const roleId = useId();
  const hint = `${roleId}-hint`;
  const [name, setName] = useState(entry?.name ?? "");
  const [role, setRole] = useState(entry?.role ?? "readonly");
  const [notes, setNotes] = useState(entry?.notes ?? "");
  const [expiration, setExpiration] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const changed = name.trim() !== (entry?.name.trim() ?? "") || role !== (entry?.role ?? "readonly") ||
    notes !== (entry?.notes ?? "") || expiration !== "";

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || !name.trim()) return;
    const expires = expiration ? new Date(expiration) : undefined;
    if (expires && (!Number.isFinite(expires.getTime()) || expires.getTime() <= Date.now())) {
      setError("Choose an expiration in the future.");
      return;
    }
    setPending(true);
    setError("");
    try {
      await onSave({ name: name.trim(), role, notes, ...(expires ? { expires_at: expires.toISOString() } : {}) });
    } catch (err) {
      setError(getErrorMessage(err, "Could not save the API key."));
    } finally {
      setPending(false);
    }
  }

  return (
    <form
      onSubmit={(event) => void handleSubmit(event)}
      className={PANEL}
      data-unsaved-draft={changed || pending ? "" : undefined}
      data-leave-message={pending && !entry ? "Your key is being created. Stay to see it when it’s ready." : undefined}
    >
      <h3 className="text-sm font-medium text-text-primary">{entry ? `Edit ${entry.name}` : "New API key"}</h3>
      <fieldset disabled={pending} className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-2">
          <label className="block space-y-1 text-xs font-medium text-text-secondary">
            <span>Name</span>
            <input className={FIELD} required maxLength={255} value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <div className="space-y-1 text-xs font-medium text-text-secondary">
            <label htmlFor={roleId} className="block">Role</label>
            <select id={roleId} className={FIELD} value={role} aria-describedby={hint} onChange={(e) => setRole(e.target.value as HandlersManagedAPIKeyRole)}>
              {ROLE_OPTIONS.map((option) => <option key={option} value={option}>{ROLES[option].label}</option>)}
            </select>
            <p id={hint} className="font-normal text-text-muted">{ROLES[role].description}</p>
          </div>
        </div>
        {!entry && (
          <label className="block space-y-1 text-xs font-medium text-text-secondary sm:max-w-xs">
            <span>Expires (optional)</span>
            <input type="datetime-local" className={FIELD} value={expiration} onChange={(e) => setExpiration(e.target.value)} />
          </label>
        )}
        <label className="block space-y-1 text-xs font-medium text-text-secondary">
          <span>Notes (optional)</span>
          <textarea rows={2} className={FIELD} value={notes} onChange={(e) => setNotes(e.target.value)} />
        </label>
      </fieldset>
      {error && <p className="text-xs text-danger" role="alert">{error}</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="secondary" disabled={pending} onClick={onCancel}>Cancel</Button>
        <Button type="submit" disabled={!name.trim() || !changed} loading={pending}>{entry ? "Save changes" : "Create key"}</Button>
      </div>
    </form>
  );
}

function NewKey({ value, onClose }: { value: string; onClose: () => void }) {
  const { toast } = useToast();
  const field = useRef<HTMLInputElement>(null);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      field.current?.select();
      if (!document.execCommand?.("copy")) {
        toast.error("Could not copy the key. Copy the selected text manually.");
        return;
      }
    }
    toast.success("API key copied.");
  }

  return (
    <div className={PANEL} data-unsaved-draft data-leave-message="Copy the API key before you leave. It is shown only once.">
      <p role="status" className="text-sm font-medium text-text-primary">API key created</p>
      <p className="text-xs text-text-secondary">Copy the key now and store it somewhere safe. It is shown only once.</p>
      <div className="flex flex-wrap items-center gap-2">
        <input ref={field} readOnly value={value} aria-label="New API key" onFocus={(e) => e.currentTarget.select()}
          className={cn(FIELD, "min-w-0 flex-1 basis-full font-mono sm:basis-auto")} />
        <Button variant="secondary" onClick={() => void copy()} icon={<Copy className="size-3.5" />}>Copy</Button>
        <Button onClick={onClose}>Done</Button>
      </div>
    </div>
  );
}

function KeyRow({ entry, canWrite, onEdit, onRevoke }: {
  entry: HandlersManagedAPIKey;
  canWrite: boolean;
  onEdit: () => void;
  onRevoke: () => Promise<void>;
}) {
  const [confirm, setConfirm] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const active = entry.state === "Active";

  async function revoke() {
    setPending(true);
    setError("");
    try {
      await onRevoke();
      setConfirm(false);
    } catch (err) {
      setError(getErrorMessage(err, "Could not revoke the API key."));
    } finally {
      setPending(false);
    }
  }

  return (
    <li className="space-y-3 px-4 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="text-sm font-medium text-text-primary wrap-anywhere">{entry.name}</h3>
          <code className="text-xs text-text-muted">{entry.key_prefix}</code>
        </div>
        <div className="flex items-center gap-2 text-xs">
          <span className="rounded bg-surface-raised px-2 py-1 text-text-secondary">{ROLES[entry.role].label}</span>
          <span className={cn("rounded px-2 py-1", active ? "bg-success/10 text-success" : "bg-surface-raised text-text-muted")}>
            {entry.state}
          </span>
        </div>
      </div>
      <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-xs sm:grid-cols-3">
        {[
          ["Created", showDate(entry.created_at)],
          ["Last used", showDate(entry.last_used_at)],
          ["Expires", showDate(entry.expires_at, "No expiration")],
        ].map(([label, value]) => (
          <div key={label}>
            <dt className="text-text-muted">{label}</dt>
            <dd className="mt-0.5 text-text-secondary">{value}</dd>
          </div>
        ))}
      </dl>
      {entry.notes && <p className="whitespace-pre-wrap wrap-anywhere text-xs text-text-secondary">{entry.notes}</p>}
      {canWrite && (
        <div className="flex flex-wrap justify-end gap-2">
          {confirm ? (
            <ConfirmAction
              question={`Revoke ${entry.name}? Its sessions will end.`}
              pending={pending}
              onCancel={() => { setConfirm(false); setError(""); }}
              onConfirm={() => void revoke()}
            />
          ) : (
            <>
              <Button variant="secondary" onClick={onEdit} aria-label={`Edit ${entry.name}`}>Edit</Button>
              {entry.state !== "Revoked" && (
                <Button variant="secondary" onClick={() => setConfirm(true)} aria-label={`Revoke ${entry.name}`}>Revoke</Button>
              )}
            </>
          )}
        </div>
      )}
      {error && <p className="text-xs text-danger" role="alert">{error}</p>}
    </li>
  );
}

export function APIKeysCard({ canWrite, signingOut }: { canWrite: boolean; signingOut: boolean }) {
  const { data, isLoading, isError, refetch } = useAPIKeys();
  const actions = useAPIKeyActions();
  const [editing, setEditing] = useState<"new" | HandlersManagedAPIKey>();
  const [newKey, setNewKey] = useState<string>();
  const keys = data?.keys ?? [];
  const configCount = data?.config_key_count ?? 0;

  async function save(body: HandlersCreateAPIKeyRequest) {
    if (editing === "new") {
      setNewKey(await actions.create(body));
    } else if (editing) {
      await actions.update(editing.id, {
        ...(body.name !== editing.name.trim() && { name: body.name }),
        ...(body.role !== editing.role && { role: body.role }),
        ...((body.notes ?? "") !== (editing.notes ?? "") && { notes: body.notes }),
      });
    }
    setEditing(undefined);
  }

  return (
    <section className="overflow-hidden rounded-lg border border-border bg-surface" aria-label="API keys">
      <header className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-4 py-3">
        <div className="flex min-w-0 items-center gap-3">
          <KeyRound aria-hidden="true" className="size-4 shrink-0 text-text-muted" />
          <div>
            <h2 className="text-sm font-medium text-text-primary">Database keys</h2>
            {configCount > 0 && (
              <p className="mt-0.5 text-xs text-text-muted">
                {configCount === 1 ? "1 key in the config file has" : `${configCount} keys in the config file have`} admin access.
              </p>
            )}
          </div>
        </div>
        {canWrite && (
          <Button disabled={Boolean(editing || newKey)} icon={<Plus className="size-3.5" />} onClick={() => setEditing("new")}>
            Create key
          </Button>
        )}
      </header>
      {!canWrite && !signingOut && (
        <p className="border-b border-border px-4 py-3 text-xs text-text-secondary">Enable sign-in to create, edit, or revoke API keys.</p>
      )}
      {canWrite && editing && (
        <KeyForm key={editing === "new" ? "new" : editing.id} entry={editing === "new" ? undefined : editing}
          onCancel={() => setEditing(undefined)} onSave={save} />
      )}
      {canWrite && newKey && <NewKey value={newKey} onClose={() => setNewKey(undefined)} />}
      {isLoading ? (
        <div className="space-y-3 px-4 py-4" aria-label="Loading API keys">
          <Skeleton className="h-4 w-40" />
          <Skeleton className="h-4 w-60 max-w-full" />
        </div>
      ) : isError ? (
        <div className="flex flex-wrap items-center gap-2 px-4 py-4">
          <p role="alert" className="text-xs text-danger">Could not load API keys.</p>
          <Button variant="secondary" onClick={() => void refetch()}>Retry</Button>
        </div>
      ) : (
        <>
          {keys.length > 0 ? (
            <ul className="divide-y divide-border">
              {keys.map((entry) => (
                <KeyRow key={entry.id} entry={entry} canWrite={canWrite && !editing && !newKey}
                  onEdit={() => setEditing(entry)} onRevoke={() => actions.revoke(entry.id)} />
              ))}
            </ul>
          ) : (
            <p className="px-4 py-5 text-sm text-text-muted">No API keys in the database yet.</p>
          )}
        </>
      )}
    </section>
  );
}
