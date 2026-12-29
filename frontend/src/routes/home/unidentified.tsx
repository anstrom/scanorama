import { Link } from "@tanstack/react-router";
import { useStatsSummary } from "../../api/hooks/use-dashboard";
import { useHosts } from "../../api/hooks/use-hosts";
import { hostDisplayName } from "../../lib/identity-sources";
import { cn } from "../../lib/utils";
import { bestGuess, hostIdentity } from "../hosts/identity";
import { LoadError, RowSkeletons, Section, rowLink, textLink } from "./parts";
import { makerName, plural } from "./text";

const LIMIT = 5;

export function Unidentified() {
  const { data, isLoading, isError, refetch } = useHosts({
    device_type: "unknown", page: 1, page_size: LIMIT, sort_by: "last_seen", sort_order: "desc",
  });
  const { data: summary } = useStatsSummary();
  const shared = summary?.hosts_with_mac_conflicts ?? 0;
  const hosts = data?.data ?? [];
  const total = data?.pagination?.total_items ?? hosts.length;
  if (!isLoading && !isError && !hosts.length && !shared) return null;

  return (
    <Section
      title="Not identified yet"
      link={total > 0 && (
        <Link to="/hosts" search={{ type: "unknown" }} className={textLink}>
          Show all {total.toLocaleString("en-US")}
        </Link>
      )}
    >
      {isLoading ? (
        <RowSkeletons />
      ) : isError && !data ? (
        <LoadError message="Could not load unidentified hosts." onRetry={() => void refetch()} />
      ) : (
        <ul className="divide-y divide-border">
          {hosts.slice(0, LIMIT).map((host) => (
            <li key={host.id}>
              <Link
                to="/hosts"
                search={{ hostId: host.id }}
                className={cn(rowLink, "grid-cols-[minmax(0,1fr)_auto] @md:grid-cols-[9rem_minmax(0,1fr)_auto]")}
              >
                <span className="truncate font-mono text-text-primary">{host.ip_address}</span>{" "}
                <span className="truncate @max-md:col-start-1 @max-md:row-start-2">
                  {hostDisplayName(host) ||
                    makerName(bestGuess(hostIdentity(host).hardware, host.device_type)?.label) ||
                    makerName(host.vendor) ||
                    "Unknown maker"}
                </span>{" "}
                <span className="text-right tabular-nums">{plural(host.open_ports ?? 0, "open port")}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
      {shared > 0 && (
        <p className={cn("px-3.5 py-2 text-xs text-text-secondary", hosts.length > 0 && "border-t border-border")}>
          {shared === 1 ? "1 address is" : `${shared} addresses are`} used by more than one device.{" "}
          <Link to="/hosts" search={{ conflicts: "pending" }} className={textLink}>Choose which one is right.</Link>
        </p>
      )}
    </Section>
  );
}
