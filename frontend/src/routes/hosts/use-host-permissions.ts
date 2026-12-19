import { useCan } from "../../lib/permissions";

/** Which host list actions this session's role allows. */
export function useHostPermissions() {
  const canBulkClassify = useCan("POST", "/hosts/bulk/device-type");
  const canBulkOS = useCan("POST", "/hosts/bulk/os");
  const canBulkDelete = useCan("DELETE", "/hosts");
  const canAddToGroup = useCan("POST", "/groups/x/hosts");
  const canScan = useCan("POST", "/scans");
  return {
    canEditHosts: useCan("PUT", "/hosts/x"),
    canReclassify: useCan("POST", "/hosts/device-type/reclassify"),
    canBulkClassify,
    canBulkOS,
    canBulkDelete,
    canAddToGroup,
    canScan,
    // Selecting hosts only feeds the bulk actions; without any, hide it.
    canSelect:
      canBulkClassify || canBulkOS || canBulkDelete || canAddToGroup || canScan,
  };
}
