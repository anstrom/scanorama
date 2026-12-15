-- Migration 042: remove host rows stored for addresses that were never up
--
-- Before #1262 a scan of a CIDR stored a host row for every address nmap
-- reported, including the down ones, so a /23 scan left ~500 rows for unused
-- addresses. Scans no longer store them; this removes the ones already stored.
--
-- A row is removed only when every check below holds. Anything else keeps it.
--
-- Never seen up:
--   - its status is down or unknown, and it never changed to or from up or
--     gone (host_status_events, previous_status): gone is only set on a host
--     that was up;
--   - discovery never found it (discovery_method, discovery_count) and it has
--     no timeout events (those are recorded only for up or gone hosts);
--   - nothing ever answered for it: no response times, MAC address, vendor,
--     mDNS name or OS data.
--
-- Nothing attached:
--   - no port_scans, port_banners, certificates, host_snmp_data,
--     device_suggestions, host_history, alert rules or group memberships;
--   - no tags, notes, custom name, device link, manual device type, or
--     ignore_scanning flag;
--   - no hostname other than a PTR name from DNS enrichment.
--
-- DNS records (host_dns_records) do not keep a row: enrichment looked up the
-- address of every stored host, down ones included, and looks it up again
-- once the host is up. They are removed with the host (ON DELETE CASCADE).
--
-- The network host count trigger recounts every containing network once per
-- deleted row, which is quadratic on a large range. It is switched off for the
-- delete and the counts are recomputed once afterwards, as in migration 032.
-- The migration runs in one transaction, so the trigger is never left off.

ALTER TABLE hosts DISABLE TRIGGER trigger_update_network_counts_delete;

DELETE FROM hosts h
WHERE h.status IN ('down', 'unknown')
  AND h.previous_status IS DISTINCT FROM 'up'
  AND h.previous_status IS DISTINCT FROM 'gone'
  AND NOT EXISTS (
      SELECT 1 FROM host_status_events e
      WHERE e.host_id = h.id
        AND (e.from_status IN ('up', 'gone') OR e.to_status IN ('up', 'gone')))
  AND NOT EXISTS (SELECT 1 FROM host_timeout_events te WHERE te.host_id = h.id)
  AND h.discovery_method IS NULL
  AND COALESCE(h.discovery_count, 0) = 0
  AND h.timeout_count = 0
  AND h.response_time_ms IS NULL
  AND h.response_time_min_ms IS NULL
  AND h.response_time_max_ms IS NULL
  AND h.response_time_avg_ms IS NULL
  AND h.mac_address IS NULL
  AND h.vendor IS NULL
  AND h.mdns_name IS NULL
  AND h.os_family IS NULL
  AND h.os_name IS NULL
  AND h.os_version IS NULL
  AND h.os_detected_at IS NULL
  AND h.os_details IS NULL
  AND h.os_confidence IS NULL
  AND h.os_method IS NULL
  AND NOT EXISTS (SELECT 1 FROM port_scans ps WHERE ps.host_id = h.id)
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
  AND (h.hostname IS NULL OR h.hostname_source = 'ptr');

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
