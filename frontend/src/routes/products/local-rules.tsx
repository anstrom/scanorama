import { useId, useState } from "react";
import { ApiError } from "../../api/errors";
import { useHostRules, useLocalRules } from "../../api/hooks/use-local-rules";
import { useClientPagination } from "../../hooks/use-pagination";
import { Button, PaginationBar, Skeleton, useToast } from "../../components";
import { useCan } from "../../lib/permissions";
import { RuleDialog, type Change } from "./rule-dialog";
import { ruleError, ruleSaveNotice } from "./rule-errors";
import { Diagnostics, HostRules, RuleText } from "./rule-results";

function RulesForHost({ hostId, revision }: { hostId: string; revision: string }) {
  const { data, isLoading, error, refetch } = useHostRules(hostId, revision);
  if (isLoading) return <Skeleton className="h-12 w-full" />;
  if (error || !data) return (
    <div role="alert">
      {ruleError(error)}
      <Button variant="ghost" onClick={() => void refetch()}>Retry host lookup</Button>
    </div>
  );
  if (data.revision !== revision) return <p role="alert">The rules changed. Reload rules to see current matches.</p>;
  return <HostRules lookup={data} />;
}

export function LocalRules({ hostId }: { hostId?: string }) {
  const { data, error, isLoading, isFetching, refetch } = useLocalRules();
  const allowed = useCan("POST", "/local-rules/confirm");
  const [change, setChange] = useState<Change>();
  const headingId = useId();
  const { toast } = useToast();
  const { rows, pagination } = useClientPagination(data?.rules ?? []);
  if (isLoading) return <Skeleton className="h-16 w-full" />;
  const saveNotice = ruleSaveNotice({ failed: !!error, canSave: data?.can_save, allowed });
  const editLabel = saveNotice ? "Preview edit" : "Edit";
  const enableLabel = saveNotice ? "Preview enabling" : "Enable";
  const disableLabel = saveNotice ? "Preview disabling" : "Disable";
  return (
    <section aria-label="Local rules" className="space-y-3 rounded-lg border border-border bg-surface p-3 text-xs wrap-anywhere">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 id={headingId} tabIndex={-1} className="font-medium text-text-primary">Local rules</h3>
        <Button loading={isFetching} variant="secondary" onClick={() => void refetch()}>Reload rules</Button>
      </div>
      {error && <p role="alert">{error instanceof ApiError && error.status === 503
        ? "Could not open local rules. Check the local rules directory and reload rules."
        : ruleError(error)}</p>}
      {data && (
        <>
          <p>Local rules suggest products on this installation. Saved decisions take priority.</p>
          {hostId ? <RulesForHost hostId={hostId} revision={data.revision} /> : (
            <p>To draft a public contribution, open a host’s Products section and choose Contribute a rule.</p>
          )}
          <Diagnostics items={data.diagnostics} />
          {(error || data.diagnostics.some((d) => d.recovery)) && (
            <p>The last valid rules stay active if a file can’t load. Check the messages above.</p>
          )}
          {saveNotice && <p className="text-warning">{saveNotice}</p>}
          <div className="flex flex-wrap gap-2">
            <Button onClick={() => setChange({ action: "upsert" })}>
              {saveNotice ? "Preview new rule" : "New rule"}
            </Button>
            {data.rules.some((r) => !r.disabled) && (
              <Button variant="secondary" onClick={() => setChange({ action: "disable-all" })}>
                {saveNotice ? "Preview disabling all" : "Disable all"}
              </Button>
            )}
            {data.can_rollback && (
              <Button variant="secondary" onClick={() => setChange({ action: "rollback" })}>
                {saveNotice ? "Preview rollback" : "Roll back"}
              </Button>
            )}
          </div>
          {!data.rules.length && <p>No local rules yet.</p>}
          <ul className="divide-y divide-border">
            {rows.map((rule, i) => (
              <li key={`${rule.id}-${i}`} className="flex flex-wrap items-start gap-2 py-2">
                <details className="min-w-0 grow basis-48 space-y-2">
                  <summary className="cursor-pointer py-1 font-medium">
                    {rule.id} <span className="font-normal text-text-muted">· {rule.disabled ? "Disabled" : "Enabled"}</span>
                  </summary>
                  <RuleText rule={rule} />
                </details>
                <div className="flex flex-wrap gap-1">
                  <Button variant="ghost" aria-label={`${editLabel} ${rule.id}`}
                    onClick={() => setChange({ action: "upsert", rule, maker: !!rule.model_table })}>
                    {editLabel}
                  </Button>
                  {rule.model_table && (
                    <Button variant="ghost" aria-label={`${editLabel} as text ${rule.id}`}
                      onClick={() => setChange({ action: "upsert", rule })}>
                      {editLabel} as text
                    </Button>
                  )}
                  <Button variant="secondary" aria-label={`${rule.disabled ? enableLabel : disableLabel} ${rule.id}`}
                    onClick={() => setChange({ action: rule.disabled ? "enable" : "disable", rule_id: rule.id })}>
                    {rule.disabled ? enableLabel : disableLabel}
                  </Button>
                </div>
              </li>
            ))}
          </ul>
          {pagination && <PaginationBar {...pagination} />}
          {change && (
            <RuleDialog change={change} list={data} hostId={hostId} saveNotice={saveNotice}
              returnFocusTo={`[id="${headingId}"]`}
              reload={() => refetch({ throwOnError: true })} onClose={(saved) => {
                setChange(undefined);
                if (saved) toast.success("Local rules saved.");
              }} />
          )}
        </>
      )}
    </section>
  );
}
