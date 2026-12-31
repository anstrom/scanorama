import { useRef, useState } from "react";
import {
  useRuleContribution, type ContributionReport, type ContributionRequest,
} from "../../api/hooks/use-rule-contribution";
import { Button } from "../../components";
import { controlStyles } from "../../lib/table-styles";
import { cn } from "../../lib/utils";
import { ruleError } from "./rule-errors";

function PublicDraft({ draft }: { draft: NonNullable<ContributionReport["export"]> }) {
  const [message, setMessage] = useState("");
  async function copy() {
    try {
      await navigator.clipboard.writeText(JSON.stringify(draft, null, 2));
      setMessage("Public draft copied.");
    } catch {
      setMessage("Could not copy the draft. Check clipboard access.");
    }
  }
  return (
    <div className="space-y-2 rounded border border-border p-2">
      <h4 className="font-medium text-text-primary">Public draft</h4>
      <p>Review every change for private details before sharing.</p>
      <p>Destination · {draft.destination}</p>
      <p>Commit · {draft.commit_message}</p>
      <p>Pull request · {draft.patch.pr_title}</p>
      <p className="whitespace-pre-wrap">{draft.patch.pr_body}</p>
      <pre tabIndex={0} aria-label="Proposed changes"
        className="max-h-72 overflow-auto rounded bg-surface-raised p-2">{draft.diff}</pre>
      <details>
        <summary className="cursor-pointer text-accent">How to contribute</summary>
        <p>{draft.instructions}</p>
      </details>
      <Button onClick={() => void copy()}>Copy public draft</Button>
      {message && <p role="status">{message}</p>}
    </div>
  );
}

function Report({ report, acknowledge }: {
  report: ContributionReport;
  acknowledge: () => void;
}) {
  const { local_names: names, impact } = report;
  return (
    <div className="space-y-2">
      <h4 className="font-medium text-text-primary">
        {report.decision.replaceAll("-", " ")} {report.product_id}
      </h4>
      <p>{report.reason}</p>
      {report.missing_evidence && <p>{report.missing_evidence}</p>}
      <p>{report.privacy}</p>
      {!!names?.length && (
        <div className="space-y-2 rounded border border-warning/30 bg-warning/10 p-2">
          <p>These names also appear on your network. They will become public if you share the draft.</p>
          <ul className="list-inside list-disc whitespace-pre-wrap font-medium">
            {names.map((name, i) => <li key={i}>{name}</li>)}
          </ul>
          {!report.export && (
            <Button onClick={acknowledge}>I confirm these names are public</Button>
          )}
        </div>
      )}
      {impact && (
        <div>
          <p>Local impact across {impact.evaluated} hosts</p>
          <p>Changes to this host · {impact.target_changes}</p>
          <p>Other changes · {impact.unrelated_changes}</p>
          <p>Saved decisions affected · {impact.user_decided_affected}</p>
          {impact.warnings.map((warning, i) => <p key={i}>{warning}</p>)}
        </div>
      )}
      {report.export && <PublicDraft draft={report.export} />}
    </div>
  );
}

export function Contribution({ hostId }: { hostId: string }) {
  const preview = useRuleContribution();
  const submitting = useRef(false);
  const announcement = useRef<HTMLParagraphElement>(null);
  const [kind, setKind] = useState<ContributionRequest["kind"]>("hardware");
  const [vendor, setVendor] = useState("");
  const [product, setProduct] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [report, setReport] = useState<ContributionReport>();
  const [failure, setFailure] = useState("");
  const field = cn(controlStyles.field, "block w-full");

  function reset() {
    setReport(undefined);
    setFailure("");
    setConfirmed(false);
  }

  async function submit(names?: string[]) {
    if (!confirmed || submitting.current) return;
    submitting.current = true;
    setReport(undefined);
    setFailure("");
    try {
      const result = await preview.mutateAsync({
        target: hostId, kind, vendor, product, confirmed_public_identity: true,
        ...(names && { acknowledged_names: names }),
      });
      const returned = result.local_names ?? [];
      const same = returned.length === (names?.length ?? 0) && returned.every((s, i) => s === names?.[i]);
      // Even if a response includes a draft, only expose it for the names just confirmed.
      setReport(same ? result : { ...result, export: undefined });
      if (names && !same) setFailure("The list of local names changed. Review it again or start a new preview.");
    } catch (error) {
      setFailure(ruleError(error));
    } finally {
      submitting.current = false;
    }
  }

  return (
    <section aria-label="Rule contribution" className="space-y-3 rounded border border-border p-3 text-xs wrap-anywhere">
      <p>Draft a public rule for this host. Nothing is published here. Enter only names used publicly by the vendor.</p>
      <form autoComplete="off" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
        <fieldset disabled={preview.isPending} className="space-y-2">
          <label className="block">Product kind
            <select value={kind} className={field} onChange={(e) => {
              reset();
              setKind(e.target.value as ContributionRequest["kind"]);
            }}>
              <option value="hardware">Hardware</option>
              <option value="os">OS</option>
              <option value="software">Software</option>
            </select>
          </label>
          <label className="block">Public vendor name
            <input required className={field} value={vendor} onChange={(e) => { reset(); setVendor(e.target.value); }} />
          </label>
          <label className="block">Public product name
            <input required className={field} value={product} onChange={(e) => { reset(); setProduct(e.target.value); }} />
          </label>
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={confirmed} onChange={(e) => { reset(); setConfirmed(e.target.checked); }} />
            I verified the product and vendor names are public.
          </label>
          <Button type="submit" loading={preview.isPending} disabled={!confirmed || !vendor.trim() || !product.trim()}>
            Preview contribution
          </Button>
        </fieldset>
      </form>
      {failure && <p role="alert" className="text-warning">{failure}</p>}
      <p ref={announcement} role="status" tabIndex={-1} className="sr-only focus:not-sr-only">
        {preview.isPending ? "Preparing preview." : report?.export ? "Public draft ready."
          : report?.local_names?.length ? "Review the public names." : report ? "Preview ready." : ""}
      </p>
      {report && <Report report={report} acknowledge={() => {
        announcement.current?.focus();
        void submit(report.local_names);
      }} />}
    </section>
  );
}
