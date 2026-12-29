import { DEVICE_TYPE_META, toDeviceType } from "../../lib/device-types";
import { typeLabel } from "./identity";
import type { HostResponse } from "./types";

/** A host's type with its icon, or a dash when the type is not known. */
export function HostType({ type }: { type: HostResponse["device_type"] }) {
  const known = toDeviceType(type);
  const { icon: Icon } = DEVICE_TYPE_META[known];
  return (
    <span className="whitespace-nowrap">
      {known !== "unknown" && (
        <Icon aria-hidden="true" className="mr-1.5 inline size-3.5 align-text-bottom text-text-muted" />
      )}
      {typeLabel(type)}
    </span>
  );
}
