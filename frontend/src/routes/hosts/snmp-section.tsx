import { cn } from "../../lib/utils";
import { MetaRow } from "./meta-row";
import type { HostWithDetails } from "./types";

/** Formats a byte count as a compact human-readable string (KB/MB/GB). */
function formatBytes(bytes: number): string {
  if (bytes >= 1_000_000_000) return `${(bytes / 1_000_000_000).toFixed(1)} GB`;
  if (bytes >= 1_000_000) return `${(bytes / 1_000_000).toFixed(1)} MB`;
  if (bytes >= 1_000) return `${(bytes / 1_000).toFixed(1)} KB`;
  return `${bytes} B`;
}

/** Converts SNMP sysUptime centiseconds to a human-readable string. */
function formatSNMPUptime(cs: number): string {
  const totalSeconds = Math.floor(cs / 100);
  const days = Math.floor(totalSeconds / 86400);
  const hours = Math.floor((totalSeconds % 86400) / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const parts: string[] = [];
  if (days > 0) parts.push(`${days}d`);
  if (hours > 0) parts.push(`${hours}h`);
  parts.push(`${minutes}m`);
  return parts.join(" ");
}

/** The Overview tab's SNMP summary; renders nothing without SNMP data. */
export function SNMPSection({
  host: h,
  onShowInterfaces,
}: {
  host: HostWithDetails;
  onShowInterfaces: () => void;
}) {
  return (
    <>
          {/* SNMP Data */}
          {h.snmp_data && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                SNMP Device Info
              </h3>
              <div className="space-y-1.5">
                {h.snmp_data.sys_name && (
                  <MetaRow label="System Name" value={h.snmp_data.sys_name} />
                )}
                {h.snmp_data.sys_descr && (
                  <MetaRow label="Description" value={h.snmp_data.sys_descr} />
                )}
                {h.snmp_data.sys_location && (
                  <MetaRow label="Location" value={h.snmp_data.sys_location} />
                )}
                {h.snmp_data.sys_contact && (
                  <MetaRow label="Contact" value={h.snmp_data.sys_contact} />
                )}
                {h.snmp_data.sys_uptime_cs != null && (
                  <MetaRow
                    label="Uptime"
                    value={formatSNMPUptime(h.snmp_data.sys_uptime_cs)}
                  />
                )}
                {h.snmp_data.interfaces && h.snmp_data.interfaces.length > 0 && (
                  <MetaRow
                    label="Interfaces"
                    value={
                      <button
                        type="button"
                        onClick={onShowInterfaces}
                        className="text-accent hover:underline"
                      >
                        {h.snmp_data.if_count ?? h.snmp_data.interfaces.length} interfaces →
                      </button>
                    }
                  />
                )}
              </div>
            </section>
          )}
    </>
  );
}

/** The Interfaces tab: the host's SNMP interface table. */
export function InterfacesSection({ host: h }: { host: HostWithDetails }) {
  return (
    <>
          {/* Interfaces tab */}
          {h.snmp_data?.interfaces && (
            <section>
              <h3 className="text-xs font-medium text-text-primary mb-3">
                Network Interfaces ({h.snmp_data.if_count ?? h.snmp_data.interfaces.length})
              </h3>
              <div className="overflow-x-auto -mx-1">
                <table className="w-full text-xs border-collapse">
                  <thead>
                    <tr className="text-left text-text-muted border-b border-border">
                      <th className="pb-2 pr-3 font-medium">Name</th>
                      <th className="pb-2 pr-3 font-medium">Admin</th>
                      <th className="pb-2 pr-3 font-medium">Status</th>
                      <th className="pb-2 pr-3 font-medium">Speed</th>
                      <th className="pb-2 pr-3 font-medium">MAC</th>
                      <th className="pb-2 pr-3 font-medium">RX</th>
                      <th className="pb-2 font-medium">TX</th>
                    </tr>
                  </thead>
                  <tbody>
                    {h.snmp_data.interfaces.map((iface, idx) => (
                      <tr
                        key={iface.name || String(idx)}
                        className="border-b border-border/40 last:border-0 align-top"
                      >
                        <td className="py-2 pr-3 font-mono text-text-primary">
                          {iface.name || `if${idx + 1}`}
                        </td>
                        <td className="py-2 pr-3">
                          <span
                            className={cn(
                              "inline-block w-1.5 h-1.5 rounded-full",
                              iface.admin_status === "up"
                                ? "bg-green-500"
                                : iface.admin_status === "down"
                                  ? "bg-red-500"
                                  : "bg-border",
                            )}
                            title={iface.admin_status ?? "unknown"}
                          />
                        </td>
                        <td className="py-2 pr-3">
                          <span
                            className={cn(
                              "inline-block px-1.5 py-0.5 rounded text-[10px] font-medium",
                              iface.status === "up"
                                ? "bg-green-500/10 text-green-400"
                                : iface.status === "down"
                                  ? "bg-red-500/10 text-red-400"
                                  : "bg-border/40 text-text-muted",
                            )}
                          >
                            {iface.status ?? "—"}
                          </span>
                        </td>
                        <td className="py-2 pr-3 text-text-secondary tabular-nums whitespace-nowrap">
                          {iface.speed_mbps != null && iface.speed_mbps > 0
                            ? iface.speed_mbps >= 1000
                              ? `${iface.speed_mbps / 1000} Gbps`
                              : `${iface.speed_mbps} Mbps`
                            : "—"}
                        </td>
                        <td className="py-2 pr-3 font-mono text-text-muted whitespace-nowrap">
                          {iface.mac || "—"}
                        </td>
                        <td className="py-2 pr-3 text-text-muted tabular-nums whitespace-nowrap">
                          {iface.rx_bytes != null && iface.rx_bytes > 0
                            ? formatBytes(iface.rx_bytes)
                            : "—"}
                        </td>
                        <td className="py-2 text-text-muted tabular-nums whitespace-nowrap">
                          {iface.tx_bytes != null && iface.tx_bytes > 0
                            ? formatBytes(iface.tx_bytes)
                            : "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}
    </>
  );
}
