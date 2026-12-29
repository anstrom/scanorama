import { useRef, useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight, Plus } from "lucide-react";
import { getErrorMessage } from "../../api/errors";
import { useProducts } from "../../api/hooks/use-products";
import {
  useDecideIdentity,
  useHostIdentities,
  useIdentityCatalog,
  type CatalogProduct,
  type CurrentIdentity,
  type HostIdentities,
  type IdentityVerdict,
  type LifecycleFinding,
} from "../../api/hooks/use-identities";
import { Button, Skeleton } from "../../components";
import { useToast } from "../../components/toast-provider";
import { Contribution } from "../products/contribution";
import { LocalRules } from "../products/local-rules";
import { useAuth } from "../../lib/auth";
import { useCan } from "../../lib/permissions";
import { cn, formatAbsoluteTime, formatRelativeTime } from "../../lib/utils";
import {
  conflictingConfirmations,
  describeActor,
  describeCode,
  describeLifecycle,
  describeReason,
  describeSource,
  endpointLabel,
  formatDay,
  lastReportedVersion,
  latestDecision,
  productName,
  splitFindings,
  splitIdentities,
  type LifecycleView,
} from "./identity-view";
import { DeviceModelForm } from "./device-model";
import { deviceSuggestion, detectionSourceLabel, modelHintSignals, type DeviceChoice } from "./model-choices";
import { DeviceEvidence } from "./device-evidence";
import { deviceEvidence } from "./observations";
import { productLabel } from "./product-label";
import type { HostWithDetails } from "./types";
import { ManualProductForm } from "./manual-product-form";
import { ProductMatch } from "./product-match";

const BADGE = "shrink-0 rounded px-1.5 py-0.5 text-[11px] font-medium";
const SMALL_BUTTON = "px-2 py-0.5 text-[11px]";

const STATES: Record<string, { label: string; className: string }> = {
  accepted: { label: "Accepted", className: "bg-success/15 text-success" },
  candidate: { label: "Candidate", className: "bg-info/15 text-info" },
  disputed: { label: "Disputed", className: "bg-warning/15 text-warning" },
};
const QUIET_STATE = "bg-text-muted/15 text-text-muted";

const LIFECYCLE_TONE: Record<LifecycleView["tone"], string> = {
  danger: "text-danger",
  success: "text-success",
  warning: "text-warning",
  muted: "text-text-secondary",
};

const VERDICT_TEXT: Record<IdentityVerdict, string> = {
  confirmed: "Confirmed",
  rejected: "Rejected",
  unknown: "Marked unsure",
  revoked: "Decision undone",
};

function Badge({ state }: { state: string }) {
  const known = STATES[state];
  return (
    <span className={cn(BADGE, known?.className ?? QUIET_STATE)}>
      {known?.label ?? describeCode(state)}
    </span>
  );
}

function Seen({ at }: { at: string }) {
  return (
    <time dateTime={at} title={formatAbsoluteTime(at)}>
      {formatRelativeTime(at)}
    </time>
  );
}

/** Hides secondary content, and mounts it only once opened. */
function Disclosure({
  label,
  children,
}: {
  label: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <div className="space-y-2">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="flex items-center gap-1 text-[11px] text-text-muted hover:text-text-primary"
      >
        <Chevron className="h-3 w-3" aria-hidden="true" />
        {label}
      </button>
      {open && children}
    </div>
  );
}

function FindingRow({
  finding,
  name,
}: {
  finding: LifecycleFinding;
  name: string;
}) {
  const event = finding.events?.at(-1);
  const open = finding.state === "open";
  const ended = formatDay(event?.assessment?.end_of_life);
  return (
    <li
      className={cn(
        "space-y-0.5 rounded border p-2",
        open
          ? "border-danger/30 bg-danger/5"
          : finding.state === "needs-review"
            ? "border-warning/30 bg-warning/5"
            : "border-border",
      )}
    >
      <div className="flex items-start justify-between gap-2">
        <p className="min-w-0 break-words font-medium text-text-primary">
          {name}
          {event?.version && (
            <span className="font-mono font-normal"> {event.version}</span>
          )}
        </p>
        <span
          className={cn(
            BADGE,
            open
              ? "bg-danger/15 text-danger"
              : finding.state === "needs-review"
                ? "bg-warning/15 text-warning"
                : QUIET_STATE,
          )}
        >
          {describeCode(finding.state)}
        </span>
      </div>
      <p>
        {[
          finding.milestone && describeCode(finding.milestone),
          event?.reason && describeReason(event.reason),
          open && ended && `End date ${ended}`,
        ]
          .filter(Boolean)
          .join(" · ")}
      </p>
      <p className="break-words text-[11px] text-text-muted">
        {endpointLabel(finding.subject)}
        {event && (
          <>
            {" · since "}
            <Seen at={event.at} />
          </>
        )}
      </p>
    </li>
  );
}

