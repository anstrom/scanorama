// What the "Needs a decision" list is made of.
import type { ExpiringCertificate } from "../../api/hooks/use-expiring-certs";
import { certificateNames } from "../../lib/certificate-names";
import { certificateUrgency } from "../../lib/certificate-urgency";
import { hostDisplayName } from "../../lib/identity-sources";

/** Certificates that get a row of their own; the rest share one. */
const MAX_URGENT = 3;

/** A scan or a discovery that failed. */
interface Run {
  targets?: string[];
  networks?: string[];
  error_message?: string;
  last_error?: string;
  completed_at?: string;
  started_at?: string;
  created_at?: string;
}

export interface Failure<T> {
  /** The latest failed run on these targets. */
  run: T;
  /** Why it failed, when that is recorded. */
  reason?: string;
  /** How many of the runs are on these targets. */
  count: number;
}

/** Failed runs, newest first, with one entry per target list. */
export function groupFailures<T extends Run>(runs: T[]): Failure<T>[] {
  const endedAt = (r: Run) => Date.parse(r.completed_at ?? r.started_at ?? r.created_at ?? "") || 0;
  const byTargets = new Map<string, Failure<T>>();
  for (const run of [...runs].sort((a, b) => endedAt(b) - endedAt(a))) {
    const key = [...(run.targets ?? run.networks ?? [])].sort().join(",");
    const seen = byTargets.get(key);
    if (seen) seen.count++;
    else byTargets.set(key, { run, reason: run.error_message ?? run.last_error, count: 1 });
  }
  return [...byTargets.values()];
}

/**
 * Certificates split into the few that are expired or within a week of it,
 * and the rest, both with the earliest first.
 */
export function splitCertificates(certificates: ExpiringCertificate[], now: number) {
  const sorted = [...certificates].sort((a, b) => Date.parse(a.not_after) - Date.parse(b.not_after));
  const level = (c: ExpiringCertificate) => certificateUrgency(c.not_after, now)?.level;
  const isUrgent = (c: ExpiringCertificate) => level(c) === "expired" || level(c) === "critical";
  const urgent = sorted.filter(isUrgent).slice(0, MAX_URGENT);
  return {
    urgent,
    rest: sorted.filter((c) => !urgent.includes(c)),
    restHasExpired: sorted.some((c) => !urgent.includes(c) && level(c) === "expired"),
  };
}

export function certificateName(c: ExpiringCertificate): string {
  const { sans, cn } = certificateNames(c);
  return sans[0] || cn || hostDisplayName(c) || c.host_ip;
}

/**
 * "has expired", "expires today" or "expires in 3 days". Only a certificate
 * observed after its expiry has certainly expired: an earlier observation may
 * predate a replacement.
 */
export function expiryText(c: ExpiringCertificate, now: number): string {
  const urgency = certificateUrgency(c.not_after, now);
  if (!urgency) return "has no valid expiry date";
  if (urgency.level === "expired") {
    return Date.parse(c.scanned_at) >= Date.parse(c.not_after) ? "has expired" : "is past its expiry date";
  }
  if (urgency.daysLeft === 0) return "expires within a day";
  return `expires in ${urgency.daysLeft} ${urgency.daysLeft === 1 ? "day" : "days"}`;
}
