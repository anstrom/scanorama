package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"

	"github.com/anstrom/scanorama/internal/devicetype"
)

// Pending conflicts exclude node evidence. Keep the current period of a
// possible floating address visible so that detection can settle its conflict.
var kubeInventorySQL = fmt.Sprintf(`
	WITH certs AS MATERIALIZED (
		SELECT c.host_id, c.port, c.authority_key_id, c.fingerprint, c.subject_cn, c.sans, c.ip_sans,
			(c.origin).observed_at AS seen
		FROM certificates c JOIN hosts ON hosts.id = c.host_id
		WHERE c.port IN (6443, 10250, %[3]s) AND NOT hosts.ip_vacated
		  AND (c.origin).address = hosts.ip_address
		  AND (c.origin).observed_at > $1 AND (c.origin).observed_at <= $2
		  AND (hosts.is_vip OR (hosts.mac_address <> (c.origin).mac) IS NOT TRUE)
		  AND %[1]s
	), candidates AS (
		SELECT host_id AS id FROM certs WHERE port IN (6443, 10250)
		UNION SELECT host_id FROM current_ports
			WHERE port = 10250 AND transport = 'tcp' AND state = 'open' AND observed_at > $1
	), selected AS (
		SELECT * FROM hosts WHERE NOT ip_vacated AND (
			kubernetes_role <> '' OR id IN (SELECT id FROM candidates)
			OR mac_address IN (SELECT mac_address FROM hosts JOIN candidates USING (id))
			OR ip_address IN (SELECT unnest(ip_sans) FROM certs WHERE port = 6443))
	)
	SELECT h.id, host(h.ip_address), COALESCE(h.mac_address::text,''), h.status = 'up', h.is_vip, h.vip_origin,
		EXISTS(SELECT 1 FROM host_mac_conflicts WHERE host_id = h.id),
		h.kubernetes_role, h.kubernetes_group, h.kubernetes_seen_at, h.kubernetes_platform,
		CASE WHEN h.os_source IN ('manual','confirmed') THEN COALESCE(h.os_name,'') ELSE '' END,
		array_append(ARRAY(SELECT r.fqdn FROM dns_zone_records r JOIN dns_zones z ON z.id = r.zone_id
			WHERE %[2]s AND r.record_type IN ('A','AAAA')), COALESCE(h.hostname,'')),
		p.seen, COALESCE(p.node,false), COALESCE(p.kubelet,false), COALESCE(p.proxy,false),
		COALESCE(p.health,false),
		COALESCE(c.port,0), COALESCE(c.authority_key_id,''), COALESCE(c.fingerprint,''), COALESCE(c.subject_cn,''),
		c.sans, ARRAY(SELECT host(ip) FROM unnest(c.ip_sans) ip), c.seen
	FROM selected h
	LEFT JOIN certs c ON c.host_id = h.id
	LEFT JOIN LATERAL (
		SELECT max(observed_at) FILTER (WHERE observed_at > $1) AS seen,
			bool_or(port IN (6443,2379,2380,10250,10256,50000,50001)) AS node,
			bool_or(port = 10250 AND observed_at > $1) AS kubelet,
			bool_or(port = 10256 AND observed_at > $1) AS proxy,
			bool_or(port = 4240 AND observed_at > $1) AS health
		FROM address_ports WHERE ip_address = h.ip_address AND period = address_period(h.ip_address)
			AND transport = 'tcp' AND state = 'open' AND observed_at <= $2
	) p ON true`, originAt("c.origin", "'tcp'", "c.port").current(), dnsZoneRecordOwner, osCertificatePorts())

func readKubernetes(ctx context.Context, tx *sql.Tx, w evidenceWindow) (kubeInventory, error) {
	rows, err := tx.QueryContext(ctx, kubeInventorySQL, w.since, w.until)
	if err != nil {
		return nil, sanitizeDBError("read Kubernetes evidence", err)
	}
	defer closeRows(rows)
	hosts := make(kubeInventory)
	for rows.Next() {
		h := &kubeHost{}
		var cert kubeCert
		var port int
		var pinnedOS string
		var previous, open, seen sql.NullTime
		err := rows.Scan(&h.id, &h.ip, &h.mac, &h.up, &h.vip, &h.origin, &h.conflict,
			&h.previous.role, &h.previous.group, &previous, &h.previous.platform, &pinnedOS, pq.Array(&h.names),
			&open, &h.nodePorts, &h.kubelet, &h.proxy, &h.health, &port, &cert.key, &cert.fingerprint, &cert.subject,
			pq.Array(&cert.names), pq.Array(&cert.ips), &seen)
		if err != nil {
			return nil, fmt.Errorf("scan Kubernetes evidence: %w", err)
		}
		h.previous.seen, h.openAt, cert.at = previous.Time, open.Time, seen.Time
		if existing := hosts[h.ip]; existing != nil {
			h = existing
		}
		hosts[h.ip] = h
		h.addCertificate(port, cert, pinnedOS)
	}
	return hosts, sanitizeDBError("iterate Kubernetes evidence", rows.Err())
}

