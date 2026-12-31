-- Callers hold their host rows first. Return every matching network in lock
-- order, including overlapping CIDRs. Merge and DHCP moves also use this to
-- lock the union of their old and new networks before either host write.
CREATE FUNCTION lock_host_count_networks(addresses inet[])
RETURNS TABLE (id uuid, cidr cidr)
LANGUAGE sql
AS $$
    SELECT n.id, n.cidr
    FROM networks n
    WHERE n.cidr >>= ANY(addresses)
    ORDER BY n.id
    FOR NO KEY UPDATE OF n
$$;

CREATE OR REPLACE FUNCTION update_network_host_counts() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    addresses inet[];
    network_record record;
BEGIN
    IF TG_OP = 'INSERT' THEN
        SELECT array_agg(DISTINCT ip_address) INTO addresses FROM new_hosts;
    ELSIF TG_OP = 'DELETE' THEN
        SELECT array_agg(DISTINCT ip_address) INTO addresses FROM old_hosts;
    ELSE
        SELECT array_agg(DISTINCT changed.address) INTO addresses
        FROM old_hosts o FULL JOIN new_hosts n USING (id)
        CROSS JOIN LATERAL (VALUES (o.ip_address), (n.ip_address)) AS changed(address)
        WHERE (o.ip_address, o.status, o.ip_vacated) IS DISTINCT FROM (n.ip_address, n.status, n.ip_vacated)
          AND changed.address IS NOT NULL;
    END IF;

    IF addresses IS NULL THEN
        RETURN NULL;
    END IF;

    FOR network_record IN SELECT * FROM lock_host_count_networks(addresses)
    LOOP
        -- Count after locking so the query sees the last writer's commit.
        UPDATE networks n SET
            host_count = counts.total,
            active_host_count = counts.active
        FROM (
            SELECT count(*) AS total, count(*) FILTER (WHERE status = 'up') AS active
            FROM hosts
            WHERE NOT ip_vacated AND ip_address <<= network_record.cidr
        ) counts
        WHERE n.id = network_record.id;
    END LOOP;
    RETURN NULL;
END;
$$;

-- Transition tables collect all affected networks before the first lock.
-- INSERT ... ON CONFLICT DO UPDATE fires the update and insert triggers one
-- after the other. If one statement can do both for several hosts, call
-- lock_host_count_networks with all their addresses first.
-- Swapping the triggers only changes metadata. Bound the wait for the DDL lock.
SET LOCAL lock_timeout = '2s';
LOCK TABLE hosts IN ACCESS EXCLUSIVE MODE;

DROP TRIGGER trigger_update_network_counts_insert ON hosts;
DROP TRIGGER trigger_update_network_counts_delete ON hosts;
DROP TRIGGER trigger_update_network_counts_update ON hosts;

CREATE TRIGGER trigger_update_network_counts_insert AFTER INSERT ON hosts
    REFERENCING NEW TABLE AS new_hosts
    FOR EACH STATEMENT EXECUTE FUNCTION update_network_host_counts();
CREATE TRIGGER trigger_update_network_counts_delete AFTER DELETE ON hosts
    REFERENCING OLD TABLE AS old_hosts
    FOR EACH STATEMENT EXECUTE FUNCTION update_network_host_counts();
CREATE TRIGGER trigger_update_network_counts_update AFTER UPDATE ON hosts
    REFERENCING OLD TABLE AS old_hosts NEW TABLE AS new_hosts
    FOR EACH STATEMENT EXECUTE FUNCTION update_network_host_counts();

-- The old triggers could lose a concurrent change. Start from a fresh count.
UPDATE networks n SET host_count = counts.total, active_host_count = counts.active
FROM (
    SELECT networks.id, count(h.id) AS total, count(h.id) FILTER (WHERE h.status = 'up') AS active
    FROM networks LEFT JOIN hosts h ON NOT h.ip_vacated AND h.ip_address <<= networks.cidr
    GROUP BY networks.id
) counts
WHERE counts.id = n.id
  AND (n.host_count, n.active_host_count) IS DISTINCT FROM (counts.total, counts.active);
