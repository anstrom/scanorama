import { Check, Minus, Square, TriangleAlert } from "lucide-react";
import type {
  ServicesSmartRunCheck,
  ServicesSmartRunPorts,
  ServicesSmartRunStage,
} from "../../api/generated";
import { cn, formatDuration } from "../../lib/utils";

const OUTCOME_LABELS: Record<string, string> = {
  asked: "Asked",
  not_asked: "Not asked",
  no_reply: "No reply",
  answered: "Answered",
  known: "Already known",
};

const CHANGE_LABELS: Record<string, string> = {
  new: "New",
  changed: "Changed",
  same: "Same as before",
};

/** Above this many ports the blocks say nothing a count doesn't. */
const MAX_PORT_BLOCKS = 300;

export const SUMMARY_CLASS =
  "w-fit cursor-pointer rounded text-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent";

function StageMark({ state }: { state?: string }) {
  const icon = "size-3";
  return (
    <span
      aria-hidden="true"
      className={cn(
        "grid size-5.5 place-items-center rounded-full border-2 border-border bg-surface text-text-muted",
        state === "done" && "border-success bg-success text-surface",
        state === "running" && "border-action",
        state === "failed" && "border-warning text-warning",
      )}
    >
      {state === "done" && <Check className={icon} strokeWidth={3} />}
      {state === "running" && (
        <span className="size-2 animate-pulse rounded-full bg-action motion-reduce:animate-none" />
      )}
      {state === "skipped" && <Minus className={icon} />}
      {state === "stopped" && <Square className="size-2.5" />}
      {state === "failed" && <TriangleAlert className={icon} />}
    </span>
  );
}

/** One block per checked TCP port: new ones first and taller, then the other open ones. */
function PortBlocks({ checked, open, fresh }: { checked: number; open: number; fresh: number }) {
  return (
    <div aria-hidden="true" data-testid="port-blocks" className="flex flex-wrap items-end gap-0.75 pt-1">
      {Array.from({ length: checked }, (_, i) => (
        <i
          key={i}
          className={cn(
            "w-2.25 rounded-[1.5px]",
            i < fresh ? "h-4 bg-map-new" : i < open ? "h-3 bg-map-host" : "h-3 bg-map-void",
          )}
        />
      ))}
    </div>
  );
}

function PortLine({ protocol, ports }: { protocol: string; ports?: ServicesSmartRunPorts }) {
  if (!ports?.checked) return null;
  const open = ports.open ?? [];
  return (
    <p className="text-text-muted wrap-anywhere">
      {protocol}: {ports.checked} checked.
      {open.length > 0 && " Open: "}
      {open.map((port, i) => (
        <span key={port}>
          {i > 0 && ", "}
          {ports.new?.includes(port) ? (
            <strong className="font-semibold text-map-new">{port} (new)</strong>
          ) : (
            <span className="text-text-primary">{port}</span>
          )}
        </span>
      ))}
    </p>
  );
}

function CheckItem({ check }: { check: ServicesSmartRunCheck }) {
  const label = OUTCOME_LABELS[check.outcome ?? ""] ?? check.outcome;
  // "No reply." next to the label "No reply" would say it twice.
  const result = check.result === `${label}.` ? "" : check.result;
  return (
    <li className="space-y-0.5">
      <div className="flex justify-between gap-3">
        <span className="min-w-0 font-semibold text-text-primary wrap-anywhere">{check.name}</span>
        <span className="shrink-0 text-text-muted">{label}</span>
      </div>
      <p className="text-text-secondary wrap-anywhere">{check.description}</p>
      {result && <p className="text-text-primary wrap-anywhere">{result}</p>}
      {check.reason && <p className="text-text-muted wrap-anywhere">{check.reason}</p>}
      {!!check.ports?.length && (
        <ul className="space-y-0.5 pt-0.5">
          {check.ports.map((p) => (
            <li key={`${p.port}/${p.protocol}`} className="flex gap-2">
              <span className="w-18 shrink-0 font-mono text-text-muted">{p.port}/{p.protocol}</span>
              <span className="min-w-0 text-text-primary wrap-anywhere">
                {p.result || (OUTCOME_LABELS[p.outcome ?? ""] ?? p.outcome)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function stageStatus({ state, duration_ms: ms }: ServicesSmartRunStage): string {
  switch (state) {
    case "done":
      return ms == null ? "Done" : formatDuration(ms);
    case "running":
      return "Running";
    case "skipped":
      return "Skipped";
    case "stopped":
      return "Stopped";
    case "not_started":
      return "Not started";
    case "failed":
      return ms == null ? "Failed" : `Failed after ${formatDuration(ms)}`;
    default:
      return "Waiting";
  }
}

const CHANGE_COLORS: Record<string, string> = {
  new: "font-semibold text-map-new",
  changed: "font-semibold text-success",
};

/** One question of a Smart Scan run. The texts come from the API. */
export function SmartScanStage({ stage }: { stage: ServicesSmartRunStage }) {
  const { state, tcp } = stage;
  const begun = state !== "waiting" && state !== "not_started";
  const quiet = !begun || state === "skipped";
  const change = CHANGE_LABELS[stage.change ?? ""];
  const tcpChecked = tcp?.checked ?? 0;
  return (
    <li
      aria-current={state === "running" ? "step" : undefined}
      className={cn(
        "relative grid grid-cols-[1.375rem_minmax(0,1fr)] gap-3 pb-5 last:pb-0",
        "not-last:before:absolute not-last:before:top-6 not-last:before:bottom-0 not-last:before:left-2.5 not-last:before:w-0.5 not-last:before:bg-border",
      )}
    >
      <StageMark state={state} />
      <div className="min-w-0 space-y-1">
        <div className="flex items-baseline justify-between gap-3">
          <h3 className={cn("text-sm", quiet ? "font-medium text-text-muted" : "font-semibold text-text-primary")}>
            {stage.question}
          </h3>
          <span className={cn("shrink-0 tabular-nums", state === "failed" ? "text-warning" : "text-text-muted")}>
            {stageStatus(stage)}
          </span>
        </div>
        {stage.reason && (
          <p className={cn("wrap-anywhere", quiet ? "text-text-muted" : "text-text-secondary")}>{stage.reason}</p>
        )}
        {(stage.result || change) && (
          <p className="text-text-primary wrap-anywhere">
            {stage.result}{" "}
            {change && (
              <span className={CHANGE_COLORS[stage.change ?? ""] ?? "text-text-muted"}>{change}.</span>
            )}
          </p>
        )}
        {tcpChecked > 0 && tcpChecked <= MAX_PORT_BLOCKS && (
          <PortBlocks checked={tcpChecked} open={tcp?.open?.length ?? 0} fresh={tcp?.new?.length ?? 0} />
        )}
        <PortLine protocol="TCP" ports={tcp} />
        <PortLine protocol="UDP" ports={stage.udp} />
        {begun && !!stage.checks?.length && (
          <details className="pt-1">
            <summary className={SUMMARY_CLASS}>{state === "skipped" ? "What this step checks" : "How this was checked"}</summary>
            <ul className="mt-2 space-y-3 border-l-2 border-border pl-3">
              {stage.checks.map((check) => <CheckItem key={check.id} check={check} />)}
            </ul>
          </details>
        )}
      </div>
    </li>
  );
}