const (
	apiServerPort = 6443
	kubeletPort   = 10250
	talosLinux    = "talos-linux"
)

func (h *kubeHost) addCertificate(port int, cert kubeCert, pinnedOS string) {
	switch port {
	case apiServerPort:
		h.api = cert
	case kubeletPort:
		h.agent = cert
	}
	if h.platform == "" {
		h.platform = devicetype.CertificateOS(devicetype.Port{Number: port, Protocol: ProtocolTCP}, cert.names)
	}
	if strings.EqualFold(strings.TrimSpace(pinnedOS), "Talos Linux") {
		h.platform = talosLinux
	}
}

// RefreshKubernetes reconciles one inventory snapshot. Lock only changes,
// in host order, and classify those hosts in the same transaction.
func (r *HostRepository) RefreshKubernetes(ctx context.Context, at time.Time) error {
	const attempts = 3
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := r.refreshKubernetes(ctx, at)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if pg := pq.As(err); pg == nil || pg.Code != pqerror.TRSerializationFailure || attempt == attempts {
			return err
		}
	}
}

func (r *HostRepository) refreshKubernetes(ctx context.Context, at time.Time) error {
	tx, err := r.db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return sanitizeDBError("begin Kubernetes refresh", err)
	}
	defer func() { _ = tx.Rollback() }()
	w := r.db.evidenceWindow(at)
	hosts, err := readKubernetes(ctx, tx, w)
	if err != nil {
		return err
	}
	found := hosts.detect()
	changed := make([]string, 0, len(hosts))
	for ip, h := range hosts {
		next := found[ip]
		if next.role == "" && h.keepsAddress(w) {
			next = h.previous
		}
		if next.role != "" {
			next.platform = h.platform
		}
		found[ip] = next
		if !h.previous.equal(next) {
			changed = append(changed, ip)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	slices.SortFunc(changed, func(a, b string) int { return slices.Compare(hosts[a].id[:], hosts[b].id[:]) })
	ids := make([]uuid.UUID, 0, len(changed))
	for _, ip := range changed {
		h := hosts[ip]
		if err := h.store(ctx, tx, found[ip]); err != nil {
			return err
		}
		ids = append(ids, h.id)
	}
	now := func() time.Time { return at }
	if _, err := r.refreshDeviceTypesTx(ctx, tx, ids, now, lockForDeviceTypeSQL); err != nil {
		return err
	}
	return sanitizeDBError("commit Kubernetes refresh", tx.Commit())
}

// keepsAddress holds a shared address through a missed scan. An open health port
// next to the API certificate means that the address may be the node itself.
func (h *kubeHost) keepsAddress(w evidenceWindow) bool {
	return h.previous.address() && w.contains(h.previous.seen) && h.allowed() && (!h.health || !h.apiServer())
}

func (h *kubeHost) store(ctx context.Context, tx *sql.Tx, m membership) error {
	_, err := tx.ExecContext(ctx, `UPDATE hosts SET kubernetes_role=$2, kubernetes_group=$3,
		kubernetes_seen_at=CASE WHEN $2<>'' THEN $4::timestamptz END, kubernetes_platform=$5 WHERE id=$1`,
		h.id, m.role, m.group, m.seen, m.platform)
	if err != nil {
		return sanitizeDBError("save Kubernetes role", err)
	}
	if h.origin == vipUser || (h.origin != vipDetected && !m.address()) {
		return nil
	}
	vip := m.address()
	reason := ""
	switch m.role {
	case clusterAddress:
		reason = "Kubernetes API certificates identify this shared address."
	case serviceAddress:
		reason = "Shares a Kubernetes node’s MAC address without its node services."
	}
	input := UpdateHostInput{IsVIP: &vip, VIPReason: &reason, detectedVIP: true}
	if err := updateHostFields(ctx, tx, h.id, input); err != nil {
		return err
	}
	return updateVIPConflicts(ctx, tx, h.id, &vip, h.vip)
}
