import type { components } from "../../api/types";

export type HostResponse = components["schemas"]["handlers.HostResponse"];

export interface PortInfo {
  port?: number;
  protocol?: string;
  state?: string;
  service?: string;
  last_seen?: string;
}

/** Extended host shape — includes fields the API returns but the generated schema omits */
export type PortBanner = {
  id: string;
  host_id: string;
  port: number;
  protocol: string;
  raw_banner?: string;
  service?: string;
  version?: string;
  scanned_at: string;
};

export type TLSCertificate = {
  id: string;
  host_id: string;
  port: number;
  subject_cn?: string;
  sans?: string[];
  issuer?: string;
  not_before?: string;
  not_after?: string;
  key_type?: string;
  tls_version?: string;
  raw_banner?: string;
  scanned_at: string;
};

export type HostWithDetails = HostResponse & {
  ports?: PortInfo[];
  /** Ports whose latest state is open (list and detail agree). */
  open_ports?: number;
  /** Every port ever observed, whatever its latest state. */
  observed_ports?: number;
  os_family?: string;
  os_name?: string;
  os_version_detail?: string;
  os_confidence?: number;
  vendor?: string;
  response_time_ms?: number | null;
  response_time_min_ms?: number | null;
  response_time_max_ms?: number | null;
  response_time_avg_ms?: number | null;
  timeout_count?: number;
  groups?: Array<{ id: string; name: string; color?: string }>;
  dns_records?: Array<{
    id: string;
    record_type: string;
    value: string;
    ttl?: number;
    resolved_at: string;
  }>;
  banners?: PortBanner[];
  certificates?: TLSCertificate[];
  snmp_data?: SNMPData | null;
  device_id?: string;
  device_name?: string;
};

export interface SNMPInterface {
  name?: string;
  admin_status?: string;
  status?: string;
  speed_mbps?: number;
  mac?: string;
  rx_bytes?: number;
  tx_bytes?: number;
}

export interface SNMPData {
  sys_name?: string;
  sys_descr?: string;
  sys_location?: string;
  sys_contact?: string;
  sys_uptime_cs?: number;
  if_count?: number;
  interfaces?: SNMPInterface[];
  collected_at?: string;
}
