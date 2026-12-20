package db

// Both reports must be from the same active network. Use only an earlier
// completed run during this uninterrupted link, never the host's current
// MAC or the device's MAC list alone. Preserve any ambiguity for review.
const moveEvidenceSQL = decisionDevicesCTE + `
SELECT a.id, p.run_id
FROM hosts h
JOIN devices d ON d.id=h.device_id
JOIN device_address_assignments a ON a.host_id=h.id AND a.device_id=h.device_id
    AND a.ended_at IS NULL AND a.ip_address=h.ip_address
JOIN networks n ON n.id=$6 AND n.cidr=$7::cidr AND n.is_active AND n.scan_enabled
JOIN host_observations p ON p.host_id=h.id AND p.observation_kind='discovery'
    AND p.observed_ip=h.ip_address AND p.device_id_at_observation=h.device_id
    AND p.observed_network_id=n.id AND p.observed_network=n.cidr
    AND p.discovery_response='arp-response' AND p.observed_mac=h.mac_address
JOIN discovery_jobs j ON j.id=p.run_id AND j.network_id=n.id AND j.network=n.cidr
    AND j.status='completed' AND j.completed_at < $8 AND j.method=p.discovery_method AND NOT j.unprivileged
    AND (COALESCE(j.started_at,j.created_at) <= p.observed_at
        OR p.observed_at = date_trunc('second', COALESCE(j.started_at,j.created_at)))
WHERE h.id=$1 AND h.device_id=$2 AND h.mac_address=$3 AND h.retired_at IS NULL
    AND h.last_seen < $8 AND h.ignore_scanning IS NOT TRUE AND h.exclude_scheduled_scans IS NOT TRUE
    AND COALESCE(h.device_type,'') NOT IN ('router','switch','access_point','firewall')
    AND COALESCE(d.manual_device_type,'') NOT IN ('router','switch','access_point','firewall')
    AND p.observed_at >= COALESCE(a.linked_at,a.recorded_at)
    AND p.observed_at <= p.recorded_at AND p.recorded_at <= j.completed_at
    AND p.observed_at < $9 AND $9::timestamptz <= clock_timestamp() AND p.run_id <> $10
    AND EXISTS (SELECT 1 FROM discovery_jobs WHERE id=$10 AND NOT unprivileged
        AND COALESCE(started_at,created_at) IS NOT NULL)
    AND NOT EXISTS (SELECT 1 FROM discovery_jobs WHERE id<>$10 AND status='running' AND network && n.cidr)
    AND EXISTS (SELECT 1 FROM device_known_macs WHERE mac_address=$3 AND device_id=$2 AND last_seen < $8)
    AND NOT EXISTS (SELECT 1 FROM host_address_review WHERE address=h.ip_address)
    AND NOT EXISTS (SELECT 1 FROM shared_discovery_macs WHERE observed_mac=$3)
    AND NOT EXISTS (SELECT 1 FROM hosts WHERE mac_address=$3 AND retired_at IS NULL AND id NOT IN ($1,$4))
    AND NOT EXISTS (SELECT 1 FROM host_observations WHERE host_id=$1 AND (observed_at >= $8 OR recorded_at >= $8))
    AND NOT EXISTS (SELECT 1 FROM host_observations WHERE observation_kind='discovery' AND observed_mac=$3
        AND host_id<>$1)
    AND NOT EXISTS (SELECT 1 FROM host_address_candidates
        WHERE host_id=$1 OR discovery_candidate_mac(candidate_evidence)=$3)
    -- An address may have been detached, rejected or replaced and then deleted.
    -- Check durable snapshots, even when no current host remains at the new IP.
    AND NOT EXISTS (SELECT 1 FROM device_address_assignments
        WHERE ip_address >>= $5::inet AND host(ip_address)::inet=$5)
    AND NOT EXISTS (SELECT 1 FROM device_suggestion_decisions
        WHERE observed_ip=$5 AND device_id IN (SELECT id FROM history_devices) AND action='keep_separate')
    AND NOT EXISTS (SELECT 1 FROM host_identity_decisions WHERE action='keep_separate'
        AND superseded_at IS NULL AND (ip_low=$5 OR ip_high=$5))
    AND NOT EXISTS (SELECT 1 FROM host_address_decisions
        WHERE observed_ip=$5 OR (action='keep_separate' AND discovery_candidate_mac(candidate_evidence)=$3))
ORDER BY p.observed_at DESC, p.run_id DESC LIMIT 1`
