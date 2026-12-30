import { useCronPreview } from "../api/hooks/use-cron-preview";
import { useState, useId } from "react";
import { X } from "lucide-react";
import { Button } from "./button";
import { useDialogDismiss } from "../hooks/use-dialog-dismiss";
import {
  useCreateSchedule,
  useUpdateSchedule,
  useCreateSmartScanSchedule,
  useUpdateSmartScanSchedule,
} from "../api/hooks/use-schedules";
import { useNetwork, useNetworks } from "../api/hooks/use-networks";
import { useProfiles } from "../api/hooks/use-profiles";
import { useStatsSummary } from "../api/hooks/use-dashboard";
import { useToast } from "./toast-provider";
import { OS_FAMILIES } from "../lib/os-families";
import { cn, describeCron } from "../lib/utils";
import {
  DISCOVERY_METHODS,
  DISCOVERY_METHOD_LABELS,
  type DiscoveryMethod,
} from "../lib/discovery-methods";

export type ScheduleType = "scan" | "discovery" | "smart_scan";

/** The settings a schedule stores for its type, as the API returns them. */
export interface ScheduleSettings {
  // Discovery
  method?: DiscoveryMethod;
  detect_os?: boolean;
  // Scan
  live_hosts_only?: boolean;
  profile_id?: string;
  os_family?: string[];
  max_age_hours?: number;
  discover_first?: boolean;
  // Smart scan
  score_threshold?: number;
  max_staleness_hours?: number;
  network_cidr?: string;
  limit?: number;
}

export interface ScheduleFormModalProps {
  mode: "create" | "edit";
  initial?: {
    id?: string;
    name?: string;
    cron_expr?: string;
    network_id?: string;
    type?: ScheduleType;
    enabled?: boolean;
    settings?: ScheduleSettings;
  };
  onClose: () => void;
  onSaved?: () => void;
}

/** The profile_id that has the scheduler pick a profile per host by its OS. */
const AUTO_PROFILE = "auto";
/** A smart scan's score threshold when none is set. */
const DEFAULT_SCORE_THRESHOLD = 80;
const MAX_SMART_SCAN_LIMIT = 500;

const fieldClass = cn(
  "w-full px-3 py-1.5 text-xs rounded border border-border",
  "bg-surface text-text-primary placeholder:text-text-muted",
  "focus:outline-none focus:ring-1 focus:ring-border",
);
const labelClass = "block text-xs font-medium text-text-primary";
const hintClass = "text-xs text-text-muted";

function Checkbox({
  id,
  checked,
  onChange,
  label,
  hint,
}: {
  id: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  hint?: string;
}) {
  return (
    <div className="space-y-0.5">
      <div className="flex items-center gap-2">
        <input
          id={id}
          type="checkbox"
          checked={checked}
          onChange={(e) => onChange(e.target.checked)}
          aria-describedby={hint ? `${id}-hint` : undefined}
          className="h-3.5 w-3.5 rounded border-border accent-accent"
        />
        <label htmlFor={id} className="text-xs text-text-primary">
          {label}
        </label>
      </div>
      {hint && (
        <p id={`${id}-hint`} className={cn(hintClass, "pl-5")}>
          {hint}
        </p>
      )}
    </div>
  );
}

function NumberField({
  id,
  label,
  value,
  onChange,
  min,
  max,
  hint,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  min: number;
  max?: number;
  hint: string;
}) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className={labelClass}>
        {label}
      </label>
      <input
        id={id}
        type="number"
        inputMode="numeric"
        min={min}
        max={max}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-describedby={`${id}-hint`}
        className={fieldClass}
      />
      <p id={`${id}-hint`} className={hintClass}>
        {hint}
      </p>
    </div>
  );
}

/** A whole number from a number input; empty counts as 0. NaN when invalid. */
function wholeNumber(value: string): number {
  if (value.trim() === "") return 0;
  const n = Number(value);
  return Number.isInteger(n) ? n : Number.NaN;
}

