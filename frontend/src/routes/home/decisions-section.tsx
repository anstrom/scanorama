import { useState } from "react";
import { AlertTriangle, CircleX, Layers, ShieldAlert } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { getErrorMessage } from "../../api/errors";
import { useStatsSummary } from "../../api/hooks/use-dashboard";
import { useExpiringCerts, type ExpiringCertificate } from "../../api/hooks/use-expiring-certs";
import { useFailedDiscoveries, useFailedScans } from "../../api/hooks/use-overview";
import {
  useProfileRecommendations,
  useTriggerSmartScanBatch,
  type ProfileRecommendation,
} from "../../api/hooks/use-smart-scan";
import type { components } from "../../api/types";
import { Button } from "../../components/button";
import { CertificateExpiry, CertificateObserved } from "../../components/certificate-expiry";
import { useToast } from "../../components/toast-provider";
import { certificateUrgency, useNow } from "../../lib/certificate-urgency";
import { hostsFilter } from "../../lib/filter-expr";
import { useCan } from "../../lib/permissions";
import { cn, formatTargets } from "../../lib/utils";
import {
  certificateName,
  expiryText,
  groupFailures,
  splitCertificates,
  type Failure,
} from "./decisions";
import { EmptyText, LoadError, Row, Rows, RowSkeletons, Section, rowLink, textLink } from "./parts";
import { plural } from "./text";
import type { ScanResponse } from "./scans-section";

const CERT_DAYS = 30;
const MAX_FAILED = 3;

type DiscoveryResponse = components["schemas"]["handlers.DiscoveryResponse"];

function CertificateRow({ cert, now }: { cert: ExpiringCertificate; now: number }) {
  return (
    <Row
      mark={
        <ShieldAlert
          className={cn("h-4 w-4", certificateUrgency(cert.not_after, now)?.className)}
        />
      }
      title={
        <Link to="/hosts" search={{ hostId: cert.host_id, certPort: cert.port }} className={rowLink}>
          {certificateName(cert)} certificate {expiryText(cert, now)}
        </Link>
      }
      detail={
        <>
          <span>{`${cert.host_ip}, port ${cert.port}`}</span> ·{" "}
          <CertificateObserved value={cert.scanned_at} now={now} />
        </>
      }
    />
  );
}

/** The certificates without a row of their own, listed on request. */
function OtherCertificates({
  certs,
  alone,
  hasExpired,
  now,
}: {
  certs: ExpiringCertificate[];
  alone: boolean;
  hasExpired: boolean;
  now: number;
}) {
  const [open, setOpen] = useState(false);
  const noun = `${certs.length}${alone ? "" : " more"} certificate${certs.length === 1 ? "" : "s"}`;
  const verb = certs.length === 1 ? "expires" : "expire";
  const title = hasExpired
    ? `${noun} expired or expiring within ${CERT_DAYS} days`
    : `${noun} ${verb} within ${CERT_DAYS} days`;
  return (
    <>
      <Row
        mark={<ShieldAlert className="h-4 w-4 text-text-secondary" />}
        title={<p className="font-medium text-text-primary text-balance">{title}</p>}
        detail={certs
          .slice(0, 2)
          .map((c) => `${certificateName(c)} ${expiryText(c, now)}`)
          .join(", ")}
        end={
          <Button
            variant="secondary"
            aria-expanded={open}
            aria-label={open ? "Hide certificates" : "Show certificates"}
            onClick={() => setOpen((o) => !o)}
          >
            {open ? "Hide" : "Show"}
          </Button>
        }
      />
      {open && (
        <li>
          <ul aria-label="More certificates" className="max-h-64 overflow-y-auto py-2 pl-7 space-y-1.5">
            {certs.map((c) => (
              <li key={`${c.host_id}-${c.port}`} className="flex items-baseline gap-3 text-xs">
                <Link
                  to="/hosts"
                  search={{ hostId: c.host_id, certPort: c.port }}
                  className={cn(rowLink, "min-w-0 flex-1 truncate")}
                >
                  {certificateName(c)}
                </Link>
                <span className="shrink-0 text-text-secondary">
                  {c.host_ip}, port {c.port}
                </span>
                <span className="shrink-0 text-right">
                  <CertificateExpiry value={c.not_after} observed={c.scanned_at} />
                </span>
              </li>
            ))}
          </ul>
        </li>
      )}
    </>
  );
}

