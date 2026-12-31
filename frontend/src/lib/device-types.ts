import {
  Box,
  BrickWall,
  Boxes,
  Waypoints,
  CircleHelp,
  Cctv,
  Cpu,
  Gamepad2,
  HardDrive,
  Heater,
  House,
  Laptop,
  Layers,
  Monitor,
  Network,
  Phone,
  Printer,
  Router,
  Server,
  Smartphone,
  Tablet,
  Tv,
  WashingMachine,
  Watch,
  Wifi,
  Zap,
  type LucideIcon,
} from "lucide-react";
import type { components } from "../api/types";

type EvidenceSource = NonNullable<components["schemas"]["handlers.DeviceTypeEvidenceResponse"]["source"]>;

/** How each evidence source reads in the panel ("from OS guess: ..."). */
export const EVIDENCE_LABELS: Record<EvidenceSource, string> = {
  os_guess: "OS guess",
  os_report: "OS report",
  hardware_manual: "Hardware set manually",
  os_manual: "OS set or confirmed",
  vendor: "MAC vendor",
  mac_prefix: "MAC prefix",
  hostname: "hostname",
  name_port: "network name and open port",
  port: "open port",
  port_category: "port category",
  closed_port: "closed port",
  mdns: "mDNS service",
  mdns_model: "mDNS model",
  banner: "banner",
  snmp_sysdescr: "SNMP description",
  snmp_sysobjectid: "SNMP object ID",
  http_title: "web page title",
  cert_issuer: "TLS certificate issuer",
  structured: "device protocol",
  openwrt: "OpenWrt",
};

/** Device type as reported on host responses (mirrors internal/devicetype). */
export type DeviceType = NonNullable<
  components["schemas"]["handlers.HostResponse"]["device_type"]
>;

interface DeviceTypeMeta {
  label: string;
  icon: LucideIcon;
}

/** Display metadata for every device type, in the order editors list them. */
export const DEVICE_TYPE_META: Record<DeviceType, DeviceTypeMeta> = {
  router: { label: "Router", icon: Router },
  switch: { label: "Switch", icon: Network },
  access_point: { label: "Access point", icon: Wifi },
  firewall: { label: "Firewall", icon: BrickWall },
  server: { label: "Server", icon: Server },
  workstation: { label: "Workstation", icon: Monitor },
  laptop: { label: "Laptop", icon: Laptop },
  hypervisor: { label: "Hypervisor", icon: Layers },
  virtual_machine: { label: "Virtual machine", icon: Box },
  nas: { label: "NAS", icon: HardDrive },
  printer: { label: "Printer", icon: Printer },
  camera: { label: "Camera", icon: Cctv },
  phone: { label: "Phone", icon: Smartphone },
  tablet: { label: "Tablet", icon: Tablet },
  wearable: { label: "Wearable", icon: Watch },
  tv_media: { label: "TV / media", icon: Tv },
  iot: { label: "IoT", icon: Cpu },
  smart_home: { label: "Smart home", icon: House },
  appliance: { label: "Appliance", icon: WashingMachine },
  climate: { label: "Climate", icon: Heater },
  energy: { label: "Energy", icon: Zap },
  game_console: { label: "Game console", icon: Gamepad2 },
  voip: { label: "VoIP phone", icon: Phone },
  cluster_address: { label: "Cluster address", icon: Boxes },
  service_address: { label: "Service address", icon: Waypoints },
  unknown: { label: "Unknown", icon: CircleHelp },
};

/** Every device type, unknown last. */
export const DEVICE_TYPES = Object.keys(DEVICE_TYPE_META) as DeviceType[];

export function isDeviceType(value: unknown): value is DeviceType {
  return typeof value === "string" && value in DEVICE_TYPE_META;
}

/** Normalises an API value (possibly missing or unrecognised) to a DeviceType. */
export function toDeviceType(value: unknown): DeviceType {
  return isDeviceType(value) ? value : "unknown";
}

export function deviceTypeLabel(value: unknown): string {
  return DEVICE_TYPE_META[toDeviceType(value)].label;
}

/** Describes where a device type came from, for tooltips and helper text. */
export function deviceTypeProvenance(
  source?: string | null,
  confidence?: number | null,
): string {
  if (source === "manual") return "Set manually";
  if (source === "confirmed") return "Detected automatically, confirmed";
  if (source === "inferred") {
    return confidence != null && confidence > 0
      ? `Detected automatically (${confidence}% confidence)`
      : "Detected automatically";
  }
  return "Not classified yet";
}