export function ScheduleFormModal({
  mode,
  initial,
  onClose,
  onSaved,
}: ScheduleFormModalProps) {
  const id = useId();
  const dismissProps = useDialogDismiss(onClose);
  const { toast } = useToast();
  const settings = initial?.settings ?? {};

  const [name, setName] = useState(initial?.name ?? "");
  const [cronExpr, setCronExpr] = useState(initial?.cron_expr ?? "0 2 * * *");
  const [networkId, setNetworkId] = useState(initial?.network_id ?? "");
  const [type, setType] = useState<ScheduleType>(initial?.type ?? "scan");
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [error, setError] = useState<string | null>(null);

  // Discovery
  const [method, setMethod] = useState<DiscoveryMethod | "">(settings.method ?? "");
  const [detectOS, setDetectOS] = useState(settings.detect_os ?? false);
  // Scan
  const [profileId, setProfileId] = useState(
    settings.profile_id ? settings.profile_id : AUTO_PROFILE,
  );
  const [liveHostsOnly, setLiveHostsOnly] = useState(settings.live_hosts_only ?? false);
  const [osFamilies, setOSFamilies] = useState<string[]>(settings.os_family ?? []);
  const [maxAgeHours, setMaxAgeHours] = useState(
    settings.max_age_hours ? String(settings.max_age_hours) : "",
  );
  const [discoverFirst, setDiscoverFirst] = useState(settings.discover_first ?? false);
  // Smart scan
  const [scoreThreshold, setScoreThreshold] = useState(
    settings.score_threshold ? String(settings.score_threshold) : "",
  );
  const [maxStaleness, setMaxStaleness] = useState(
    settings.max_staleness_hours ? String(settings.max_staleness_hours) : "",
  );
  const [networkCIDR, setNetworkCIDR] = useState(settings.network_cidr ?? "");
  const [limit, setLimit] = useState(settings.limit ? String(settings.limit) : "");

  const { mutateAsync: createSchedule, isPending: isCreating } = useCreateSchedule();
  const { mutateAsync: updateSchedule, isPending: isUpdating } = useUpdateSchedule();
  const { mutateAsync: createSmart, isPending: isCreatingSmart } = useCreateSmartScanSchedule();
  const { mutateAsync: updateSmart, isPending: isUpdatingSmart } = useUpdateSmartScanSchedule();
  const preview = useCronPreview(cronExpr.trim());
  const canSubmit = !!(preview?.next || preview?.unavailable);
  const isPending = isCreating || isUpdating || isCreatingSmart || isUpdatingSmart;

  const networksQuery = useNetworks({ page: 1, page_size: 100 });
  const networks = networksQuery.data?.data ?? [];
  // Why the network pickers may be short, apart from there being no networks.
  const networksStatus = networksQuery.isLoading ? (
    <p className={hintClass}>Loading networks…</p>
  ) : networksQuery.isError && networks.length === 0 ? (
    <p className="text-xs text-danger">Failed to load networks.</p>
  ) : null;
  const originalNetworkId = type !== "smart_scan" ? initial?.network_id : undefined;
  const missingNetworkId = networks.some((n) => n.id === originalNetworkId) ? undefined : originalNetworkId;
  const { data: originalNetwork } = useNetwork(missingNetworkId ?? "");
  const networkOptions = missingNetworkId && originalNetwork ? [...networks, originalNetwork] : networks;
  const selectedNetwork = networkOptions.find((n) => n.id === networkId);

  const profilesQuery = useProfiles({ page: 1, page_size: 100 });
  const profiles = profilesQuery.data?.data ?? [];
  const profileNotListed = profileId !== AUTO_PROFILE && !profiles.some((p) => p.id === profileId);
  // A failed refetch stays quiet while the cached list still has the choice.
  const profilesFailed = profilesQuery.isError && (profiles.length === 0 || profileNotListed);
  // Only a list that loaded without error can say that the profile is gone.
  const profileUnavailable =
    type === "scan" && profileNotListed && !!profilesQuery.data && !profilesQuery.isError;

  // The families hosts actually report, plus any the schedule already stores.
  const { data: stats } = useStatsSummary();
  const familyOptions = Array.from(
    new Set([
      ...(stats?.hosts_by_os_family ?? [])
        .map((f) => f.family)
        .filter((f) => f && OS_FAMILIES.some((family) => family.toLowerCase() === f.toLowerCase())),
      ...osFamilies,
    ]),
  ).sort((a, b) => a.localeCompare(b));

  // A smart scan uses its own endpoints: an existing schedule keeps its kind.
  const editingSmart = mode === "edit" && initial?.type === "smart_scan";
  const typeLocked = editingSmart;

  function toggleFamily(family: string, on: boolean) {
    setOSFamilies((prev) => (on ? [...prev, family] : prev.filter((f) => f !== family)));
  }

  function validate(trimmedName: string, trimmedCron: string): string | null {
    if (!trimmedName) return "Name is required.";
    if (!trimmedCron) return "Cron expression is required.";
    if (type !== "smart_scan" && !networkId) return "A network is required.";
    if (type === "scan") {
      const age = wholeNumber(maxAgeHours);
      if (Number.isNaN(age) || age < 0) return "Max host age must be a whole number of hours.";
    }
    if (type === "smart_scan") {
      const score = wholeNumber(scoreThreshold);
      if (Number.isNaN(score) || score < 0 || score > 100)
        return "Score threshold must be a whole number from 0 to 100.";
      const stale = wholeNumber(maxStaleness);
      if (Number.isNaN(stale) || stale < 0) return "Staleness must be a whole number of hours.";
      const n = wholeNumber(limit);
      if (Number.isNaN(n) || n < 0 || n > MAX_SMART_SCAN_LIMIT)
        return `Limit must be a whole number from 0 to ${MAX_SMART_SCAN_LIMIT}.`;
    }
    return null;
  }

  async function save(trimmedName: string, trimmedCron: string) {
    if (type === "smart_scan") {
      const body = {
        name: trimmedName,
        cron_expr: trimmedCron,
        enabled,
        score_threshold: wholeNumber(scoreThreshold),
        max_staleness_hours: wholeNumber(maxStaleness),
        network_cidr: networkCIDR,
        limit: wholeNumber(limit),
      };
      if (mode === "create") await createSmart(body);
      else await updateSmart({ id: initial?.id ?? "", body });
      return;
    }

    const common = {
      name: trimmedName,
      cron_expr: trimmedCron,
      type,
      network_id: networkId,
      enabled,
    };
    const body =
      type === "discovery"
        ? { ...common, ...(method ? { method } : {}), detect_os: detectOS }
        : {
            ...common,
            ...(profileId !== AUTO_PROFILE ? { profile_id: profileId } : {}),
            live_hosts_only: liveHostsOnly,
            ...(osFamilies.length > 0 ? { os_family: osFamilies } : {}),
            ...(wholeNumber(maxAgeHours) > 0 ? { max_age_hours: wholeNumber(maxAgeHours) } : {}),
            discover_first: discoverFirst,
          };
    if (mode === "create") await createSchedule(body);
    else await updateSchedule({ id: initial?.id ?? "", body });
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    if (!canSubmit) return;

    const trimmedName = name.trim();
    const trimmedCron = cronExpr.trim();
    const invalid = validate(trimmedName, trimmedCron);
    if (invalid) {
      setError(invalid);
      return;
    }

    try {
      await save(trimmedName, trimmedCron);
      toast.success(mode === "create" ? "Schedule created" : "Schedule updated");
      onSaved?.();
      onClose();
    } catch (err) {
      const apiErr = err as { message?: string; error?: string };
      const msg =
        apiErr.message ??
        apiErr.error ??
        (mode === "create" ? "Failed to create schedule." : "Failed to update schedule.");
      setError(msg);
      toast.error(msg);
    }
  }

  const networkDefault = selectedNetwork?.discovery_method
    ? `Network default (${DISCOVERY_METHOD_LABELS[selectedNetwork.discovery_method] ?? selectedNetwork.discovery_method})`
    : "Network default";

  return (
    <>
      {/* Backdrop */}
      <div className="fixed inset-0 bg-black/50 z-40" onClick={onClose} aria-hidden="true" />

      {/* Dialog */}
      <div
        role="dialog"
        {...dismissProps}
        aria-modal="true"
        aria-labelledby={`${id}-title`}
        className={cn(
          "fixed z-50 inset-0 m-auto",
          "w-full max-w-md h-fit max-h-[90vh]",
          "bg-surface border border-border rounded-lg shadow-xl",
          "flex flex-col",
        )}
      >
        {/* Header */}
        <div className="flex items-center justify-between px-5 py-4 border-b border-border">
          <h2 id={`${id}-title`} className="text-sm font-semibold text-text-primary">
            {mode === "create" ? "Create Schedule" : "Edit Schedule"}
          </h2>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close dialog"
            className="p-1 rounded text-text-muted hover:text-text-primary hover:bg-surface-raised transition-colors"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <form onSubmit={handleSubmit} noValidate className="px-5 py-4 space-y-5 overflow-y-auto">
          {/* Name */}
          <div className="space-y-1.5">
            <label htmlFor={`${id}-name`} className={labelClass}>
              Name
            </label>
            <input
              id={`${id}-name`}
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Daily Security Scan"
              autoFocus
              className={fieldClass}
            />
          </div>

          {/* Cron expression */}
          <div className="space-y-1.5">
            <label htmlFor={`${id}-cron`} className={labelClass}>
              Cron expression
            </label>
            <input
              id={`${id}-cron`}
              type="text"
              aria-describedby={`${id}-preview`}
              aria-invalid={!!preview?.error}
              value={cronExpr}
              onChange={(e) => setCronExpr(e.target.value)}
              placeholder="0 2 * * *"
              className={cn(fieldClass, "font-mono")}
            />
            <div
              id={`${id}-preview`}
              role="status"
              aria-live="polite"
              aria-atomic="true"
              className={cn("text-xs space-y-1", preview?.error ? "text-danger" : "text-text-muted")}
            >
              {preview?.unavailable ? (
                <p>Preview unavailable. The server will validate the schedule on save.</p>
              ) : preview?.error ? (
                <p>{preview.error}</p>
              ) : preview?.runs ? (
                <>
                  <p>
                    {describeCron(cronExpr.trim())} · scheduler time
                    {preview.timezone ? ` (${preview.timezone})` : ""}
                  </p>
                  <p>Next run: {preview.next}</p>
                  <ol className="list-decimal pl-4 space-y-0.5" aria-label="Next five executions">
                    {preview.runs.map((run, i) => (
                      <li key={i}>
                        {run.scheduler}
                        {run.local ? <span> · your time: {run.local}</span> : null}
                      </li>
                    ))}
                  </ol>
                </>
              ) : (
                <p>Checking schedule…</p>
              )}
            </div>
          </div>

          {/* Type */}
          <div className="space-y-1.5">
            <label htmlFor={`${id}-type`} className={labelClass}>
              Type
            </label>
            <select
              id={`${id}-type`}
              value={type}
              disabled={typeLocked}
              aria-describedby={typeLocked ? `${id}-type-hint` : undefined}
              onChange={(e) => setType(e.target.value as ScheduleType)}
              className={fieldClass}
            >
              <option value="scan">Scan</option>
              <option value="discovery">Discovery</option>
              <option value="smart_scan" disabled={mode === "edit" && !editingSmart}>
                Smart scan
              </option>
            </select>
            {typeLocked && (
              <p id={`${id}-type-hint`} className={hintClass}>
                A smart scan schedule keeps its type.
              </p>
            )}
          </div>

          {/* Network (scan and discovery) */}
          {type !== "smart_scan" && (
            <div className="space-y-1.5">
              <label htmlFor={`${id}-network`} className={labelClass}>
                Network
              </label>
              <select
                id={`${id}-network`}
                value={networkId}
                onChange={(e) => setNetworkId(e.target.value)}
                className={fieldClass}
              >
                <option value="">— Select a network —</option>
                {missingNetworkId && !originalNetwork && <option value={missingNetworkId}>{missingNetworkId}</option>}
                {networkOptions.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name} ({n.cidr}){n.is_active === false ? " (disabled)" : ""}
                  </option>
                ))}
              </select>
              {networksStatus ??
                (networkOptions.length === 0 && !missingNetworkId && (
                  <p className={hintClass}>No networks configured yet. Add a network first.</p>
                ))}
            </div>
          )}

          {type === "discovery" && (
            <fieldset className="space-y-3">
              <legend className={labelClass}>Discovery</legend>
              <div className="space-y-1.5">
                <label htmlFor={`${id}-method`} className={labelClass}>
                  Method
                </label>
                <select
                  id={`${id}-method`}
                  value={method}
                  onChange={(e) => setMethod(e.target.value as DiscoveryMethod | "")}
                  className={fieldClass}
                >
                  <option value="">{networkDefault}</option>
                  {DISCOVERY_METHODS.map((m) => (
                    <option key={m.value} value={m.value}>
                      {m.label}
                    </option>
                  ))}
                </select>
              </div>
              <Checkbox
                id={`${id}-detect-os`}
                checked={detectOS}
                onChange={setDetectOS}
                label="Detect operating systems"
              />
            </fieldset>
          )}

          {type === "scan" && (
            <fieldset className="space-y-3">
              <legend className={labelClass}>Scan</legend>
              <div className="space-y-1.5">
                <label htmlFor={`${id}-profile`} className={labelClass}>
                  Profile
                </label>
                <select
                  id={`${id}-profile`}
                  value={profileId}
                  onChange={(e) => setProfileId(e.target.value)}
                  aria-describedby={`${id}-profile-hint`}
                  aria-invalid={profileUnavailable}
                  className={fieldClass}
                >
                  <option value={AUTO_PROFILE}>Auto (best profile for each host's OS)</option>
                  {profiles.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                  {profileNotListed && (
                    <option value={profileId}>
                      {profileUnavailable ? `${profileId} (unavailable)` : profileId}
                    </option>
                  )}
                </select>
                <p
                  id={`${id}-profile-hint`}
                  className={cn("text-xs", profilesFailed || profileUnavailable ? "text-danger" : "text-text-muted")}
                >
                  {profilesFailed
                    ? "Failed to load profiles."
                    : profileUnavailable
                      ? "This profile no longer exists. Choose another, or Auto."
                      : "Ports, scan type and timing come from the profile."}
                </p>
              </div>
              <Checkbox
                id={`${id}-discover-first`}
                checked={discoverFirst}
                onChange={setDiscoverFirst}
                label="Discover new hosts first"
                hint="Runs the network's discovery before each scan, so hosts that joined since are scanned too."
              />
              <Checkbox
                id={`${id}-live`}
                checked={liveHostsOnly}
                onChange={setLiveHostsOnly}
                label="Only hosts that are up"
              />
              {familyOptions.length > 0 && (
                <fieldset className="space-y-1">
                  <legend className={labelClass}>Only these OS families</legend>
                  <p className={hintClass}>None selected: every host.</p>
                  <div className="flex flex-wrap gap-x-4 gap-y-1">
                    {familyOptions.map((family) => (
                      <Checkbox
                        key={family}
                        id={`${id}-os-${family}`}
                        checked={osFamilies.includes(family)}
                        onChange={(on) => toggleFamily(family, on)}
                        label={family}
                      />
                    ))}
                  </div>
                </fieldset>
              )}
              <NumberField
                id={`${id}-max-age`}
                label="Max host age (hours)"
                value={maxAgeHours}
                onChange={setMaxAgeHours}
                min={0}
                hint="Only hosts seen within this many hours. Empty or 0: any."
              />
            </fieldset>
          )}

          {type === "smart_scan" && (
            <fieldset className="space-y-3">
              <legend className={labelClass}>Smart scan</legend>
              <div className="space-y-1.5">
                <label htmlFor={`${id}-smart-network`} className={labelClass}>
                  Network
                </label>
                <select
                  id={`${id}-smart-network`}
                  value={networkCIDR}
                  onChange={(e) => setNetworkCIDR(e.target.value)}
                  className={fieldClass}
                >
                  <option value="">All networks</option>
                  {networks.map((n) => (
                    <option key={n.id} value={n.cidr}>
                      {n.name} ({n.cidr})
                    </option>
                  ))}
                  {networkCIDR && !networks.some((n) => n.cidr === networkCIDR) && (
                    <option value={networkCIDR}>{networkCIDR}</option>
                  )}
                </select>
                {networksStatus ??
                  (networks.length === 0 && (
                    <p className={hintClass}>No networks configured yet. A smart scan does not need one.</p>
                  ))}
              </div>
              <NumberField
                id={`${id}-score`}
                label="Score threshold"
                value={scoreThreshold}
                onChange={setScoreThreshold}
                min={0}
                max={100}
                hint={`Re-scan hosts whose knowledge score is below this. Empty or 0: ${DEFAULT_SCORE_THRESHOLD}, plus hosts not identified yet.`}
              />
              <NumberField
                id={`${id}-staleness`}
                label="Max staleness (hours)"
                value={maxStaleness}
                onChange={setMaxStaleness}
                min={0}
                hint="Also re-scan hosts not seen within this many hours. Empty or 0: off."
              />
              <NumberField
                id={`${id}-limit`}
                label="Scans per run"
                value={limit}
                onChange={setLimit}
                min={0}
                max={MAX_SMART_SCAN_LIMIT}
                hint={`At most this many scans each run (up to ${MAX_SMART_SCAN_LIMIT}). Empty: the default batch size.`}
              />
            </fieldset>
          )}

          {/* Enabled */}
          <Checkbox id={`${id}-enabled`} checked={enabled} onChange={setEnabled} label="Enable this schedule" />

          {/* Inline error */}
          {error && (
            <p role="alert" className="text-xs text-danger">
              {error}
            </p>
          )}

          {/* Footer */}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="secondary" type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={!canSubmit} loading={isPending}>
              {mode === "create" ? "Create schedule" : "Save changes"}
            </Button>
          </div>
        </form>
      </div>
    </>
  );
}

// Backward-compat alias
export { ScheduleFormModal as CreateScheduleModal };
