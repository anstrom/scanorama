import { Loader2, Zap } from "lucide-react";
import { cn } from "../lib/utils";
import type { useSlowTargets } from "../api/hooks/use-slow-targets";
import { formatScanTime } from "../lib/scan-time";
import type { SuggestionSummary } from "../api/hooks/use-smart-scan";
import { SmartSuggestionList } from "./smart-scan-preview-modal";
import {
  LARGE_SCAN_PORTS,
  SCAN_TYPES,
  scanTypeShortLabel,
  smartBlocker,
  smartEligibleCount,
  type ScanHow,
  type ScanHowState,
  type ScanType,
  type SmartScope,
} from "./scan-how";

const HOW_OPTIONS: { value: ScanHow; label: string }[] = [
  { value: "smart", label: "Smart" },
  { value: "profile", label: "Profile" },
  { value: "custom", label: "Custom" },
];

const fieldClass = cn(
  "w-full px-3 py-1.5 text-xs rounded border border-border",
  "bg-surface text-text-primary placeholder:text-text-muted",
  "focus:outline-none focus:ring-1 focus:ring-border",
);

const labelClass = "block text-xs font-medium text-text-primary";

interface ScanHowFieldsProps {
  /** Prefix for element ids, from useId(). */
  id: string;
  state: ScanHowState;
  /** Rendered in place of the profile/custom fields when Smart is chosen. */
  smartPanel: React.ReactNode;
  slowTargets: ReturnType<typeof useSlowTargets>;
}

/**
 * The "How" section of the scan modals: Smart, Profile (with scan mode, ports
 * and OS detection overrides) or Custom, plus an effective-settings line.
 */
export function ScanHowFields({ id, state, smartPanel, slowTargets }: ScanHowFieldsProps) {
  const s = state;
  return (
    <>
      <div className="space-y-1.5">
        <span className={labelClass}>How</span>
        <div
          role="radiogroup"
          aria-label="How to scan"
          className="flex rounded border border-border overflow-hidden text-xs"
        >
          {HOW_OPTIONS.map((o) => (
            <button
              key={o.value}
              type="button"
              role="radio"
              aria-checked={s.how === o.value}
              onClick={() => s.setHow(o.value)}
              className={cn(
                "flex-1 py-1.5 text-center transition-colors",
                s.how === o.value
                  ? "bg-action text-on-action font-medium"
                  : "text-text-secondary hover:bg-surface-raised",
              )}
            >
              {o.label}
            </button>
          ))}
        </div>
      </div>

      {s.how === "smart" && smartPanel}
      {s.how === "profile" && <ProfileFields id={id} state={s} />}
      {s.how === "custom" && <CustomFields id={id} state={s} />}

      {s.how !== "smart" && (
        <div className="flex items-center gap-2">
          <input
            id={`${id}-os-detection`}
            type="checkbox"
            checked={s.osDetection}
            onChange={(e) => s.setOsDetection(e.target.checked)}
            className="h-3.5 w-3.5 rounded border-border accent-accent"
          />
          <label htmlFor={`${id}-os-detection`} className="text-xs text-text-primary">
            OS fingerprinting{" "}
            <span className="text-text-muted font-normal">(-O, requires root)</span>
          </label>
        </div>
      )}

      {s.summary && (
        <p
          data-testid="effective-settings"
          className="text-xs text-text-secondary rounded bg-surface-raised border border-border/50 px-3 py-2"
        >
          <span className="text-text-muted">Runs as: </span>
          {s.summary}
        </p>
      )}
      <SlowTargetChoice state={s} slowTargets={slowTargets} />
    </>
  );
}

function SlowTargetChoice({
  state, slowTargets,
}: Pick<ScanHowFieldsProps, "state" | "slowTargets">) {
  const { data, isLoading, isError } = slowTargets;
  const warn = state.manyPorts && !state.excludeSlow;
  return (
    <div className="space-y-2 text-xs">
      <div aria-live="polite" className="empty:hidden">
        {isLoading ? (
          <p className="text-text-muted">Checking for slow targets…</p>
        ) : isError ? (
          <p className="text-warning">Could not check for slow targets.</p>
        ) : data && data.total > 0 ? (
          <div className={cn(
            "space-y-1 rounded border px-3 py-2",
            warn ? "border-warning/40 bg-warning/10" : "border-border bg-surface-raised",
          )}>
            {warn && (
              <p role="alert" className="font-medium text-warning">
                Scanning {LARGE_SCAN_PORTS.toLocaleString("en-US")} or more ports on slow targets may time out.
              </p>
            )}
            <p className="text-text-secondary">
              {data.total} slow {data.total === 1 ? "target" : "targets"} · latest measured scan without service or OS detection
            </p>
            <ul className="space-y-1 text-text-muted">
              {data.hosts.map((host) => (
                <li key={host.id} className="flex flex-wrap justify-between gap-x-2">
                  <span className="font-mono text-text-primary">{host.ip_address}</span>
                  <span>{formatScanTime(host.scan_duration_ms, host.scan_port_count)}</span>
                </li>
              ))}
            </ul>
            {data.total > data.hosts.length && (
              <p className="text-text-muted">And {data.total - data.hosts.length} more</p>
            )}
          </div>
        ) : null}
      </div>
      <label className="flex items-center gap-2 text-text-primary">
        <input
          type="checkbox"
          checked={state.excludeSlow}
          onChange={(e) => state.setExcludeSlow(e.target.checked)}
          className="h-3.5 w-3.5 rounded border-border accent-accent"
        />
        Exclude slow targets
      </label>
      <p className="pl-5 text-text-muted">
        Skip hosts automatically flagged as <span className="font-mono">slow-scan</span> for this run only.
      </p>
    </div>
  );
}

