import { useEffect, useState } from "react";
import { certificateObservation, certificateUrgency } from "../lib/certificate-urgency";

function durationLabel(ms: number): string {
  // Round down so a countdown never reads longer than the time left (23h59m59.5s
  // must not show as "1d 0h").
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ${minutes % 60}m`;
  return `${Math.floor(hours / 24)}d ${hours % 24}h`;
}

export function CertificateLifetime({ start, end }: { start: string; end: string }) {
  const lifetime = Date.parse(end) - Date.parse(start);
  return lifetime > 0 ? <div>Lifetime: {durationLabel(lifetime)}</div> : null;
}

/** "2026-01-02 00:00:01 UTC" */
function utcText(date: Date): string {
  return `${date.toISOString().slice(0, 19).replace("T", " ")} UTC`;
}

/** A time in the browser's zone and in UTC. */
export function CertificateTime({ value }: { value: string }) {
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return <>Unknown</>;
  return (
    <time dateTime={date.toISOString()} title={date.toISOString()}>
      {date.toLocaleString(undefined, {
        year: "numeric", month: "short", day: "numeric",
        hour: "numeric", minute: "2-digit", second: "2-digit", timeZoneName: "short",
      })}{" "}
      ({utcText(date)})
    </time>
  );
}

export function CertificateObserved({ value, now }: { value?: string; now: number }) {
  const { text, stale } = certificateObservation(value, now);
  return <span className={stale ? "text-warning" : "text-text-muted"}>{text}</span>;
}

export function CertificateExpiry({ value, observed }: { value: string; observed?: string }) {
  // A rotated certificate must start with a fresh clock rather than show the
  // time its predecessor last ticked.
  return <Countdown key={value} value={value} observed={observed} />;
}

function Countdown({ value, observed }: { value: string; observed?: string }) {
  const [now, setNow] = useState(Date.now);
  const end = Date.parse(value);
  const remaining = end - now;
  // Refresh only this label, to the second in the final hour. It keeps ticking
  // after expiry, since the observation still ages.
  const finalHour = remaining > 0 && remaining <= 3600000;
  const interval = !Number.isFinite(end) ? 0 : finalHour ? 1000 : 60000;
  useEffect(() => {
    if (!interval) return;
    const timer = setInterval(() => setNow(Date.now()), interval);
    return () => clearInterval(timer);
  }, [interval, value]);

  if (!Number.isFinite(end)) return <>Unknown</>;
  const urgency = certificateUrgency(value, now);
  const elapsed = observed && Date.parse(observed) >= end
    ? "expired when observed"
    : "past expiry · recheck needed";
  return (
    <>
      <time
        dateTime={new Date(end).toISOString()}
        title={new Date(end).toISOString()}
        className={urgency?.className}
      >
        {remaining > 0 ? durationLabel(remaining) : elapsed}
      </time>
      {" · "}
      <CertificateObserved value={observed} now={now} />
    </>
  );
}
