import type { components } from "../api/types";
import { deviceTypeLabel } from "./device-types";

type Summary = components["schemas"]["db.DeviceSummary"];

export function matchesDevice(device: Summary, term: string) {
  if (!term) return true;
  const includes = (value?: string) => value?.toLowerCase().includes(term);
  return (
    [
      device.name,
      device.id,
      ...(device.tags ?? []),
      device.manual_os_family,
      device.manual_device_type && deviceTypeLabel(device.manual_device_type),
    ].some(includes) ||
    device.addresses?.some((a) =>
      [
        a.address,
        a.mac,
        a.vendor,
        a.device_type && deviceTypeLabel(a.device_type),
      ].some(includes),
    )
  );
}
