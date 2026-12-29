package db

import (
	"context"

	"github.com/google/uuid"
)

type KubernetesMember struct {
	LinkedHost
	Role    string
	Answers bool
}

// KubernetesMembers reads the current MACs with the links. A previous owner is not a fallback.
func (r *IdentityRepository) KubernetesMembers(ctx context.Context, id uuid.UUID) ([]KubernetesMember, error) {
	const query = `SELECT peer.id,host(peer.ip_address),peer.kubernetes_role,
		COALESCE(h.is_vip AND h.status='up' AND peer.status='up'
			AND peer.kubernetes_role IN ('worker','control_plane') AND NOT peer.is_vip
			AND h.mac_address=peer.mac_address AND NOT EXISTS(
				SELECT 1 FROM host_mac_conflicts WHERE host_id=peer.id), false)
		FROM hosts h JOIN hosts peer ON h.kubernetes_group=peer.kubernetes_group
		WHERE h.id=$1 AND h.kubernetes_group<>'' AND NOT h.ip_vacated AND NOT peer.ip_vacated
		ORDER BY peer.ip_address`
	rows, err := r.database.QueryContext(ctx, query, id)
	if err != nil {
		return nil, sanitizeDBError("read Kubernetes members", err)
	}
	defer closeRows(rows)
	members := make([]KubernetesMember, 0)
	for rows.Next() {
		var m KubernetesMember
		if err := rows.Scan(&m.ID, &m.IPAddress, &m.Role, &m.Answers); err != nil {
			return nil, sanitizeDBError("scan Kubernetes member", err)
		}
		members = append(members, m)
	}
	return members, sanitizeDBError("iterate Kubernetes members", rows.Err())
}
