-- Migration 034: recount the network a host leaves
--
-- update_network_host_counts() recounted only the networks containing
-- NEW.ip_address. On DELETE NEW is NULL, so no network was recounted, and on
-- an ip_address change the network the host left kept counting it. Recount
-- the networks containing OLD.ip_address as well, then recompute the stored
-- counts once.

CREATE OR REPLACE FUNCTION update_network_host_counts()
RETURNS TRIGGER AS $$
DECLARE
    network_record RECORD;
BEGIN
    -- Find networks that contained the host before (OLD) or after (NEW) the change
    FOR network_record IN
        SELECT id, cidr FROM networks
        WHERE (TG_OP IN ('INSERT', 'UPDATE') AND NEW.ip_address <<= cidr)
           OR (TG_OP IN ('UPDATE', 'DELETE') AND OLD.ip_address <<= cidr)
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
    -- The triggers run AFTER the row change, so the return value is ignored.
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- Recompute counts left too high by deletes and IP changes. Only rows whose
-- counts change are updated, so the other networks keep their updated_at.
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
