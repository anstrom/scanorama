import { Link } from "@tanstack/react-router";
import { useStatsSummary } from "../../api/hooks/use-dashboard";
import { toDeviceType } from "../../lib/device-types";
import { cn } from "../../lib/utils";
import { HostType } from "../hosts/host-type";
import { EmptyText, LoadError, RowSkeletons, Section, rowLink, textLink } from "./parts";
import { plural } from "./text";

export function DeviceTypes() {
  const { data, isLoading, isError, refetch } = useStatsSummary();
  const types = data?.hosts_by_device_type ?? [];
  const total = types.reduce((sum, row) => sum + row.count, 0);
  const max = Math.max(1, ...types.map((row) => row.count));

  return (
    <Section
      title="Device types"
      link={total > 0 && <Link to="/hosts" className={textLink}>All {plural(total, "host")}</Link>}
    >
      {isLoading ? (
        <RowSkeletons count={5} />
      ) : isError && !data ? (
        <LoadError message="Could not load device types." onRetry={() => void refetch()} />
      ) : types.length === 0 ? (
        <EmptyText>No hosts yet.</EmptyText>
      ) : (
        <ul className="py-1.5">
          {types.map(({ device_type, count }) => (
            <li key={device_type}>
              <Link
                to="/hosts"
                search={{ type: device_type }}
                className={cn(rowLink, "grid-cols-[122px_minmax(0,1fr)_auto] py-1.5")}
              >
                <HostType type={toDeviceType(device_type)} showUnknown />
                <span aria-hidden="true" className="h-[7px] rounded-full bg-surface-raised">
                  <span
                    className="block h-full min-w-0.5 rounded-full bg-accent"
                    style={{ width: `${100 * count / max}%` }}
                  />
                </span>{" "}
                <span className="min-w-8 text-right font-semibold text-text-primary tabular-nums">
                  {count.toLocaleString("en-US")}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
      <div className="flex flex-wrap gap-x-4 gap-y-2 border-t border-border px-3.5 py-2 text-xs">
        <Link to="/hosts" search={{ sort: "os_family", order: "asc" }} className={textLink}>By OS</Link>
        <Link to="/services" className={textLink}>Services</Link>
        <Link to="/hosts" search={{ sort: "open_ports" }} className={textLink}>Open ports</Link>
      </div>
    </Section>
  );
}
