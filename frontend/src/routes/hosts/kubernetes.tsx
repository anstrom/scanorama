import { Link } from "@tanstack/react-router";
import type { HostResponse } from "./types";

const roles = {
  control_plane: "Control plane",
  worker: "Worker",
  cluster_address: "Cluster address",
  service_address: "Service address",
};

export function KubernetesSection({ host }: { host: HostResponse }) {
  const { kubernetes: cluster, kubernetes_role: role } = host;
  if (!cluster || !role) return null;
  const names = host.is_vip
    ? host.name_candidates?.filter((item) => item.source === "dns_zone" && item.name)
    : undefined;
  return (
    <section aria-label="Kubernetes" className="space-y-2 border-b border-border py-3 text-xs wrap-anywhere">
      <h3 className="font-semibold text-text-primary">
        Kubernetes cluster{cluster.name && " " + cluster.name}
      </h3>
      <p className="text-text-secondary">{roles[role]}</p>
      {cluster.members.length > 0 && (
        <ul className="max-h-56 space-y-1.5 overflow-y-auto">
          {cluster.members.map((member) => (
            <li key={member.id} className="grid grid-cols-[6rem_minmax(0,1fr)] gap-x-2">
              <span className="text-text-muted">{roles[member.role]}</span>
              <div>
                <Link to="/hosts" search={{ hostId: member.id }} className="text-accent hover:underline">
                  {member.display_name !== member.ip_address && <>{member.display_name} </>}
                  <span className="font-mono">{member.ip_address}</span>
                </Link>
                {member.id === cluster.answering_node?.id && (
                  <p className="text-text-secondary">Answers for this address</p>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
      {host.is_vip && !cluster.answering_node && (
        <p className="text-text-muted">The current node is unknown.</p>
      )}
      {!!names?.length && (
        <div>
          <h4 className="font-medium text-text-primary">Service names</h4>
          <ul className="max-h-36 overflow-y-auto text-text-secondary">
            {names.map(({ name }) => <li key={name}>{name}</li>)}
          </ul>
        </div>
      )}
    </section>
  );
}
