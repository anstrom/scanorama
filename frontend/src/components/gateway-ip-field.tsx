import { cn } from "../lib/utils";

export interface GatewayIPFieldProps {
  id: string;
  value: string;
  onChange: (value: string) => void;
}

/** Optional gateway IP input shared by the add and edit network dialogs. */
export function GatewayIPField({ id, value, onChange }: GatewayIPFieldProps) {
  return (
    <div className="space-y-1.5">
      <label
        htmlFor={id}
        className="block text-xs font-medium text-text-primary"
      >
        Gateway IP{" "}
        <span className="text-text-muted font-normal">(optional)</span>
      </label>
      <input
        id={id}
        type="text"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder="192.168.1.1"
        className={cn(
          "w-full px-3 py-1.5 text-xs rounded border border-border font-mono",
          "bg-surface text-text-primary placeholder:text-text-muted",
          "focus:outline-none focus:ring-1 focus:ring-border",
        )}
      />
      <p className="text-xs text-text-muted">
        Router whose ARP table, read over SNMP, supplies MAC addresses and
        vendors for hosts the scanner cannot reach on its own segment.
      </p>
    </div>
  );
}