function failureDetail({ reason, count }: Failure<unknown>): string {
  const text = reason || "Unknown error";
  return count > 1 ? `${text}, ${count} times in the last day` : text;
}

function FailedDiscoveryRow({ failure }: { failure: Failure<DiscoveryResponse> }) {
  const networks = failure.run.networks ?? [];
  return (
    <Row
      mark={<CircleX className="h-4 w-4 text-danger" />}
      title={
        <Link
          to="/discovery"
          search={{ job: failure.run.id }}
          title={networks.join(", ")}
          className={rowLink}
        >
          Discovery of {formatTargets(networks)} failed
        </Link>
      }
      detail={failureDetail(failure)}
    />
  );
}

function FailedScanRow({
  failure,
  onOpen,
  onScanAgain,
}: {
  failure: Failure<ScanResponse>;
  onOpen: (scan: ScanResponse) => void;
  onScanAgain?: (targets: string[]) => void;
}) {
  const scan = failure.run;
  const targets = scan.targets ?? [];
  return (
    <Row
      mark={<CircleX className="h-4 w-4 text-danger" />}
      title={
        <button
          type="button"
          onClick={() => onOpen(scan)}
          title={targets.join(", ")}
          className={rowLink}
        >
          Scan of {formatTargets(targets)} failed
        </button>
      }
      detail={failureDetail(failure)}
      end={
        onScanAgain && targets.length > 0 ? (
          <Button variant="secondary" onClick={() => onScanAgain(targets)}>
            Scan again
          </Button>
        ) : null
      }
    />
  );
}

function RecommendationRow({ rec }: { rec: ProfileRecommendation }) {
  const triggerBatch = useTriggerSmartScanBatch();
  const canQueue = useCan("POST", "/smart-scan/trigger-batch");
  const { toast } = useToast();
  const family = rec.os_family ?? "";
  const count = rec.host_count ?? 0;
  const title = `${plural(count, family ? `${family} host` : "host")} ${count === 1 ? "lacks" : "lack"} a deeper scan`;
  const hostIds = rec.host_ids ?? [];

  function queue() {
    triggerBatch.mutate(
      { os_family: family, stage: "port_expansion" },
      {
        onSuccess: ({ queued = 0, skipped = 0 }) => {
          const message = `Queued ${plural(queued, "scan")} for ${family}. Skipped ${plural(skipped, "host")}.`;
          if (queued > 0) toast.success(message);
          else toast.error(message);
        },
        onError: (err) => toast.error(getErrorMessage(err, "Failed to queue scans.")),
      },
    );
  }

  return (
    <Row
      mark={<Layers className="h-4 w-4 text-text-secondary" />}
      title={<p className="font-medium text-text-primary text-balance">{title}</p>}
      detail={
        <>
          {rec.profile_name && `Profile: ${rec.profile_name}. `}
          {hostIds.length > 0 && (
            <Link
              to="/hosts"
              search={{ filter: hostsFilter({ field: "host_id", cmp: "is", value: hostIds.join(",") }) }}
              className={textLink}
            >
              Show {hostIds.length === 1 ? "the host" : `the ${hostIds.length} hosts`}
            </Link>
          )}
        </>
      }
      end={
        canQueue && family ? (
          <Button
            variant="secondary"
            onClick={queue}
            loading={triggerBatch.isPending}
            aria-label={`Queue scans for ${family}`}
          >
            Queue scans
          </Button>
        ) : null
      }
    />
  );
}

