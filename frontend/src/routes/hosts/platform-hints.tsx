import type { HostResponse } from "./types";

export function PlatformHints({ host }: { host: Pick<HostResponse, "platform_hints"> }) {
  const hints = host.platform_hints;
  if (!hints?.length) return null;
  return (
    <section aria-label="Platform hints" className="space-y-2 text-xs">
      <h3 className="font-medium text-text-primary">Possible platforms</h3>
      {hints.map(({ name, role, evidence }) => (
        <div key={name}>
          <div className="text-text-primary">{name}{role && ` · ${role}`}</div>
          <div className="text-text-muted break-words">{evidence.join(" · ")}</div>
        </div>
      ))}
      {hints.some(hint => hint.shared_address) && (
        <p className="text-text-secondary">
          This address is a VIP or shares a MAC. It may expose another node’s services.
        </p>
      )}
    </section>
  );
}
