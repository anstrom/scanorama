import { useClientPagination } from "../../hooks/use-pagination";
import { useRef, useState } from "react";
import {
  AlertCircle,
  Copy,
  Link2,
  Plus,
  Trash2,
  FlaskConical,
  ChevronDown,
  ChevronRight,
  CheckCircle,
  XCircle,
} from "lucide-react";
import { PaginationBar, Skeleton } from "../../components";
import { cn, formatRelativeTime } from "../../lib/utils";
import { ConfirmAction } from "../../components/confirm-action";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import {
  useWebhooks,
  useCreateWebhook,
  useUpdateWebhook,
  useDeleteWebhook,
  useTestWebhook,
  describeTestFailure,
  WEBHOOK_TEST_HINT,
  useDeliveryLogs,
  type WebhookEndpoint,
  type WebhookDeliveryLog,
} from "../../api/hooks/use-webhooks";

// ── Webhooks ──────────────────────────────────────────────────────

const WEBHOOK_EVENTS = [
  { value: "host.online", label: "Host Online" },
  { value: "host.offline", label: "Host Offline" },
  { value: "scan.started", label: "Scan Started" },
  { value: "scan.completed", label: "Scan Completed" },
  { value: "discovery.completed", label: "Discovery Completed" },
] as const;

function statusCodeClass(code: number | null): string {
  if (code === null) return "text-text-muted";
  if (code >= 200 && code < 300) return "text-success";
  return "text-danger";
}

