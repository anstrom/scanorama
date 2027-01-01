import type { ServicesSmartRunChange } from "../../api/generated";
import { cn } from "../../lib/utils";
import { SUMMARY_CLASS } from "./smart-scan-stage";

/** Changes under their label, in the order the API lists them. */
function byLabel(changes: ServicesSmartRunChange[]) {
  const groups = new Map<string, ServicesSmartRunChange[]>();
  for (const change of changes) {
    const label = change.label ?? "";
    groups.set(label, [...(groups.get(label) ?? []), change]);
  }
  return [...groups];
}

function ChangeValue({ change: { value, old_value: old } }: { change: ServicesSmartRunChange }) {
  if (!value) {
    return <><span className="font-semibold text-text-primary">Gone</span> <span className="text-text-muted">was {old}</span></>;
  }
  return (
    <>
      <span className={cn("font-semibold", old ? "text-success" : "text-map-new")}>{value}</span>{" "}
      <span className="text-text-muted">{old ? `was ${old}` : "new"}</span>
    </>
  );
}

function ChangeList({ changes, same = false }: { changes: ServicesSmartRunChange[]; same?: boolean }) {
  return (
    <dl className="mt-2 grid grid-cols-[minmax(0,7.5rem)_minmax(0,1fr)] gap-x-4 gap-y-1.5">
      {byLabel(changes).map(([label, group]) => (
        <div key={label} className="contents">
          <dt className="text-text-muted wrap-anywhere">{label}</dt>
          <dd className="space-y-0.5 wrap-anywhere">
            {group.map((change, i) => (
              <div key={i}>{same ? change.value : <ChangeValue change={change} />}</div>
            ))}
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** What an ended run changed and what stayed the same. Nothing when it compared nothing. */
export function SmartScanChanges({ changes, unchanged }: {
  changes: ServicesSmartRunChange[];
  unchanged: ServicesSmartRunChange[];
}) {
  if (changes.length === 0 && unchanged.length === 0) return null;
  return (
    <section aria-label="What changed" className="rounded-lg border border-border bg-background px-4 py-3">
      <h3 className="text-sm font-semibold text-text-primary">
        {changes.length === 0
          ? "Nothing changed"
          : `${changes.length} ${changes.length === 1 ? "thing" : "things"} changed`}
      </h3>
      {changes.length > 0 && <ChangeList changes={changes} />}
      {unchanged.length > 0 && (
        <details className="mt-2">
          <summary className={SUMMARY_CLASS}>{unchanged.length} stayed the same</summary>
          <ChangeList changes={unchanged} same />
        </details>
      )}
    </section>
  );
}
