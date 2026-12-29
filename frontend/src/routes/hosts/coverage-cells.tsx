// Cells of the coverage matrix. A value is known, guessed or missing, and each
// state is written out so it reads without colour.

import type { ReactNode } from "react";
import { Skeleton } from "../../components";
import type { components } from "../../api/types";
import { formatRelativeTime } from "../../lib/utils";
import { PORT_SCAN_PRESET_DAYS } from "./coverage-filter";
import { LOW_CONFIDENCE } from "./list-filters";
import { hostIdentity } from "./identity";
import { AnswerSummary } from "./answer-summary";
import type { HostResponse } from "./types";

export type CoverageDetail = components["schemas"]["handlers.HostCoverageDetail"];

const DAY_MS = 24 * 60 * 60 * 1000;

function olderThanPreset(at: string): boolean {
  return Date.now() - Date.parse(at) > PORT_SCAN_PRESET_DAYS * DAY_MS;
}

function Missing({ children = "Missing" }: { children?: ReactNode }) {
  return (
    <span className="rounded border border-dashed border-warning/60 px-1.5 text-warning whitespace-nowrap">
      {children}
    </span>
  );
}

/** A value that is probably right, marked with why it is in doubt. */
function Doubtful({ mark = "guess", title, children }: { mark?: string; title: string; children: ReactNode }) {
  return (
    <span title={title} className="whitespace-nowrap">
      {children} <span className="text-[10px] italic text-warning">{mark}</span>
    </span>
  );
}

function Muted({ children }: { children: ReactNode }) {
  return <span className="text-text-muted whitespace-nowrap">{children}</span>;
}

export function NameCell({ host }: { host: HostResponse }) {
  // The API falls back to the address when no name is known.
  if (!host.display_name || host.display_name_source === "ip") return <Missing />;
  return <span className="text-text-primary">{host.display_name}</span>;
}

export function MACCell({ host }: { host: HostResponse }) {
  if (!host.mac_address) {
    return (
      <>
        <Missing />
        {host.vendor && <span className="block text-text-muted">{host.vendor}</span>}
      </>
    );
  }
  return (
    <>
      <span className="block font-mono text-text-secondary whitespace-nowrap">{host.mac_address}</span>
      <span className="block text-text-muted">{host.vendor || "Unknown vendor"}</span>
    </>
  );
}

export function OSCoverageCell({ host }: { host: HostResponse }) {
  // Coverage and the missing filter count the stored family, even when
  // the resolver has only a product (or no longer accepts a detection).
  const os = hostIdentity(host).os;
  return (
    <div className="min-w-28 max-w-52">
      {!host.os_family || host.os_family === "Unknown" ? <Missing /> : host.os_family}
      {(os.label || os.suggestions.length || os.rejected.length || os.state === "disputed" ||
        os.suggestion_state === "conflicting" || os.evidence?.state === "stale") ?
        <AnswerSummary answer={os} countedFamily={host.os_family} /> : null}
    </div>
  );
}

export function DeviceCell({ host, label }: { host: HostResponse; label: ReactNode }) {
  if (!host.device_type || host.device_type === "unknown") return <Missing />;
  const confidence = host.device_type_confidence;
  if (host.device_type_source === "inferred" && confidence != null && confidence <= LOW_CONFIDENCE) {
    return <Doubtful title={`${confidence}% confidence`}>{label}</Doubtful>;
  }
  return <>{label}</>;
}

export function PortScanCoverageCell({ host }: { host: HostResponse }) {
  if (!host.last_port_scan_at) return <Missing>Never</Missing>;
  const ports = host.last_port_scan_ports;
  const count = ports ? `${ports.toLocaleString()} ${ports === 1 ? "port" : "ports"} · ` : "";
  const text = `${count}${formatRelativeTime(host.last_port_scan_at)}`;
  if (olderThanPreset(host.last_port_scan_at)) {
    return (
      <Doubtful mark="stale" title={`Older than ${PORT_SCAN_PRESET_DAYS} days`}>
        {text}
      </Doubtful>
    );
  }
  return <span className="whitespace-nowrap">{text}</span>;
}

/** What the details say of one host: loading, failed or loaded. */
interface DetailProps {
  host: HostResponse;
  detail: CoverageDetail | undefined;
  failed: boolean;
}

function pending(failed: boolean) {
  return failed ? <Muted>—</Muted> : <Skeleton className="h-3 w-12" />;
}

export function ServicesCell({ host, detail, failed }: DetailProps) {
  if (!detail) return pending(failed);
  const open = detail.open_ports ?? 0;
  if (open === 0) return <Muted>{host.last_port_scan_at ? "No open ports" : "Not scanned"}</Muted>;
  const identified = detail.identified_ports ?? 0;
  const text = `${identified} of ${open}`;
  if (identified === open) return <span className="tabular-nums">{text}</span>;
  // The rest only have the name their port number usually stands for.
  if (identified + (detail.guessed_ports ?? 0) === open) {
    return <Doubtful title="Identified of open ports; the others are named by port number">{text}</Doubtful>;
  }
  return <Missing>{text}</Missing>;
}

export function CertificatesCell({ detail, failed }: Omit<DetailProps, "host">) {
  if (!detail) return pending(failed);
  // A host without TLS has no certificate to miss, so none is not a gap.
  const count = detail.certificates ?? 0;
  if (count === 0) return <Muted>None seen</Muted>;
  return <span className="whitespace-nowrap">{`${count} ${count === 1 ? "certificate" : "certificates"}`}</span>;
}
