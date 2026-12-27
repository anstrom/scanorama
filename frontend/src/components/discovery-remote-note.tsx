import { cn } from "../lib/utils";

export const REMOTE_DISCOVERY_HINT =
  "Another machine ran this sweep with its own nmap and sent the report " +
  "(scanorama discover --local).";

// Marks a discovery job that another machine ran (the API's remote flag):
// what it found is what that machine could reach, not the server.
export function DiscoveryRemoteNote({
  remote,
  className,
}: {
  remote?: boolean;
  className?: string;
}) {
  if (!remote) return null;
  return (
    <span
      className={cn("text-[11px] text-text-muted", className)}
      title={REMOTE_DISCOVERY_HINT}
    >
      Remote
    </span>
  );
}
