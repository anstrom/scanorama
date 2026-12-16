-- Migration 044: remove phantom host rows left by -Pn scans
--
-- Before #1275 every scan ran nmap with -Pn and took nmap's word that each
-- target was up (reason "user-set"), even when nothing answered. Such a scan
-- stored a host row with only filtered port results for every unused address,
-- flipped it up and later back down. Migration 042 keeps those rows because
-- they have an up status event; this removes them.
--
-- A row is removed only when every check below holds. Anything else keeps it.
--
-- Phantom:
--   - its status is down or unknown (up and gone rows are never touched);
--   - it has port results, and every one of them is filtered: no port ever
--     answered open or closed. Status events and previous_status are not
--     checked, because the -Pn scans wrote those too;
--   - nothing else ever answered for it: no discovery (discovery_method,
--     discovery_count), no timeout events, no response times, MAC address,
--     vendor, mDNS name or OS data.
--
-- Nothing attached (as in 042):
--   - no port_banners, certificates, host_snmp_data, device_suggestions,
--     host_history, alert rules or group memberships;
--   - no tags, notes, custom name, device link, manual or inferred device
--     type, or ignore_scanning flag;
--   - no hostname, unless it is a PTR name with a matching PTR record in
--     host_dns_records: hostname_source alone is not trusted, because
--     migration 027 marked every existing hostname 'ptr', user-typed ones
--     included, and nothing updates it when a user edits the hostname.
--
-- Known limit: a real host seen only by -Pn scans and never by discovery,
-- whose firewall drops every probe or rejects it with an ICMP error, looks
-- the same: its port results are stored as plain filtered either way. If it
-- is down or unknown now it is removed too, and it comes back as soon as it
-- answers a scan or discovery.
--
-- port_scans, host_dns_records and host_status_events rows go with the
-- host (ON DELETE CASCADE).
-- The network host count trigger is switched off for the delete and the
-- counts are recomputed once afterwards, as in migration 042. The migration
-- runs in one transaction, so the trigger is never left off.

ALTER TABLE hosts DISABLE TRIGGER trigger_update_network_counts_delete;

DELETE FROM hosts h
WHERE h.status IN ('down', 'unknown')
  AND EXISTS (SELECT 1 FROM port_scans ps WHERE ps.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM port_scans ps WHERE ps.host_id = h.id AND ps.state IS DISTINCT FROM 'filtered')
  AND NOT EXISTS (SELECT 1 FROM host_timeout_events te WHERE te.host_id = h.id)
  AND h.discovery_method IS NULL
  AND COALESCE(h.discovery_count, 0) = 0
  AND h.timeout_count = 0
  AND h.response_time_ms IS NULL AND h.response_time_min_ms IS NULL
  AND h.response_time_max_ms IS NULL AND h.response_time_avg_ms IS NULL
  AND h.mac_address IS NULL AND h.vendor IS NULL AND h.mdns_name IS NULL
  AND h.os_family IS NULL AND h.os_name IS NULL AND h.os_version IS NULL
  AND h.os_detected_at IS NULL AND h.os_details IS NULL
  AND h.os_confidence IS NULL AND h.os_method IS NULL
  AND NOT EXISTS (SELECT 1 FROM port_banners pb WHERE pb.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM certificates c WHERE c.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM host_snmp_data s WHERE s.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM device_suggestions ds WHERE ds.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM host_history hh WHERE hh.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM alert_rules ar WHERE ar.host_id = h.id)
  AND NOT EXISTS (SELECT 1 FROM host_group_members gm WHERE gm.host_id = h.id)
  AND cardinality(h.tags) = 0
  AND NULLIF(btrim(h.notes), '') IS NULL
  AND h.custom_name IS NULL
  AND h.device_id IS NULL
  AND h.device_type_source IS DISTINCT FROM 'manual'
  AND COALESCE(h.device_type, 'unknown') = 'unknown'
  AND h.ignore_scanning IS NOT TRUE
  AND (h.hostname IS NULL
       OR (h.hostname_source = 'ptr'
           AND EXISTS (SELECT 1 FROM host_dns_records r
                       WHERE r.host_id = h.id AND r.record_type = 'PTR'
                         AND r.value = h.hostname)));

ALTER TABLE hosts ENABLE TRIGGER trigger_update_network_counts_delete;

WITH counts AS (
    SELECT n.id,
           COUNT(h.id)                                 AS total,
           COUNT(h.id) FILTER (WHERE h.status = 'up')  AS active
    FROM networks n
    LEFT JOIN hosts h ON h.ip_address <<= n.cidr
    GROUP BY n.id
)
UPDATE networks n SET
    host_count        = c.total,
    active_host_count = c.active
FROM counts c
WHERE n.id = c.id
  AND (n.host_count        IS DISTINCT FROM c.total
    OR n.active_host_count IS DISTINCT FROM c.active);
