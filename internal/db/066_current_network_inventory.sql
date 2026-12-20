-- Inventory is current by host ID, even when a previous occupant was last
-- seen up. Keep historical results attached to that occupant.
CREATE OR REPLACE FUNCTION update_network_host_counts()
RETURNS TRIGGER AS $$
DECLARE
    network_record RECORD;
BEGIN
    -- Recount both sides of an address change. Lock overlapping networks
    -- in a consistent order before taking the snapshot for each recount.
    FOR network_record IN
        SELECT id, cidr FROM networks
        WHERE (TG_OP IN ('INSERT', 'UPDATE') AND NEW.ip_address <<= cidr)
           OR (TG_OP IN ('UPDATE', 'DELETE') AND OLD.ip_address <<= cidr)
        ORDER BY id
        FOR NO KEY UPDATE
    LOOP
        UPDATE networks
        SET (host_count, active_host_count) = (
            SELECT COUNT(*), COUNT(*) FILTER (WHERE status = 'up')
            FROM hosts
            WHERE retired_at IS NULL AND ip_address <<= network_record.cidr
        ), updated_at = NOW()
        WHERE id = network_record.id;
    END LOOP;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trigger_update_network_counts_update ON hosts;
CREATE TRIGGER trigger_update_network_counts_update
    AFTER UPDATE OF ip_address, status, retired_at ON hosts
    FOR EACH ROW EXECUTE FUNCTION update_network_host_counts();

-- A late result can still be stored against the original host ID.
CREATE OR REPLACE FUNCTION update_host_last_seen()
RETURNS TRIGGER AS $$
BEGIN
    UPDATE hosts
    SET last_seen = NOW()
    WHERE id = NEW.host_id AND retired_at IS NULL;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE VIEW active_hosts AS
SELECT
    h.ip_address,
    h.hostname,
    h.mac_address,
    h.vendor,
    h.status,
    h.last_seen,
    COUNT(ps.id) FILTER (WHERE ps.state = 'open') AS open_ports,
    COUNT(ps.id) AS total_ports_scanned
FROM hosts h
LEFT JOIN port_scans ps ON h.id = ps.host_id
WHERE h.retired_at IS NULL AND h.status = 'up'
GROUP BY h.id, h.ip_address, h.hostname, h.mac_address, h.vendor, h.status, h.last_seen;

-- Preserve networks with no current hosts, and keep last_scan tied to
-- completed network jobs regardless of later changes in address ownership.
CREATE OR REPLACE VIEW network_summary AS
SELECT
    n.name AS target_name,
    n.cidr::text AS network,
    COUNT(DISTINCT h.id) FILTER (WHERE h.status = 'up') AS active_hosts,
    COUNT(DISTINCT h.id) AS total_hosts,
    COUNT(DISTINCT ps.id) FILTER (WHERE ps.state = 'open') AS open_ports,
    MAX(sj.completed_at) AS last_scan
FROM networks n
LEFT JOIN scan_jobs sj ON n.id = sj.network_id AND sj.status = 'completed'
LEFT JOIN hosts h ON h.ip_address <<= n.cidr AND h.retired_at IS NULL
LEFT JOIN port_scans ps ON h.id = ps.host_id
WHERE n.is_active AND n.scan_enabled
GROUP BY n.id, n.name, n.cidr;

-- Repair stale counts without changing updated_at on unaffected networks.
WITH counts AS (
    SELECT n.id, COUNT(h.id) AS total,
           COUNT(h.id) FILTER (WHERE h.status = 'up') AS active
    FROM networks n
    LEFT JOIN hosts h ON h.ip_address <<= n.cidr AND h.retired_at IS NULL
    GROUP BY n.id
)
UPDATE networks n
SET host_count = c.total, active_host_count = c.active
FROM counts c
WHERE n.id = c.id
  AND (n.host_count IS DISTINCT FROM c.total
    OR n.active_host_count IS DISTINCT FROM c.active);
