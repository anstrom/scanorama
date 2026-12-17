import { cn } from "../lib/utils";

// A failed discovery job's reason (the API's last_error), one line in a list;
// the full text is in the title.
export function DiscoveryJobError({
  error,
  className,
}: {
  error?: string;
  className?: string;
}) {
  if (!error) return null;
  return (
    <p
      className={cn("text-[11px] text-danger truncate max-w-xs", className)}
      title={error}
    >
      {error}
    </p>
  );
}
