-- Migration 032: CIDR membership includes an address equal to the network
--
-- Migration 001 tested membership with strict containment (inet << cidr).
-- A host inet carries a full-length mask, so it equals a /32 (IPv4) or /128
-- (IPv6) network rather than lying strictly inside it: such networks never
-- contained their host, and such exclusions never excluded their address.
-- Redefine those objects with <<= (contained by or equal), matching the
-- rest of the codebase, then recompute the stored host counts.

CREATE OR REPLACE FUNCTION update_network_host_counts()
RETURNS TRIGGER AS $$
DECLARE
    network_record RECORD;
BEGIN
    -- Find networks that contain this host's IP
    FOR network_record IN
        SELECT id, cidr FROM networks WHERE NEW.ip_address <<= cidr
    LOOP
        -- Update host counts for this network
        UPDATE networks SET
            host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE ip_address <<= network_record.cidr
            ),
            active_host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE ip_address <<= network_record.cidr AND status = 'up'
            ),
            updated_at = NOW()
        WHERE id = network_record.id;
    END LOOP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION is_ip_excluded(
    check_ip          INET,
    target_network_id UUID DEFAULT NULL
)
RETURNS BOOLEAN AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM network_exclusions
        WHERE network_id IS NULL
          AND enabled = true
          AND check_ip <<= excluded_cidr
    ) THEN
        RETURN true;
    END IF;

    IF target_network_id IS NOT NULL THEN
        IF EXISTS (
            SELECT 1 FROM network_exclusions
            WHERE network_id = target_network_id
              AND enabled = true
              AND check_ip <<= excluded_cidr
        ) THEN
            RETURN true;
        END IF;
    END IF;

    RETURN false;
END;
$$ LANGUAGE plpgsql STABLE;

CREATE OR REPLACE VIEW network_summary AS
SELECT
    n.name                                                         AS target_name,
    n.cidr::text                                                   AS network,
    COUNT(DISTINCT h.id) FILTER (WHERE h.status = 'up')           AS active_hosts,
    COUNT(DISTINCT h.id)                                           AS total_hosts,
    COUNT(DISTINCT ps.id) FILTER (WHERE ps.state = 'open')        AS open_ports,
    MAX(sj.completed_at)                                           AS last_scan
FROM   networks  n
LEFT JOIN scan_jobs   sj ON n.id   = sj.network_id AND sj.status = 'completed'
LEFT JOIN hosts       h  ON h.ip_address <<= n.cidr
LEFT JOIN port_scans  ps ON h.id   = ps.host_id
WHERE  n.is_active    = true
  AND  n.scan_enabled = true
GROUP  BY n.id, n.name, n.cidr;

-- Recompute the stored counts: /32 and /128 networks were left short, and any
-- network may have drifted (the trigger does not recount on host DELETE or IP
-- change). Only rows whose counts change are updated, so the other networks
-- keep their updated_at.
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
