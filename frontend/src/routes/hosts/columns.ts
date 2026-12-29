import type { ColumnDef } from "../../components/column-toggle";

/** The columns of the hosts table, in the order of the column menu. */
export const HOST_COLUMNS: ColumnDef[] = [
  { key: "ip", label: "Address", alwaysVisible: true },
  { key: "hostname", label: "Name" },
  { key: "status", label: "Status", defaultVisible: false },
  { key: "device_type", label: "Type" },
  { key: "products", label: "Device" },
  { key: "confidence", label: "Confidence", defaultVisible: false },
  { key: "speed", label: "Avg RTT", defaultVisible: false },
  { key: "portTime", label: "Time/port", defaultVisible: false },
  { key: "os", label: "OS" },
  { key: "software", label: "Software", defaultVisible: false },
  { key: "mac", label: "MAC Address", defaultVisible: false },
  { key: "vendor", label: "Vendor", defaultVisible: false },
  { key: "ports", label: "Ports" },
  { key: "tags", label: "Tags", defaultVisible: false },
  { key: "last_seen", label: "Last seen" },
  { key: "scans", label: "Scans", defaultVisible: false },
  { key: "score", label: "Score", defaultVisible: false },
  { key: "portScan", label: "Port scanned", defaultVisible: false },
];

/** Columns hidden by default that are shown while the list is sorted by them. */
export const SORTED_COLUMNS: Partial<Record<string, string>> = {
  status: "status",
  device_type_confidence: "confidence",
  response_time_avg_ms: "speed",
  scan_ms_per_port: "portTime",
  vendor: "vendor",
  scan_count: "scans",
  knowledge_score: "score",
  last_port_scan: "portScan",
};
