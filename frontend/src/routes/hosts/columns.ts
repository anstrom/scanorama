import type { HostSortColumn } from "../../api/hooks/use-hosts";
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

/** The columns in the two lines phones show per host; the others are added on request. */
export const PHONE_COLUMNS = ["ip", "hostname", "device_type", "products"];

/** What the list can be sorted by. */
export const SORT_LABELS: Record<HostSortColumn, string> = {
  last_seen: "Last seen",
  first_seen: "First seen",
  display_name: "Name",
  ip_address: "Address",
  device_type: "Type",
  device_type_confidence: "Confidence",
  os_family: "OS",
  vendor: "Vendor",
  open_ports: "Ports",
  status: "Status",
  response_time_avg_ms: "Avg RTT",
  response_time_ms: "Last RTT",
  scan_ms_per_port: "Time/port",
  scan_duration_ms: "Scan time",
  scan_count: "Scans",
  knowledge_score: "Score",
  last_port_scan: "Port scanned",
};

/** Columns hidden by default that are shown while the list is sorted by them. */
export const SORTED_COLUMNS: Partial<Record<string, string>> = {
  status: "status",
  device_type_confidence: "confidence",
  response_time_avg_ms: "speed",
  scan_ms_per_port: "portTime",
  vendor: "vendor",
  os_family: "os",
  open_ports: "ports",
  scan_count: "scans",
  knowledge_score: "score",
  last_port_scan: "portScan",
};
