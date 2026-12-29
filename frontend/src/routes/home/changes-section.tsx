import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useHostChanges, type HostChange } from "../../api/hooks/use-overview";
import { HostType } from "../hosts/host-type";
import { toDeviceType } from "../../lib/device-types";
import { cn, formatAbsoluteTime } from "../../lib/utils";
import { WindowMark } from "./address-map";
import { EmptyText, LoadError, RowSkeletons, Section, rowLink, textLink } from "./parts";
import { dayLabel, daysBetween, makerName, plural } from "./text";

const SHOWN = 7;

function changeText(change: HostChange): string {
  if (change.change === "new") return "new";
  if (change.change === "gone") return "gone";
  const days = change.away_since && change.at ? daysBetween(change.away_since, change.at) : 0;
  return days > 0 ? `back after ${plural(days, "day")}` : "back";
}

const MARKS = { new: "new", gone: "gone", returned: "answered" } as const;

/** Hosts found, gone or back in the last 7 days. */
export function ChangesSection() {
  const { data, isLoading, isError, refetch } = useHostChanges();
  const [expanded, setExpanded] = useState(false);
  const changes = data?.changes ?? [];
  const total = (data?.new_count ?? 0) + (data?.gone_count ?? 0) + (data?.returned_count ?? 0);
  const shown = expanded ? changes : changes.slice(0, SHOWN);

  return (
    <Section
      title="New and changed"
      link={<Link to="/discovery" className={textLink}>Discovery history</Link>}
    >
      {isLoading ? (
        <RowSkeletons count={5} />
      ) : isError && !data ? (
        <LoadError message="Could not load recent changes." onRetry={() => void refetch()} />
      ) : changes.length === 0 ? (
        <EmptyText>No hosts appeared or went away in the last 7 days.</EmptyText>
      ) : (
        <>
          <ul className="divide-y divide-border">
            {shown.map((c) => (
              <li key={`${c.host_id}-${c.change}-${c.at}`}>
                <Link
                  to="/hosts"
                  search={{ hostId: c.host_id }}
                  className={cn(
                    rowLink,
                    "grid-cols-[6px_minmax(0,1fr)_auto]",
                    "@min-[540px]:grid-cols-[6px_minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,118px)_94px_66px]",
                  )}
                >
                  <WindowMark state={MARKS[c.change ?? "new"]} />
                  <span className="truncate text-[13px] font-medium text-text-primary">
                    {c.name || makerName(c.vendor) || "Unnamed host"}
                  </span>{" "}
                  <span className="truncate @max-[540px]:col-start-2 @max-[540px]:row-start-2">
                    <HostType type={toDeviceType(c.device_type)} showUnknown />
                  </span>{" "}
                  <span className="truncate font-mono text-text-muted @max-[540px]:col-start-2 @max-[540px]:row-start-3">
                    {c.ip_address}
                  </span>{" "}
                  <span className={cn(
                    "text-[11px] font-medium @max-[540px]:col-start-3 @max-[540px]:row-start-2 @max-[540px]:text-right",
                    c.change === "new" && "text-success",
                    c.change === "returned" && "text-accent",
                  )}>{changeText(c)}</span>{" "}
                  {c.at && (
                    <time className="text-right text-text-muted @max-[540px]:col-start-3 @max-[540px]:row-start-1"
                      dateTime={c.at} title={formatAbsoluteTime(c.at)}>
                      {dayLabel(c.at)}
                    </time>
                  )}
                </Link>
              </li>
            ))}
          </ul>
          {changes.length > SHOWN && (
            <button
              type="button"
              onClick={() => setExpanded((e) => !e)}
              aria-expanded={expanded}
              className={`${textLink} text-xs mx-3.5 my-2`}
            >
              {expanded ? "Show fewer" : `Show ${changes.length - SHOWN} more`}
            </button>
          )}
          {expanded && total > changes.length && (
            <p className="text-xs text-text-secondary px-3.5 pb-2">
              These are the latest {changes.length} of {total} changes.
            </p>
          )}
        </>
      )}
    </Section>
  );
}
