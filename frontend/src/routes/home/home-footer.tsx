import { Link } from "@tanstack/react-router";
import { useVersion } from "../../api/hooks/use-system";
import { Skeleton } from "../../components/skeleton";
import { formatDuration } from "../../lib/utils";
import { textLink } from "./parts";
import { plural } from "./text";

function formatBuildTime(buildTime: string): string {
  const date = new Date(buildTime);
  if (Number.isNaN(date.getTime())) return buildTime;
  return date.toLocaleString("en-US", {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    timeZoneName: "short",
  });
}

/** The build, the average scan time and the exclusions that apply everywhere. */
export function HomeFooter({
  avgScanSeconds,
  globalExclusions,
}: {
  avgScanSeconds: number | undefined;
  globalExclusions: number | undefined;
}) {
  const { data: version, isLoading } = useVersion();
  const isDev = version !== undefined && (!version.version || version.version === "dev");
  const known = (value: string | undefined, none: string) =>
    value && value !== none ? value : undefined;
  const commit = known(version?.commit, "none");
  const built = known(version?.build_time, "unknown");

  return (
    <footer className="border-t border-border pt-4 flex flex-wrap items-center gap-x-5 gap-y-1.5 text-xs text-text-secondary">
      {isLoading ? (
        <Skeleton className="h-3 w-56" />
      ) : (
        <>
          <span>Scanorama {version?.version}</span>
          {isDev && (
            <span className="px-1.5 py-0.5 rounded-full font-medium bg-warning/10 text-warning">
              dev build
            </span>
          )}
          {commit && (
            <span>
              Commit <span className="font-mono">{commit}</span>
            </span>
          )}
          {built && <span>Built {formatBuildTime(built)}</span>}
        </>
      )}
      {avgScanSeconds !== undefined && avgScanSeconds > 0 && (
        <span>Average scan {formatDuration(avgScanSeconds * 1000)} (last 30 days)</span>
      )}
      {/* Global only: the count matches what the Exclusions page lists. The
          map shows the exclusions of each network. */}
      {globalExclusions !== undefined && (
        <Link to="/exclusions" className={textLink}>
          {plural(globalExclusions, "global exclusion")}
        </Link>
      )}
    </footer>
  );
}