function Lifecycle({ identity }: { identity: CurrentIdentity }) {
  const view = describeLifecycle(identity.assessment);
  const checked = identity.assessment?.checked_at;
  // A conflict withholds the assessment, and the row already names it.
  const reason =
    identity.reason && identity.assessment?.reason === identity.reason
      ? undefined
      : view.reason;
  return (
    <div>
      <p
        className={LIFECYCLE_TONE[view.tone]}
        title={
          formatDay(checked) && `Checked ${formatAbsoluteTime(checked!)}`
        }
      >
        {view.label}
      </p>
      {(reason || view.basis) && (
        <p className="break-words text-[11px] text-text-muted">
          {[reason, view.basis].filter(Boolean).join(" · ")}
        </p>
      )}
    </div>
  );
}

function IdentityRow({
  identity,
  data,
  name,
  vendor,
  canDecide,
  busy,
  onDecide,
}: {
  identity: CurrentIdentity;
  data: HostIdentities;
  name: string;
  vendor?: string;
  canDecide: boolean;
  busy: boolean;
  onDecide: (verdict: IdentityVerdict, supersedes?: string) => void;
}) {
  const latest = latestDecision(identity, data.decisions, data.history);
  const active = latest?.verdict === "revoked" ? undefined : latest;
  const reported = lastReportedVersion(identity, data.history);
  // Only what is still thought to be there has a lifecycle worth reading.
  const relevant = !["rejected", "closed", "retracted"].includes(identity.state);
  // Withdrawn evidence supports no new decision, only undoing the old one.
  const verdicts: { verdict: IdentityVerdict; label: string }[] =
    identity.state === "retracted"
      ? []
      : [
          { verdict: "confirmed", label: "Confirm" },
          { verdict: "rejected", label: "Reject" },
          { verdict: "unknown", label: "Unsure" },
        ];
  const release = [
    identity.edition,
    identity.build && `build ${identity.build}`,
    identity.package_source && `from ${identity.package_source}`,
  ].filter(Boolean);

  return (
    <li
      aria-label={`${name}, ${endpointLabel(identity.subject)}`}
      className="space-y-1.5 py-2.5 first:pt-0 last:pb-0"
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="break-words font-medium text-text-primary">
            {name}
            {identity.version && (
              <span className="font-mono font-normal"> {identity.version}</span>
            )}
            {vendor && (
              <span className="text-[11px] font-normal text-text-muted">
                {" "}
                {vendor}
              </span>
            )}
          </p>
          <p className="break-words text-[11px] text-text-muted">
            {[
              endpointLabel(identity.subject),
              identity.kind === "os" ? "OS" : describeCode(identity.kind),
              identity.component && describeCode(identity.component),
              ...release,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
        <Badge state={identity.state} />
      </div>

      {identity.reason && (
        <p className="text-warning">{describeReason(identity.reason)}</p>
      )}
      {relevant && !identity.version && identity.kind !== "hardware" && (
        <p>
          Version unknown
          {reported && (
            <span className="text-text-muted">
              {" · last reported "}
              <span className="font-mono">{reported.version}</span>{" "}
              <Seen at={reported.observedAt} />
            </span>
          )}
        </p>
      )}
      {relevant && <Lifecycle identity={identity} />}

      <p className="break-words text-[11px] text-text-muted">
        Seen <Seen at={identity.observed_at} /> by {describeSource(identity.source)}
        {active && (
          <>
            {" · "}
            {VERDICT_TEXT[active.verdict]} by{" "}
            <span title={active.actor}>{describeActor(active.actor)}</span>{" "}
            <Seen at={active.decided_at} />
          </>
        )}
      </p>

      {canDecide && (
        <div className="flex flex-wrap gap-1.5">
          {verdicts
            // A dispute can need the same answer again for the new evidence.
            .filter(
              ({ verdict }) =>
                verdict !== active?.verdict ||
                (identity.state === "disputed" &&
                  active.basis_observation !== identity.observation_id),
            )
            .map(({ verdict, label }) => (
              <Button
                key={verdict}
                type="button"
                variant={verdict === "confirmed" ? "secondary" : "ghost"}
                className={SMALL_BUTTON}
                aria-label={`${label} ${name}`}
                disabled={busy}
                onClick={() => onDecide(verdict, latest?.id)}
              >
                {label}
              </Button>
            ))}
          {active && (
            <Button
              type="button"
              variant="ghost"
              className={SMALL_BUTTON}
              aria-label={`Undo decision on ${name}`}
              disabled={busy}
              onClick={() => onDecide("revoked", active.id)}
            >
              Undo
            </Button>
          )}
        </div>
      )}
    </li>
  );
}

function Identities({
  hostId,
  data,
  catalog,
  onDecided,
  hasDevice,
}: {
  hostId: string;
  data: HostIdentities;
  catalog?: CatalogProduct[];
  hasDevice: boolean;
  onDecided: (trigger: Element | null) => void;
}) {
  const { toast } = useToast();
  const canDecide = useCan("POST", `/hosts/${hostId}/identities/decisions`);
  const decide = useDecideIdentity(hostId);
  const { shown, dismissed } = splitIdentities(data.current);
  const groups = new Map<string, CurrentIdentity[]>();
  for (const identity of shown) {
    const label = identity.kind === "hardware" ? "Hardware"
      : identity.kind === "os" ? "Operating system"
      : identity.subject.port ? "Services" : "Software";
    const group = groups.get(label) ?? [];
    group.push(identity);
    groups.set(label, group);
  }
  const { active, settled } = splitFindings(data.findings);

  async function save(
    identity: Pick<CurrentIdentity, "observation_id" | "product" | "component">,
    verdict: IdentityVerdict,
    supersedes?: string,
  ) {
    const trigger = document.activeElement;
    try {
      await decide.mutateAsync({
        basis_observation: identity.observation_id,
        product: identity.product,
        component: identity.component,
        field: "identity",
        verdict,
        supersedes,
      });
    } catch (err) {
      toast.error(getErrorMessage(err, "Failed to save your decision."));
      return;
    }
    toast.success(
      `${productName(catalog, identity.product)}: ${VERDICT_TEXT[verdict].toLowerCase()}.`,
    );
    onDecided(trigger);
  }

  const findingRows = (findings: LifecycleFinding[]) =>
    findings.map((f) => (
      <FindingRow key={f.id} finding={f} name={productName(catalog, f.product)} />
    ));
  const identityRows = (identities: CurrentIdentity[]) =>
    identities.map((c) => (
      <IdentityRow
        key={c.id}
        identity={c}
        data={data}
        name={productName(catalog, c.product)}
        vendor={catalog?.find((p) => p.id === c.product)?.vendor}
        canDecide={canDecide}
        busy={decide.isPending}
        onDecide={(verdict, supersedes) => void save(c, verdict, supersedes)}
      />
    ));

  return (
    <>
      {active.length > 0 && (
        <ul aria-label="Lifecycle findings" className="space-y-1.5">
          {findingRows(active)}
        </ul>
      )}
      {conflictingConfirmations(data).map(({ decision, subject }) => {
        const name = productName(catalog, decision.product);
        return (
          <div key={decision.id} className="space-y-1 break-words text-warning">
            <p>Earlier confirmation of {name} conflicts with the current report on {endpointLabel(subject)}.</p>
            {canDecide && (
              <Button
                type="button"
                variant="ghost"
                className={SMALL_BUTTON}
                disabled={decide.isPending}
                onClick={() => void save({
                  product: decision.product,
                  component: decision.component,
                  observation_id: decision.basis_observation,
                }, "revoked", decision.id)}
              >
                Undo confirmation of {name}
              </Button>
            )}
          </div>
        );
      })}
      {shown.length > 0 ? (
        ["Hardware", "Operating system", "Services", "Software"].map((label) => {
          const rows = groups.get(label);
          return rows && (
            <div key={label} className="space-y-2 border-t border-border/60 pt-3">
              <h4 className="text-[11px] font-medium text-text-muted">{label}</h4>
              <ul aria-label={label} className="divide-y divide-border/50">{identityRows(rows)}</ul>
            </div>
          );
        })
      ) : !hasDevice && (
        <p className="text-text-muted">
          {data.current.length > 0
            ? "No current products."
            : "No product evidence yet. A scan that detects services can add some."}
        </p>
      )}
      {dismissed.length > 0 && (
        <Disclosure label={`Rejected or no longer seen (${dismissed.length})`}>
          <ul
            aria-label="Rejected or no longer seen"
            className="divide-y divide-border/50"
          >
            {identityRows(dismissed)}
          </ul>
        </Disclosure>
      )}
      {settled.length > 0 && (
        <Disclosure label={`Settled findings (${settled.length})`}>
          <ul aria-label="Settled findings" className="space-y-1.5">
            {findingRows(settled)}
          </ul>
        </Disclosure>
      )}
    </>
  );
}

type ProductsProps = { hostId: string; host?: HostWithDetails };

export function ProductsSection({ hostId, host }: ProductsProps) {
  // Keyed so an open form never carries to another host.
  return <HostProducts key={hostId} hostId={hostId} host={host} />;
}

function HostProducts({ hostId, host }: ProductsProps) {
  const { data, isLoading, isError } = useHostIdentities(hostId);
  const { data: catalog } = useIdentityCatalog(!!(data?.current.length || data?.findings.length));
  const { signedIn } = useAuth();
  const canAdd = useCan("POST", `/hosts/${hostId}/identities/manual`);
  const canSetDevice = useCan("PUT", `/hosts/${hostId}/product`);
  const summary = host?.products?.find((p) => p.kind === "device");
  const suggestionHost = host?.device_suggestions_disabled ? undefined : host;
  const { data: deviceCatalog } = useProducts(!!suggestionHost && !summary);
  const device = summary
    ? { id: summary.product_id, name: summary.name, model: summary.model, detectionSource: summary.detection_source }
    : suggestionHost && deviceSuggestion(suggestionHost, deviceCatalog?.products);
  const modelHints = suggestionHost && modelHintSignals(suggestionHost);
  const detected = detectionSourceLabel(device?.detectionSource);
  const observation = host && !device?.model && (!summary || detected) &&
    !host.products?.some((p) => p.kind === "hardware") ? deviceEvidence(host) : undefined;
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<DeviceChoice>();
  const heading = useRef<HTMLHeadingElement>(null);

  // The used control goes away, which would drop keyboard focus. Leave it
  // alone if the user has moved on to something else meanwhile.
  function keepFocus(trigger: Element | null) {
    const focused = document.activeElement;
    if (focused === document.body || focused === trigger) {
      heading.current?.focus({ preventScroll: true });
    }
  }

  return (
    <section className="space-y-3 text-xs text-text-secondary">
      <div className="flex items-center justify-between gap-2">
        <h3
          ref={heading}
          tabIndex={-1}
          className="font-medium text-text-primary focus:outline-none"
        >
          Products
        </h3>
        {canAdd && data && !adding && !editing && (
          <button
            type="button"
            onClick={() => setAdding(true)}
            className="flex items-center gap-1 text-[11px] text-text-muted transition-colors hover:text-text-primary"
          >
            <Plus className="h-3 w-3" aria-hidden="true" /> Add product
          </button>
        )}
      </div>
      {device && !editing && (
        <div className="flex items-center justify-between gap-2">
          <div className="min-w-0 wrap-anywhere">
            <p className="text-[11px] text-text-muted">{detected ?? (summary ? "Confirmed device" : "Suggested brand")}</p>
            <p className="font-medium text-text-primary">{summary ? productLabel(summary) : device.name}</p>
          </div>
          {canSetDevice && !adding && (
            <Button type="button" variant="secondary" className={SMALL_BUTTON} onClick={() => setEditing(device)}>
              {!device.model ? "Choose model" : detected ? "Override model" : "Edit model"}
            </Button>
          )}
        </div>
      )}
      {host?.issuer_organization && !editing && (
        <div className="space-y-1 text-[11px] text-text-muted">
          <p>Certificate issuer · {host.issuer_organization}</p>
          <p>Related brands · {host.related_brands?.join(", ")}</p>
        </div>
      )}
      {observation && !editing && <DeviceEvidence evidence={observation} />}
      {editing && canSetDevice && (
        <DeviceModelForm
          hostId={hostId}
          device={editing}
          modelHints={modelHints}
          onDone={() => {
            setEditing(undefined);
            heading.current?.focus({ preventScroll: true });
          }}
        />
      )}
      {adding && (
        <ManualProductForm
          hostId={hostId}
          onChooseDevice={canSetDevice ? (picked) => {
            setAdding(false);
            setEditing(detected && picked.id === device?.id ? device : picked);
          } : undefined}
          onDone={() => {
            setAdding(false);
            heading.current?.focus({ preventScroll: true });
          }}
        />
      )}
      {isLoading ? (
        <div role="status" aria-label="Loading products" className="space-y-2">
          <Skeleton className="h-4 w-48" />
          <Skeleton className="h-3 w-40" />
        </div>
      ) : data ? (
        <Identities
          hostId={hostId}
          data={data}
          catalog={catalog}
          onDecided={keepFocus}
          hasDevice={!!device || !!observation || !!host?.issuer_organization}
        />
      ) : isError ? (
        <p className="text-danger">Could not load products.</p>
      ) : null}
      {isError && data && (
        <p className="text-warning">Could not refresh. Showing the last result.</p>
      )}
      {!editing && (
        <Disclosure label="Device product match">
          <ProductMatch hostId={hostId} detectedDevice={detected ? device : undefined} modelHints={modelHints} />
        </Disclosure>
      )}
      {signedIn && (
        <>
          <Disclosure label="Local rules">
            <LocalRules hostId={hostId} />
          </Disclosure>
          <Disclosure label="Contribute a rule">
            <Contribution hostId={hostId} />
          </Disclosure>
        </>
      )}
    </section>
  );
}
