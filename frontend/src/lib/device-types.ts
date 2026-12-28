import {
  BrickWall,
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
  Wifi,
  Zap,
  type LucideIcon,
} from "lucide-react";
import type { components } from "../api/types";

type EvidenceSource = NonNullable<components["schemas"]["handlers.DeviceTypeEvidenceResponse"]["source"]>;

/** How each evidence source reads in the panel ("from OS guess: ..."). */
export const EVIDENCE_LABELS: Record<EvidenceSource, string> = {
  os_guess: "OS guess",
  os_manual: "OS set or confirmed",
  vendor: "MAC vendor",
  mac_prefix: "MAC prefix",
  hostname: "hostname",
  port: "open port",
  port_category: "port category",
  closed_port: "closed port",
  mdns: "mDNS service",
  mdns_model: "mDNS model",
  banner: "banner",
  snmp_sysdescr: "SNMP description",
  snmp_sysobjectid: "SNMP object ID",
  http_title: "web page title",
  structured: "device protocol",
  openwrt: "OpenWrt",
};

/** Device type as reported on host responses (mirrors internal/devicetype). */
export type DeviceType = NonNullable<
  components["schemas"]["handlers.HostResponse"]["device_type"]
>;

/** Where a host's device type came from. */
export type DeviceTypeSource = "inferred" | "confirmed" | "manual";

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
  nas: { label: "NAS", icon: HardDrive },
  printer: { label: "Printer", icon: Printer },
  camera: { label: "Camera", icon: Cctv },
  phone: { label: "Phone", icon: Smartphone },
  tablet: { label: "Tablet", icon: Tablet },
  tv_media: { label: "TV / media", icon: Tv },
  iot: { label: "IoT", icon: Cpu },
  smart_home: { label: "Smart home", icon: House },
  appliance: { label: "Appliance", icon: WashingMachine },
  climate: { label: "Climate", icon: Heater },
  energy: { label: "Energy", icon: Zap },
  game_console: { label: "Game console", icon: Gamepad2 },
  voip: { label: "VoIP phone", icon: Phone },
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

interface TypedHost {
  device_type?: string | null;
  device_type_source?: string | null;
}

/**
 * Picks one device type for a device from its attached hosts: a manual type
 * wins, then a confirmed one, then the most common classified type (ties go to the earlier host),
 * else unknown.
 */
export function deviceTypeForHosts(hosts: TypedHost[]): {
  type: DeviceType;
  source: DeviceTypeSource | null;
} {
  for (const source of ["manual", "confirmed"] as const) {
    const host = hosts.find(
      (h) => h.device_type_source === source && isDeviceType(h.device_type),
    );
    if (host) return { type: toDeviceType(host.device_type), source };
  }

  const counts = new Map<DeviceType, number>();
  for (const h of hosts) {
    const t = toDeviceType(h.device_type);
    if (t !== "unknown") counts.set(t, (counts.get(t) ?? 0) + 1);
  }
  let best: DeviceType = "unknown";
  let bestCount = 0;
  for (const [t, n] of counts) {
    if (n > bestCount) {
      best = t;
      bestCount = n;
    }
  }
  return { type: best, source: best === "unknown" ? null : "inferred" };
}