function DeliveryLogsPanel({ endpointId }: { endpointId: string }) {
  const { data: logs = [], isLoading, isError } = useDeliveryLogs(endpointId);

  if (isError) {
    return (
      <div className="px-4 py-3">
        <p className="text-xs text-danger">Failed to load delivery logs.</p>
      </div>
    );
  }

  if (isLoading) {
    return (
      <div className="p-3 space-y-2">
        {[1, 2, 3].map((i) => (
          <Skeleton key={i} className="h-4 w-full" />
        ))}
      </div>
    );
  }

  if (logs.length === 0) {
    return (
      <div className="px-4 py-3 text-xs text-text-muted">
        No delivery logs yet.
      </div>
    );
  }

  return (
    <div className="overflow-x-auto">
      <table className="w-full text-xs">
        <thead>
          <tr className="border-b border-border/40">
            {["Event", "Status", "Attempts", "Delivered", "Error"].map((h) => (
              <th
                key={h}
                className="text-left px-4 py-2 text-[10px] uppercase tracking-wide text-text-muted font-medium whitespace-nowrap"
              >
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {(logs as WebhookDeliveryLog[]).map((log) => (
            <tr key={log.id} className="border-b border-border/20 last:border-0">
              <td className="px-4 py-2 font-mono text-text-secondary whitespace-nowrap">
                {log.event_type}
              </td>
              <td className={cn("px-4 py-2 font-mono whitespace-nowrap", statusCodeClass(log.status_code))}>
                {log.status_code ?? "—"}
              </td>
              <td className="px-4 py-2 text-text-muted">{log.attempt_count}</td>
              <td className="px-4 py-2 text-text-muted whitespace-nowrap">
                {log.delivered_at ? formatRelativeTime(log.delivered_at) : "—"}
              </td>
              <td className="px-4 py-2 text-text-muted truncate max-w-xs">
                {log.last_error ?? "—"}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function WebhookRow({
  endpoint,
  expanded,
  onToggleExpand,
}: {
  endpoint: WebhookEndpoint;
  expanded: boolean;
  onToggleExpand: () => void;
}) {
  const { toast } = useToast();
  const { mutateAsync: updateWebhook, isPending: updatePending } = useUpdateWebhook();
  const { mutateAsync: deleteWebhook, isPending: deletePending } = useDeleteWebhook();
  const { mutateAsync: testWebhook, isPending: testPending } = useTestWebhook();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [testError, setTestError] = useState<string | null>(null);

  async function handleToggleEnabled() {
    try {
      await updateWebhook({ id: endpoint.id, body: { enabled: !endpoint.enabled } });
    } catch {
      toast.error("Failed to update webhook.");
    }
  }

  async function handleDelete() {
    try {
      await deleteWebhook(endpoint.id);
      toast.success("Webhook deleted.");
    } catch {
      toast.error("Failed to delete webhook.");
    } finally {
      setConfirmDelete(false);
    }
  }

  async function handleTest() {
    try {
      await testWebhook(endpoint.id);
      setTestError(null);
      toast.success("Test delivery sent successfully.");
    } catch (err) {
      const msg = describeTestFailure(err);
      setTestError(msg);
      toast.error(msg);
    }
  }

  return (
    <>
      <tr
        className="border-b border-border last:border-0 hover:bg-surface-raised/30 transition-colors"
      >
        <td className="px-4 py-3">
          <button
            type="button"
            onClick={onToggleExpand}
            className="flex items-center gap-1 text-text-primary hover:text-text-primary"
          >
            {expanded ? (
              <ChevronDown className="h-3 w-3 text-text-muted shrink-0" />
            ) : (
              <ChevronRight className="h-3 w-3 text-text-muted shrink-0" />
            )}
            <span className="font-mono text-xs truncate max-w-xs">{endpoint.url}</span>
          </button>
        </td>
        <td className="px-4 py-3">
          <div className="flex flex-wrap gap-1">
            {endpoint.events.map((e) => (
              <span
                key={e}
                className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium bg-accent/10 text-accent"
              >
                {e}
              </span>
            ))}
          </div>
        </td>
        <td className="px-4 py-3">
          {endpoint.enabled ? (
            <span className="inline-flex items-center gap-1 text-success text-xs">
              <CheckCircle className="h-3 w-3" />
              Enabled
            </span>
          ) : (
            <span className="inline-flex items-center gap-1 text-text-muted text-xs">
              <XCircle className="h-3 w-3" />
              Disabled
            </span>
          )}
        </td>
        <td className="px-4 py-3 text-xs text-text-muted whitespace-nowrap">
          {formatRelativeTime(endpoint.created_at)}
        </td>
        <td className="px-4 py-3">
          {confirmDelete ? (
            <ConfirmAction
              question={`Delete webhook for ${endpoint.url}?`}
              pending={deletePending}
              onCancel={() => setConfirmDelete(false)}
              onConfirm={() => void handleDelete()}
            />
          ) : (
            <div className="flex items-center gap-1">
              <Button
                variant="secondary"
                onClick={() => void handleToggleEnabled()}
                loading={updatePending}
                className="text-[10px] h-6 px-2"
              >
                {endpoint.enabled ? "Disable" : "Enable"}
              </Button>
              {/* Browsers show no title on a disabled button, so the span
                  carries it. The API refuses a test delivery to a disabled
                  webhook (409). */}
              <span
                title={
                  endpoint.enabled
                    ? WEBHOOK_TEST_HINT
                    : "Enable this webhook to send a test delivery"
                }
              >
                <Button
                  variant="secondary"
                  onClick={() => void handleTest()}
                  loading={testPending}
                  disabled={!endpoint.enabled}
                  icon={<FlaskConical className="h-3 w-3" />}
                  className="text-[10px] h-6 px-2"
                >
                  Test
                </Button>
              </span>
              <Button
                variant="ghost"
                onClick={() => setConfirmDelete(true)}
                icon={<Trash2 className="h-3 w-3" />}
                className="text-[10px] h-6 px-2 text-danger hover:text-danger hover:bg-danger/10"
              >
                Delete
              </Button>
            </div>
          )}
          {testError && (
            <p role="alert" className="mt-1 max-w-xs break-words text-[10px] text-danger">
              {testError}
            </p>
          )}
        </td>
      </tr>
      {expanded && (
        <tr className="bg-surface-raised/20 border-b border-border">
          <td colSpan={5} className="px-0 py-0">
            <div className="border-t border-border/40">
              <div className="px-4 py-2 text-[10px] uppercase tracking-wide text-text-muted font-medium">
                Delivery Logs (last 50)
              </div>
              <DeliveryLogsPanel endpointId={endpoint.id} />
            </div>
          </td>
        </tr>
      )}
    </>
  );
}

/**
 * Shows the secret the server generated for a new webhook. Only the create
 * response carries it, so it cannot be read again after this is closed.
 */
function GeneratedSecret({ secret, onClose }: { secret: string; onClose: () => void }) {
  const { toast } = useToast();
  const inputRef = useRef<HTMLInputElement>(null);

  async function handleCopy() {
    if (await copyFrom(inputRef.current, secret)) {
      toast.success("Secret copied.");
    } else {
      toast.error("Could not copy the secret. Select it and copy it yourself.");
    }
  }

  return (
    <div
      className="border-t border-border bg-surface-raised/20 px-4 py-4 space-y-3"
      data-unsaved-draft
      data-leave-message="The webhook's signing secret is shown only here. Copy it before you leave."
    >
      <p role="status" className="text-xs text-text-secondary">
        Webhook created. Copy its signing secret now: it is not shown again, and the receiver
        needs it to verify deliveries.
      </p>
      <div className="flex items-center gap-2">
        <input
          ref={inputRef}
          type="text"
          readOnly
          value={secret}
          aria-label="Webhook secret"
          onFocus={(e) => e.target.select()}
          className={cn(
            "flex-1 min-w-0 px-2 py-1.5 text-xs font-mono rounded border border-border",
            "bg-surface text-text-primary",
            "focus:outline-none focus:ring-1 focus:ring-border",
          )}
        />
        <Button
          variant="secondary"
          onClick={() => void handleCopy()}
          icon={<Copy className="h-3 w-3" />}
        >
          Copy
        </Button>
        <Button onClick={onClose}>Done</Button>
      </div>
    </div>
  );
}

/** Copies text shown in an input; reports whether it worked. */
async function copyFrom(input: HTMLInputElement | null, text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    // Browsers offer the Clipboard API only over HTTPS and on localhost;
    // copying the selected text also works over plain HTTP.
    input?.select();
    return document.execCommand?.("copy") ?? false;
  }
}

function AddWebhookForm({ onClose }: { onClose: () => void }) {
  const { toast } = useToast();
  const [url, setUrl] = useState("");
  const [secret, setSecret] = useState("");
  const [selectedEvents, setSelectedEvents] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [generatedSecret, setGeneratedSecret] = useState<string | null>(null);
  const { mutateAsync: createWebhook, isPending } = useCreateWebhook();

  function toggleEvent(value: string) {
    setSelectedEvents((prev) =>
      prev.includes(value) ? prev.filter((e) => e !== value) : [...prev, value],
    );
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    if (!url.trim()) {
      setError("URL is required.");
      return;
    }
    if (selectedEvents.length === 0) {
      setError("Select at least one event type.");
      return;
    }
    try {
      const ownSecret = secret.trim() || undefined;
      const created = await createWebhook({ url: url.trim(), secret: ownSecret, events: selectedEvents });
      if (!ownSecret && created?.secret) {
        setGeneratedSecret(created.secret);
        return;
      }
      toast.success("Webhook created.");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to create webhook.");
    }
  }

  // Also while the request runs: its answer may carry a generated secret.
  const hasDraft = isPending || url !== "" || secret !== "" || selectedEvents.length > 0;

  if (generatedSecret) {
    return <GeneratedSecret secret={generatedSecret} onClose={onClose} />;
  }

  return (
    <div
      className="border-t border-border bg-surface-raised/20 px-4 py-4"
      data-unsaved-draft={hasDraft || undefined}
      data-leave-message={
        isPending
          ? "The webhook is being created. If you leave now, you will not see its signing secret."
          : "The new webhook is not saved yet and will be lost."
      }
    >
      <form onSubmit={(e) => void handleSubmit(e)} className="space-y-3">
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="block text-[10px] uppercase tracking-wide text-text-muted mb-1">
              URL <span className="text-danger">*</span>
            </label>
            <input
              type="url"
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://example.com/webhook"
              className={cn(
                "w-full px-2 py-1.5 text-xs rounded border border-border",
                "bg-surface text-text-primary placeholder:text-text-muted",
                "focus:outline-none focus:ring-1 focus:ring-border",
              )}
            />
          </div>
          <div>
            <label className="block text-[10px] uppercase tracking-wide text-text-muted mb-1">
              Secret (optional, auto-generated if empty)
            </label>
            <input
              type="text"
              value={secret}
              onChange={(e) => setSecret(e.target.value)}
              placeholder="Leave blank to auto-generate"
              className={cn(
                "w-full px-2 py-1.5 text-xs rounded border border-border",
                "bg-surface text-text-primary placeholder:text-text-muted",
                "focus:outline-none focus:ring-1 focus:ring-border",
              )}
            />
          </div>
        </div>

        <div>
          <label className="block text-[10px] uppercase tracking-wide text-text-muted mb-1.5">
            Events <span className="text-danger">*</span>
          </label>
          <div className="flex flex-wrap gap-2">
            {WEBHOOK_EVENTS.map(({ value, label }) => (
              <label key={value} className="flex items-center gap-1.5 cursor-pointer">
                <input
                  type="checkbox"
                  checked={selectedEvents.includes(value)}
                  onChange={() => toggleEvent(value)}
                  className="h-3 w-3 rounded border-border"
                />
                <span className="text-xs text-text-secondary">{label}</span>
              </label>
            ))}
          </div>
          <p className="mt-1.5 text-[10px] text-text-muted">
            Each delivery is a signed JSON POST of {"{type, payload, fired_at}"}; the payload matches the
            live activity message. Scan Completed and Discovery Completed also fire when a job fails
            (status &quot;failed&quot; with an error). For scheduled per-host scans, scan_id is the queue
            job ID.
          </p>
        </div>

        {error && (
          <p className="text-xs text-danger flex items-center gap-1">
            <AlertCircle className="h-3 w-3 shrink-0" />
            {error}
          </p>
        )}

        <div className="flex items-center gap-2">
          <Button type="submit" loading={isPending} icon={<Plus className="h-3 w-3" />}>
            Create webhook
          </Button>
          {/* Closing while the request runs would drop the generated secret. */}
          <Button type="button" variant="secondary" onClick={onClose} disabled={isPending}>
            Cancel
          </Button>
        </div>
      </form>
    </div>
  );
}

export function WebhooksCard() {
  const { data: webhooks = [], isLoading, error } = useWebhooks();
  const { rows, pagination } = useClientPagination(webhooks);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [showAddForm, setShowAddForm] = useState(false);

  function toggleExpand(id: string) {
    setExpandedId((prev) => (prev === id ? null : id));
  }

  return (
    <div className="bg-surface rounded-lg border border-border overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex items-center gap-2">
        <Link2 className="h-4 w-4 text-text-muted" />
        <span className="text-xs font-medium text-text-primary">Webhooks</span>
        {!isLoading && (webhooks as WebhookEndpoint[]).length > 0 && (
          <span className="ml-auto text-[10px] text-text-muted">
            {(webhooks as WebhookEndpoint[]).length} endpoint
            {(webhooks as WebhookEndpoint[]).length !== 1 ? "s" : ""}
          </span>
        )}
        {!showAddForm && (
          <Button
            onClick={() => setShowAddForm(true)}
            icon={<Plus className="h-3 w-3" />}
            className={cn("text-[10px] h-6 px-2", !isLoading && (webhooks as WebhookEndpoint[]).length > 0 ? "" : "ml-auto")}
          >
            Add webhook
          </Button>
        )}
      </div>

      {showAddForm && <AddWebhookForm onClose={() => setShowAddForm(false)} />}

      {error ? (
        <div className="flex items-center gap-2 text-danger text-xs px-4 py-3">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span>Failed to load webhooks.</span>
        </div>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="border-b border-border">
                {["URL", "Events", "Status", "Created", "Actions"].map((col) => (
                  <th
                    key={col}
                    className="text-left px-4 py-2 text-[10px] uppercase tracking-wide text-text-muted font-medium whitespace-nowrap"
                  >
                    {col}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {isLoading &&
                [1, 2].map((i) => (
                  <tr key={i} className="border-b border-border last:border-0">
                    {[1, 2, 3, 4, 5].map((j) => (
                      <td key={j} className="px-4 py-3">
                        <Skeleton className="h-3 w-24" />
                      </td>
                    ))}
                  </tr>
                ))}

              {!isLoading &&
                rows.map((ep) => (
                  <WebhookRow
                    key={ep.id}
                    endpoint={ep}
                    expanded={expandedId === ep.id}
                    onToggleExpand={() => toggleExpand(ep.id)}
                  />
                ))}

              {!isLoading && (webhooks as WebhookEndpoint[]).length === 0 && !showAddForm && (
                <tr>
                  <td colSpan={5} className="px-4 py-8 text-center text-text-muted">
                    No webhook endpoints configured. Click{" "}
                    <button
                      type="button"
                      className="underline text-accent"
                      onClick={() => setShowAddForm(true)}
                    >
                      Add webhook
                    </button>{" "}
                    to get started.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
          {pagination && <PaginationBar {...pagination} />}
        </div>
      )}
    </div>
  );
}
