import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import type { HandlersScanResponse } from "../../api/generated";
import { Skeleton } from "../../components";
import { Td } from "../../components/data-table";
import { isCombined, scanKind, scanResult, scanStarter, scanSubject } from "../../lib/scan-row";
import { tableStyles } from "../../lib/table-styles";
import { cn, formatDuration, formatRelativeTime } from "../../lib/utils";
import { SCAN_COLUMNS, WIDE_ONLY } from "./columns";

type Scan = HandlersScanResponse;

const TONES = { success: "text-success", info: "text-info", danger: "text-danger", muted: "text-text-muted" };

function Result({ scan }: { scan: Scan }) {
  const { status, tone, detail } = scanResult(scan);
  return (
    <div className="max-w-48 truncate text-text-secondary xl:max-w-64" title={detail && `${status}, ${detail}`}>
      <span className={cn("font-medium", TONES[tone])}>{status}</span>
      {detail && `, ${detail}`}
    </div>
  );
}

/** How long the scan took or, while it runs, has taken so far. */
function Took({ scan }: { scan: Scan }) {
  const running = scan.status === "running" && !!scan.started_at;
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!running) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [running]);
  if (running) return formatDuration(Math.max(0, now - Date.parse(scan.started_at ?? "")));
  return scan.duration_ms != null ? formatDuration(scan.duration_ms) : "—";
}

function startedText(scan: Scan) {
  return scan.started_at ? formatRelativeTime(scan.started_at) : "—";
}

/** "Smart Scan by you" in the second line of a phone's entry. */
function kindAndStarter(scan: Scan) {
  const starter = scanStarter(scan);
  const kind = scanKind(scan);
  if (!starter) return kind;
  if (scan.started_by?.kind === "follow_up") return `${kind}, automatic`;
  return `${kind} by ${scan.started_by?.you ? "you" : starter}`;
}

interface CellsProps {
  scan: Scan;
  colVis: Record<string, boolean>;
}

/** The cells of a scan in the table. */
export function ScanCells({ scan, colVis }: CellsProps) {
  const { name, detail } = scanSubject(scan);
  const kind = scanKind(scan);
  return (
    <>
      <Td>
        <div className="max-w-60 truncate font-medium text-text-primary" title={name}>{name}</div>
        {detail && (
          <div className="max-w-60 truncate text-text-muted" title={scan.targets?.join(", ")}>{detail}</div>
        )}
      </Td>
      {colVis.scan && (
        <Td className="text-text-secondary">
          <div className="max-w-48 truncate" title={kind}>{kind}</div>
        </Td>
      )}
      <Td><Result scan={scan} /></Td>
      {colVis.started_by && (
        <Td className={cn("text-text-secondary", WIDE_ONLY)}>
          <div className="max-w-40 truncate" title={scanStarter(scan)}>{scanStarter(scan)}</div>
        </Td>
      )}
      {colVis.started && <Td className="whitespace-nowrap text-text-secondary">{startedText(scan)}</Td>}
      {colVis.took && (
        <Td className={cn("whitespace-nowrap text-right tabular-nums text-text-secondary", WIDE_ONLY)}>
          <Took scan={scan} />
        </Td>
      )}
      {colVis.name && (
        <Td className="text-text-secondary">
          <div className="max-w-40 truncate" title={scan.name}>{isCombined(scan) ? "—" : scan.name || "—"}</div>
        </Td>
      )}
      {colVis.ports && (
        <Td className="tabular-nums text-text-secondary">
          <div className="max-w-28 truncate" title={scan.ports_scanned}>{scan.ports_scanned || "—"}</div>
        </Td>
      )}
    </>
  );
}

/** A scan as an entry of two lines, for a phone. */
export function ScanEntry({ scan }: { scan: Scan }) {
  const { status, tone, detail } = scanResult(scan);
  const step = scan.status === "running" && detail;
  return (
    <Td className="py-2">
      <div className="flex items-baseline justify-between gap-3">
        <span className="min-w-0 truncate text-sm font-medium text-text-primary">{scanSubject(scan).name}</span>
        <span className={cn("shrink-0 font-medium", TONES[tone])}>
          {step ? step.replace("step", "Step") : status}
        </span>
      </div>
      <div className="flex items-baseline justify-between gap-3 text-text-muted">
        <span className="min-w-0 truncate">{kindAndStarter(scan)}</span>
        <span className="shrink-0">{scan.started_at && formatRelativeTime(scan.started_at)}</span>
      </div>
    </Td>
  );
}

export function SkeletonRows({ count, colVis, phone }: {
  count: number;
  colVis: Record<string, boolean>;
  phone: boolean;
}) {
  const cells: ReactNode = phone
    ? <Td className="py-2"><Skeleton className="h-8 w-full" /></Td>
    : SCAN_COLUMNS.filter((c) => colVis[c.key]).map((c) => (
      <Td key={c.key} className={c.key === "started_by" || c.key === "took" ? WIDE_ONLY : undefined}>
        <Skeleton className={c.key === "what" ? "h-7 w-40" : "h-3 w-20"} />
      </Td>
    ));
  return Array.from({ length: count }, (_, i) => (
    <tr key={i} className={tableStyles.row}>
      <Td className={tableStyles.checkCell} />
      {cells}
    </tr>
  ));
}