/** Certificates near expiry, failed scans and discoveries, and hosts due for a deeper scan. */
export function DecisionsSection({
  onOpenScan,
  onScanAgain,
}: {
  onOpenScan: (scan: ScanResponse) => void;
  onScanAgain: (targets: string[]) => void;
}) {
  const summary = useStatsSummary();
  const reports = summary.data?.pending_mac_conflicts ?? 0;
  const affected = summary.data?.hosts_with_mac_conflicts ?? 0;
  const certs = useExpiringCerts(CERT_DAYS);
  const scans = useFailedScans();
  const discoveries = useFailedDiscoveries();
  const recs = useProfileRecommendations();
  const canScan = useCan("POST", "/scans");
  const now = useNow();

  const { urgent, rest, restHasExpired } = splitCertificates(certs.data?.certificates ?? [], now);
  const failedScans = groupFailures(scans.data ?? []);
  const failedDiscoveries = groupFailures(discoveries.data ?? []);
  const recommendations = (recs.data ?? []).filter((r) => (r.host_count ?? 0) > 0);
  const rowCount =
    Number(reports > 0) +
    urgent.length +
    rest.length +
    failedScans.length +
    failedDiscoveries.length +
    recommendations.length;
  const isLoading = [summary, certs, scans, discoveries, recs].some((q) => q.isLoading);
  // A list that loaded before stays up when a refetch fails.
  const unavailable = [
    { query: summary, message: "Could not load MAC conflicts." },
    { query: certs, message: "Could not load certificates." },
    { query: discoveries, message: "Could not load failed discoveries." },
    { query: scans, message: "Could not load failed scans." },
    { query: recs, message: "Could not load profile recommendations." },
  ].filter(({ query }) => query.isError && !query.data);

  return (
    <Section title="Needs a decision">
      {rowCount > 0 && (
        <Rows>
          {reports > 0 && (
            <Row
              mark={<AlertTriangle className="h-4 w-4 text-warning" />}
              title={
                <Link to="/hosts" search={{ conflicts: "pending" }} className={rowLink}>
                  {plural(reports, "pending MAC conflict")} on {plural(affected, "host")}
                </Link>
              }
              detail="Review the reported MAC addresses."
            />
          )}
          {urgent.map((c) => (
            <CertificateRow key={`${c.host_id}-${c.port}`} cert={c} now={now} />
          ))}
          {failedDiscoveries.slice(0, MAX_FAILED).map((f) => (
            <FailedDiscoveryRow key={f.run.id} failure={f} />
          ))}
          {failedDiscoveries.length > MAX_FAILED && (
            <li className="py-2 pl-7 text-xs">
              <Link to="/discovery" className={textLink}>
                {plural(failedDiscoveries.length - MAX_FAILED, "more network")} with failed discoveries
              </Link>
            </li>
          )}
          {failedScans.slice(0, MAX_FAILED).map((f) => (
            <FailedScanRow
              key={f.run.id}
              failure={f}
              onOpen={onOpenScan}
              onScanAgain={canScan ? onScanAgain : undefined}
            />
          ))}
          {failedScans.length > MAX_FAILED && (
            <li className="py-2 pl-7 text-xs">
              <Link to="/scans" className={textLink}>
                {plural(failedScans.length - MAX_FAILED, "more target")} with failed scans
              </Link>
            </li>
          )}
          {recommendations.map((r) => (
            <RecommendationRow key={r.os_family ?? ""} rec={r} />
          ))}
          {rest.length > 0 && (
            <OtherCertificates
              certs={rest}
              alone={urgent.length === 0}
              hasExpired={restHasExpired}
              now={now}
            />
          )}
        </Rows>
      )}
      {unavailable.map(({ query, message }) => (
        <LoadError key={message} message={message} onRetry={() => void query.refetch()} />
      ))}
      {isLoading && <RowSkeletons count={rowCount > 0 ? 1 : 3} />}
      {!isLoading && unavailable.length === 0 && rowCount === 0 && (
        <EmptyText>
          Nothing right now: no certificates near expiry, and no failed scans or discoveries in the last day.
        </EmptyText>
      )}
    </Section>
  );
}
