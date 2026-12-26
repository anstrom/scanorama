import type { ColumnDef } from "../../components/column-toggle";

/** The columns of the hosts table, in the order of the column menu. */
export const HOST_COLUMNS: ColumnDef[] = [
  { key: "ip", label: "IP Address", alwaysVisible: true },
  { key: "hostname", label: "Name" },
  { key: "status", label: "Status", alwaysVisible: true },
  { key: "device_type", label: "Type" },
  { key: "confidence", label: "Confidence" },
  { key: "speed", label: "Avg RTT" },
  { key: "portTime", label: "Time/port", defaultVisible: false },
  { key: "os", label: "OS" },
  { key: "mac", label: "MAC Address" },
  { key: "vendor", label: "Vendor" },
  { key: "ports", label: "Open Ports" },
  { key: "tags", label: "Tags" },
  { key: "last_seen", label: "Last Seen" },
  { key: "scans", label: "Scans" },
];