function ProfileFields({ id, state: s }: { id: string; state: ScanHowState }) {
  if (s.profilesLoading) {
    return (
      <div className="flex items-center gap-2 text-xs text-text-muted py-1">
        <Loader2 className="h-3 w-3 animate-spin" />
        Loading profiles…
      </div>
    );
  }
  if (s.profilesError && s.profiles.length === 0) {
    return <p className="text-xs text-danger py-1">Failed to load profiles.</p>;
  }
  if (s.profiles.length === 0) {
    return (
      <p className="text-xs text-text-muted py-1">
        No profiles found. Create one under Profiles first.
      </p>
    );
  }
  const profileType = scanTypeShortLabel(s.selectedProfile?.scan_type);
  return (
    <div className="space-y-3">
      <div className="space-y-1.5">
        <label htmlFor={`${id}-profile`} className={labelClass}>
          Profile
        </label>
        <select
          id={`${id}-profile`}
          value={s.profileId}
          onChange={(e) => s.setProfileId(e.target.value)}
          aria-label="Select profile"
          className={fieldClass}
        >
          <option value="">— Select a profile —</option>
          {s.profiles.map((p) => (
            <option key={p.id} value={p.id ?? ""}>
              {p.name ?? p.id}
            </option>
          ))}
        </select>
      </div>

      <div className="grid grid-cols-2 gap-3">
        <div className="space-y-1.5">
          <label htmlFor={`${id}-scan-mode`} className={labelClass}>
            Scan mode
          </label>
          <select
            id={`${id}-scan-mode`}
            value={s.scanMode}
            onChange={(e) => s.setScanMode(e.target.value as ScanType | "")}
            aria-label="Scan mode"
            className={fieldClass}
          >
            <option value="">
              {s.selectedProfile ? `Default: ${profileType}` : "Profile default"}
            </option>
            {SCAN_TYPES.map((t) => (
              <option key={t.value} value={t.value}>
                {t.label}
              </option>
            ))}
          </select>
        </div>
        <div className="space-y-1.5">
          <label htmlFor={`${id}-ports-override`} className={labelClass}>
            Ports <span className="text-text-muted font-normal">(optional)</span>
          </label>
          <input
            id={`${id}-ports-override`}
            type="text"
            value={s.portsOverride}
            onChange={(e) => s.setPortsOverride(e.target.value)}
            placeholder={
              s.selectedProfile && !s.selectedProfile.ports ? "nmap top 1000" : "Profile's ports"
            }
            aria-label="Ports override"
            className={cn(fieldClass, "font-mono")}
          />
        </div>
      </div>
    </div>
  );
}

function CustomFields({ id, state: s }: { id: string; state: ScanHowState }) {
  return (
    <div className="space-y-4">
      <div className="space-y-1.5">
        <label htmlFor={`${id}-ports`} className={labelClass}>
          Ports
          <span className="text-text-muted font-normal ml-1">
            (required — e.g. 22,80,443 or 1-1024)
          </span>
        </label>
        <input
          id={`${id}-ports`}
          type="text"
          value={s.customPorts}
          onChange={(e) => s.setCustomPorts(e.target.value)}
          placeholder="22,80,443,8080-8090"
          className={cn(fieldClass, "font-mono")}
        />
      </div>
      <div className="space-y-1.5">
        <label htmlFor={`${id}-scan-type`} className={labelClass}>
          Scan type
        </label>
        <select
          id={`${id}-scan-type`}
          value={s.customScanType}
          onChange={(e) => s.setCustomScanType(e.target.value as ScanType)}
          aria-label="Select scan type"
          className={fieldClass}
        >
          {SCAN_TYPES.map((t) => (
            <option key={t.value} value={t.value}>
              {t.label}
            </option>
          ))}
        </select>
      </div>
    </div>
  );
}

interface SmartPanelProps {
  scope: SmartScope;
  summary: SuggestionSummary | undefined;
  isLoading: boolean;
  error: Error | null;
  /** Closes the dialog when a group's link is followed. */
  onNavigate: () => void;
}

/** The Smart option's preview: what Smart scan would queue for scope. */
export function SmartPanel({ scope, summary, isLoading, error, onNavigate }: SmartPanelProps) {
  if ("problem" in scope) {
    return <p className="text-xs text-text-muted">{scope.problem}</p>;
  }
  if (isLoading) {
    return (
      <div className="flex items-center gap-2 text-xs text-text-muted py-1">
        <Loader2 className="h-3 w-3 animate-spin" />
        Checking what is known about {scope.cidr}…
      </div>
    );
  }
  if (error) {
    return (
      <p role="alert" className="text-xs text-danger">
        Could not load the Smart scan preview: {error.message}
      </p>
    );
  }
  if (!summary) return null;
  const blocker = smartBlocker(scope, summary);
  const eligible = smartEligibleCount(summary);
  return (
    <div className="space-y-2">
      <p className="text-xs text-text-secondary flex items-start gap-1.5">
        <Zap className="h-3.5 w-3.5 mt-px text-accent shrink-0" />
        <span>
          Smart scan picks the next stage for each known host in{" "}
          <span className="font-mono">{scope.cidr}</span>.
        </span>
      </p>
      {(summary.total_hosts ?? 0) > 0 && (
        <SmartSuggestionList summary={summary} networkCidr={scope.cidr} onNavigate={onNavigate} />
      )}
      {blocker ? (
        <p className="text-xs text-text-muted">{blocker}</p>
      ) : (
        <p className="text-xs text-text-secondary">
          Up to <span className="font-semibold text-text-primary">{eligible}</span> hosts
          will be queued (max 50 per batch).
        </p>
      )}
    </div>
  );
}
