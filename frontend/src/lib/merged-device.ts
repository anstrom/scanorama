// A merge keeps the predecessor's history under the surviving device; each row
// still names the device it was recorded for.
export function isFromPredecessor(
  deviceId: string,
  recordedId: string | null | undefined,
): recordedId is string {
  return !!recordedId && recordedId !== deviceId;
}
