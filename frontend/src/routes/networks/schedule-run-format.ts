import { formatJobDuration } from "../../lib/utils";
import type { ScheduleResponse } from "./constants";

// The scheduler records last_duration as a Go time.Duration, so the API sends
// nanoseconds.

/** Formats last_duration (nanoseconds); "—" when the schedule has not run. */
export function formatLastDuration(ns: number | undefined): string {
  return ns == null ? "—" : formatJobDuration(ns);
}

/** Why the last run failed, or undefined when it did not. */
export function lastErrorOf(s: ScheduleResponse): string | undefined {
  return s.last_error ? s.last_error : undefined;
}
