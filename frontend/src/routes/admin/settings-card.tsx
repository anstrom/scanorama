import { useId, useState } from "react";
import { Settings, Save, AlertTriangle } from "lucide-react";
import { useSettings, useUpdateSetting } from "../../api/hooks/use-dashboard";
import { Skeleton } from "../../components";
import { cn } from "../../lib/utils";
import { Button } from "../../components/button";
import { useToast } from "../../components/toast-provider";
import { useCan } from "../../lib/permissions";
import { IDENTITY_RANK_KEY } from "../../lib/identity-sources";
import { intBounds, settingError } from "./setting-validation";
import { NameSourceOrder } from "./name-source-order";

// ── Section 3 — Settings editor ───────────────────────────────────────────────

const SETTING_SECTIONS: Record<string, { label: string; keys: string[] }> = {
  scanning: {
    label: "Scanning",
    keys: [
      "smartscan.auto_full_tcp",
      "smartscan.full_tcp_max_ms_per_port",
      "smartscan.full_tcp_min_sample_ports",
      "smartscan.full_tcp_cooldown_days",
    ],
  },
  discovery: {
    label: "Discovery",
    keys: [
      "discovery.auto_enrich_new_hosts",
      "discovery.auto_scan_new_hosts",
      "discovery.auto_scan_max_hosts",
    ],
  },
  identity: {
    label: "Host Names",
    keys: [IDENTITY_RANK_KEY],
  },
  retention: {
    label: "Data Retention",
    keys: ["retention.auto_purge_days", "retention.max_scan_history"],
  },
};

// Keys that require server restart to take effect
const RESTART_REQUIRED = new Set<string>([]);

function SettingField({
  setting,
  readOnly,
}: {
  setting: { key: string; value: string; type: string; description: string };
  readOnly: boolean;
}) {
  const { toast } = useToast();
  const [localValue, setLocalValue] = useState(setting.value);
  const [dirty, setDirty] = useState(false);
  const { mutateAsync: updateSetting, isPending } = useUpdateSetting();

  const needsRestart = RESTART_REQUIRED.has(setting.key);
  const id = useId();
  const errorId = `${id}-error`;
  const error = settingError(setting.key, setting.type, localValue);
  const bounds = setting.type === "int" ? intBounds(setting.key) : undefined;

  function handleChange(v: string) {
    setLocalValue(v);
    setDirty(v !== setting.value);
  }

  async function handleSave() {
    // Serialize value correctly
    let jsonValue: string;
    if (setting.type === "bool") {
      jsonValue = localValue === "true" ? "true" : "false";
    } else if (setting.type === "int") {
      jsonValue = String(Number(localValue.trim()));
    } else {
      jsonValue = localValue;
    }
    try {
      await updateSetting({ key: setting.key, value: jsonValue });
      setDirty(false);
      toast.success("Setting saved.");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to save setting.");
    }
  }

  const label = setting.key.split(".").pop()!
    .replace(/_/g, " ")
    .replace(/\btcp\b/g, "TCP")
    .replace(/^./, (first) => first.toUpperCase());

  return (
    <div className="flex items-start gap-3 py-2.5 border-b border-border/40 last:border-0">
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-1.5 mb-0.5">
          <label
            htmlFor={id}
            className="text-xs font-medium text-text-primary"
          >
            {label}
          </label>
          {needsRestart && (
            <span
              title="Requires server restart"
              className="inline-flex items-center gap-0.5 text-[10px] text-warning"
            >
              <AlertTriangle className="h-3 w-3" />
              restart required
            </span>
          )}
        </div>
        {setting.description && (
          <p className="text-[11px] text-text-muted">{setting.description}</p>
        )}
        {error && (
          <p id={errorId} role="alert" className="text-[11px] text-danger">
            {error}
          </p>
        )}
      </div>
      <div className="flex items-center gap-2 shrink-0">
        {setting.type === "bool" ? (
          <select
            id={id}
            value={localValue}
            onChange={(e) => handleChange(e.target.value)}
            disabled={readOnly}
            className={cn(
              "px-2 py-1 text-xs rounded border border-border",
              "bg-surface text-text-primary",
              "focus:outline-none focus:ring-1 focus:ring-border",
            )}
          >
            <option value="true">Enabled</option>
            <option value="false">Disabled</option>
          </select>
        ) : (
          <input
            id={id}
            aria-invalid={error ? true : undefined}
            aria-describedby={error ? errorId : undefined}
            type={setting.type === "int" ? "number" : "text"}
            min={bounds?.min}
            max={bounds?.max}
            step={setting.type === "int" ? 1 : undefined}
            value={localValue}
            onChange={(e) => handleChange(e.target.value)}
            readOnly={readOnly}
            className={cn(
              "px-2 py-1 text-xs rounded border border-border w-28",
              "bg-surface text-text-primary placeholder:text-text-muted",
              "focus:outline-none focus:ring-1 focus:ring-border",
            )}
          />
        )}
        {!readOnly && (
          <Button
            onClick={() => void handleSave()}
            loading={isPending}
            disabled={!dirty || error !== null}
            icon={<Save className="h-3 w-3" />}
            className="text-xs h-7 px-2"
          >
            Save
          </Button>
        )}
      </div>
    </div>
  );
}

