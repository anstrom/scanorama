import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useHostChanges, type HostChange } from "../../api/hooks/use-overview";
import { deviceTypeLabel, toDeviceType } from "../../lib/device-types";
import { cn, formatAbsoluteTime } from "../../lib/utils";
import { WindowMark } from "./address-map";
import { EmptyText, LoadError, Row, Rows, RowSkeletons, Section, rowLink, textLink } from "./parts";
import { dayLabel, daysBetween, plural } from "./text";

const SHOWN = 7;

function changeText(change: HostChange): string {
  if (change.change === "new") return "new";
  if (change.change === "gone") return "gone";
  const days = change.away_since && change.at ? daysBetween(change.away_since, change.at) : 0;
  return days > 0 ? `back after ${plural(days, "day")}` : "back";
}

function detailText(change: HostChange): string {
  const type = toDeviceType(change.device_type);
  const parts = [change.ip_address ?? ""];
  if (type !== "unknown") parts.push(deviceTypeLabel(type));
  parts.push(changeText(change));
  return parts.join(", ");
}

function hostTitle(change: HostChange): string {
  if (change.name) return change.name;
  return change.vendor ? `Unnamed, ${change.vendor}` : "Unnamed host";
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
      title="This week"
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
          <Rows>
            {shown.map((c) => (
              <Row
                key={`${c.host_id}-${c.change}-${c.at}`}
                mark={<WindowMark state={MARKS[c.change ?? "new"]} />}
                title={
                  <Link to="/hosts" search={{ hostId: c.host_id }} className={cn(rowLink, "truncate")}>
                    {hostTitle(c)}
                  </Link>
                }
                detail={detailText(c)}
                end={
                  c.at && (
                    <time dateTime={c.at} title={formatAbsoluteTime(c.at)}>
                      {dayLabel(c.at)}
                    </time>
                  )
                }
              />
            ))}
          </Rows>
          {changes.length > SHOWN && (
            <button
              type="button"
              onClick={() => setExpanded((e) => !e)}
              className={`${textLink} text-xs mt-2`}
            >
              {expanded ? "Show fewer" : `Show ${total - SHOWN} more`}
            </button>
          )}
          {expanded && total > changes.length && (
            <p className="text-xs text-text-secondary mt-1">
              These are the latest {changes.length} of {total} changes.
            </p>
          )}
        </>
      )}
    </Section>
  );
}
