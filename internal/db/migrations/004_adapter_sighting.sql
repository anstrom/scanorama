-- A display vendor or MAC history cannot date a sighting. Start empty.
CREATE TABLE adapter_sightings (
    host_id uuid PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    address inet NOT NULL,
    period bigint NOT NULL,
    mac macaddr NOT NULL,
    vendor text,
    observed_at timestamptz NOT NULL
);

-- Discovery checks the locked hosts before changing their address or MAC.
-- A port scan supplies its pre-scan snapshot. Check it here after the lock
-- wait, including for a new host whose period zero trigger has not run yet.
CREATE FUNCTION record_adapter_sighting(
    address_seen inet, mac_seen macaddr, maker text, seen_at timestamptz,
    before_scan pg_snapshot
) RETURNS void LANGUAGE sql VOLATILE AS $$
    INSERT INTO adapter_sightings AS old (host_id, address, period, mac, vendor, observed_at)
    SELECT h.id, address_seen, COALESCE(p.period, 0), mac_seen, NULLIF(NULLIF(maker, ''), 'Randomized MAC'), seen_at
    FROM hosts h LEFT JOIN address_periods p ON p.ip_address = h.ip_address
    WHERE h.ip_address = address_seen AND NOT h.ip_vacated AND NOT h.is_vip
      AND h.mac_address = mac_seen AND seen_at IS NOT NULL
      AND (before_scan IS NULL OR p.changed_in IS NULL OR pg_visible_in_snapshot(p.changed_in, before_scan))
    ON CONFLICT (host_id) DO UPDATE SET
        address = EXCLUDED.address, period = EXCLUDED.period, mac = EXCLUDED.mac,
        vendor = COALESCE(EXCLUDED.vendor, CASE
            WHEN (old.address, old.period, old.mac) = (EXCLUDED.address, EXCLUDED.period, EXCLUDED.mac)
            THEN old.vendor END),
        observed_at = EXCLUDED.observed_at
    WHERE (old.address, old.period, old.mac) <> (EXCLUDED.address, EXCLUDED.period, EXCLUDED.mac)
       OR old.observed_at < EXCLUDED.observed_at
       OR (old.observed_at = EXCLUDED.observed_at AND old.vendor IS NULL AND EXCLUDED.vendor IS NOT NULL)
$$;