export function SettingsCard() {
  const { data: settings = [], isLoading, isError } = useSettings();
  const [activeTab, setActiveTab] = useState("scanning");
  const canEdit = useCan("PUT", "/admin/settings");
  const tabs = Object.entries(SETTING_SECTIONS);
  const activeSection = SETTING_SECTIONS[activeTab]!;
  const sectionSettings = settings.filter((s) =>
    activeSection.keys.includes(s.key),
  );

  return (
    <div className="bg-surface rounded-lg border border-border overflow-hidden">
      <div className="px-4 py-3 border-b border-border flex items-center gap-2">
        <Settings className="h-4 w-4 text-text-muted" />
        <span className="text-xs font-medium text-text-primary">
          Configuration
        </span>
      </div>

      {/* Tabs */}
      <div className="flex border-b border-border overflow-x-auto">
        {tabs.map(([key, { label }]) => (
          <button
            key={key}
            type="button"
            onClick={() => setActiveTab(key)}
            className={cn(
              "px-4 py-2 text-xs whitespace-nowrap transition-colors",
              activeTab === key
                ? "border-b-2 border-accent text-accent font-medium"
                : "text-text-muted hover:text-text-primary",
            )}
          >
            {label}
          </button>
        ))}
      </div>

      {/* Content */}
      <div className="px-4 py-2">
        {isLoading ? (
          <div className="space-y-3 py-2">
            {[1, 2, 3].map((i) => (
              <div key={i} className="flex items-center justify-between">
                <Skeleton className="h-3 w-40" />
                <Skeleton className="h-6 w-24" />
              </div>
            ))}
          </div>
        ) : isError && settings.length === 0 ? (
          <p className="text-xs text-danger py-4 text-center">Failed to load settings.</p>
        ) : sectionSettings.length === 0 ? (
          <p className="text-xs text-text-muted py-4 text-center">
            No settings available. Settings are loaded from the database.
          </p>
        ) : (
          <>
            {activeTab === "retention" && (
              <p className="text-[11px] text-text-muted py-2.5 border-b border-border/40">
                Cleanup runs at startup and every hour. The age limit covers scan
                results, discovery runs, host events and webhook logs. The scan
                limit covers only scan results. Set both to 0 to keep everything.
                Hosts, names, current ports and your decisions are never removed.
              </p>
            )}
            {sectionSettings.map((s) =>
              s.key === IDENTITY_RANK_KEY ? (
                <NameSourceOrder key={s.key} value={s.value} readOnly={!canEdit} />
              ) : (
                <SettingField key={s.key} setting={s} readOnly={!canEdit} />
              ),
            )}
          </>
        )}
      </div>
    </div>
  );
}
