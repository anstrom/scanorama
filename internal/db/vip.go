package db

func (in UpdateHostInput) vipOrigin() string {
	if !in.detectedVIP {
		return vipUser
	}
	if *in.IsVIP {
		return vipDetected
	}
	return ""
}

// Only use the OS as VM evidence when no other live address may own the NIC.
// Evaluate against all hosts, independently of list filtering and pagination.
const sharedMACSQL = `EXISTS (SELECT 1 FROM hosts peer
 WHERE peer.mac_address=h.mac_address AND peer.id<>h.id AND peer.status='up'
 AND NOT peer.ip_vacated AND NOT peer.is_vip)`

// vipHintSQL is evaluated only for host detail. Count distinct observations,
// including unresolved conflicts, that can be attributed to live nodes. A
// confirmed VIP is not itself evidence that its backing node is another VIP.
const vipHintSQL = `CASE
	WHEN h.is_vip OR h.ip_vacated THEN ''
	WHEN (
		SELECT count(DISTINCT observed.mac)
		FROM (
			SELECT h.mac_address AS mac
			UNION ALL SELECT mac_address FROM host_known_macs WHERE host_id = h.id
			UNION ALL SELECT reported_mac FROM host_mac_conflicts WHERE host_id = h.id
		) observed
		JOIN LATERAL (
			SELECT id FROM hosts WHERE mac_address = observed.mac
			UNION ALL SELECT host_id FROM host_known_macs WHERE mac_address = observed.mac
		) owner ON true
		JOIN hosts node ON node.id = owner.id
		WHERE node.ip_address <> h.ip_address AND node.status = 'up'
		  AND NOT node.ip_vacated AND NOT node.is_vip
	) >= 2 THEN 'Multiple MACs belong to other active hosts'
	WHEN h.status = 'up' AND EXISTS (
		SELECT 1 FROM hosts node
		WHERE node.mac_address = h.mac_address AND node.ip_address <> h.ip_address
		  AND node.status = 'up' AND NOT node.ip_vacated AND NOT node.is_vip
		  AND NULLIF(lower(rtrim(btrim(node.hostname), '.')), '') <>
		      NULLIF(lower(rtrim(btrim(h.hostname), '.')), '')
	) THEN 'MAC shared with another active IP with a different hostname'
	ELSE ''
END`
