import type { ColumnDef } from "../../components/column-toggle";

/** The columns of the hosts table, in the order of the column menu. */
export const HOST_COLUMNS: ColumnDef[] = [
  { key: "ip", label: "IP Address", alwaysVisible: true },
  { key: "hostname", label: "Name" },
  { key: "status", label: "Status", alwaysVisible: true },
  { key: "device_type", label: "Type" },
  { key: "products", label: "Device" },
  { key: "confidence", label: "Confidence" },
  { key: "speed", label: "Avg RTT" },
  { key: "portTime", label: "Time/port", defaultVisible: false },
  { key: "os", label: "OS" },
  { key: "software", label: "Software" },
  { key: "mac", label: "MAC Address" },
  { key: "vendor", label: "Vendor" },
  { key: "ports", label: "Open Ports" },
  { key: "tags", label: "Tags" },
  { key: "last_seen", label: "Last Seen" },
  { key: "scans", label: "Scans" },
  { key: "score", label: "Score", defaultVisible: false },
  { key: "portScan", label: "Port scanned", defaultVisible: false },
];

/** Columns hidden by default that are shown while the list is sorted by them. */
export const SORTED_COLUMNS: Partial<Record<string, string>> = {
  knowledge_score: "score",
  last_port_scan: "portScan",
};
