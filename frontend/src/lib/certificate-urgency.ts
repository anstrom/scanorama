import { useEffect, useState } from "react";

const MS_PER_DAY = 86_400_000;
const CRITICAL_DAYS = 7;
const HIGH_DAYS = 14;
const WARNING_DAYS = 30;
const CLOCK_TICK_MS = 60_000;

export type CertificateUrgencyLevel =
  | "expired"
  | "critical"
  | "high"
  | "warning"
  | "ok";

export interface CertificateUrgency {
  /** Whole days left, rounded down; 0 or less once expired. */
  daysLeft: number;
  level: CertificateUrgencyLevel;
  /** Text color class for the level. */
  className: string;
  /** True when the certificate is within the 30-day warning window. */
  urgent: boolean;
}

/**
 * Days remaining and urgency for a certificate, from `not_after` and the
 * current time. The dashboard, port row and TLS list all use this so the
 * thresholds and colors cannot drift apart. Returns null for a missing or
 * unparseable date.
 */
export function certificateUrgency(
  notAfter: string | null | undefined,
  now: number,
): CertificateUrgency | null {
  const end = notAfter ? Date.parse(notAfter) : NaN;
  if (!Number.isFinite(end)) return null;
  const remaining = end - now;
  const daysLeft = Math.floor(remaining / MS_PER_DAY);
  if (remaining <= 0) {
    return { daysLeft, level: "expired", className: "text-danger", urgent: true };
  }
  if (daysLeft <= CRITICAL_DAYS) {
    return { daysLeft, level: "critical", className: "text-danger", urgent: true };
  }
  if (daysLeft <= HIGH_DAYS) {
    return { daysLeft, level: "high", className: "text-[#f97316]", urgent: true };
  }
  if (daysLeft <= WARNING_DAYS) {
    return { daysLeft, level: "warning", className: "text-warning", urgent: true };
  }
  return { daysLeft, level: "ok", className: "text-text-secondary", urgent: false };
}

/**
 * The current time, refreshed every minute so urgency colors stay current.
 * Badges and headers that use this lag a live countdown by up to a minute at a
 * threshold; the countdown itself ticks on its own clock and is exact.
 */
export function useNow(intervalMs: number = CLOCK_TICK_MS): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(timer);
  }, [intervalMs]);
  return now;
}
