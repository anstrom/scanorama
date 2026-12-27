import { CircleCheck, CircleX, Clock, Radar } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { useRecentScans } from "../../api/hooks/use-scans";
import type { components } from "../../api/types";
import { scanResultSummary } from "../../lib/scan-origin";
import { cn, formatAbsoluteTime, formatDuration, formatRelativeTime, formatTargets } from "../../lib/utils";
import { EmptyText, LoadError, Row, Rows, RowSkeletons, Section, rowLink, textLink } from "./parts";

export type ScanResponse = components["schemas"]["handlers.ScanResponse"];

function ScanIcon({ status }: { status: ScanResponse["status"] }) {
  const size = "h-4 w-4";
  if (status === "failed") return <CircleX className={`${size} text-danger`} />;
  if (status === "completed") return <CircleCheck className={`${size} text-text-secondary`} />;
  if (status === "running") return <Radar className={`${size} text-text-primary`} />;
  return <Clock className={`${size} text-text-secondary`} />;
}

function detailText(scan: ScanResponse): string {
  if (scan.status === "running") {
    return scan.started_at ? `Running, started ${formatRelativeTime(scan.started_at)}` : "Running";
  }
  if (scan.status === "pending") return "Waiting to start";
  const result = scanResultSummary(scan)?.text;
  if (scan.status === "failed") return `Failed: ${result ?? "unknown error"}`;
  const duration = scan.duration_ms ? formatDuration(scan.duration_ms) : null;
  return [result, duration].filter(Boolean).join(" · ") || "Completed";
}

/** The five latest scans; choosing one opens its details. */
export function ScansSection({ onOpen }: { onOpen: (scan: ScanResponse) => void }) {
  const { data, isLoading, isError, refetch } = useRecentScans();
  const scans = data?.data ?? [];

  return (
    <Section title="Scans" link={<Link to="/scans" className={textLink}>All scans</Link>}>
      {isLoading ? (
        <RowSkeletons count={5} />
      ) : isError && !data ? (
        <LoadError message="Could not load scans." onRetry={() => void refetch()} />
      ) : scans.length === 0 ? (
        <EmptyText>No scans yet.</EmptyText>
      ) : (
        <Rows>
          {scans.map((scan) => {
            const [label, at] = scan.completed_at
              ? ["Finished", scan.completed_at]
              : scan.started_at
                ? ["Started", scan.started_at]
                : ["Created", scan.created_at];
            return (
              <Row
                key={scan.id}
                mark={<ScanIcon status={scan.status} />}
                title={
                  <button
                    type="button"
                    onClick={() => onOpen(scan)}
                    title={scan.targets?.join(", ")}
                    className={cn(rowLink, "truncate")}
                  >
                    {formatTargets(scan.targets)}
                  </button>
                }
                detail={detailText(scan)}
                end={
                  scan.status !== "running" && at ? (
                    <time dateTime={at} title={formatAbsoluteTime(at)}>
                      {label} {formatRelativeTime(at)}
                    </time>
                  ) : null
                }
              />
            );
          })}
        </Rows>
      )}
    </Section>
  );
}
