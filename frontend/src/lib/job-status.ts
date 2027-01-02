/**
 * The status to show for a scan or discovery. The server stores one that was
 * stopped on request as failed and says so in `stopped`.
 */
export function jobStatus(job: { status?: string; stopped?: boolean }): string {
  return job.stopped ? "stopped" : (job.status ?? "unknown");
}
