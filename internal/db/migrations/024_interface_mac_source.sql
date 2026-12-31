ALTER TABLE hosts
    DROP CONSTRAINT hosts_mac_source_check,
    ADD CONSTRAINT hosts_mac_source_check CHECK (mac_source IN ('arp', 'arp_router', 'interface'));

ALTER TABLE host_mac_conflicts
    DROP CONSTRAINT host_mac_conflicts_mac_source_check,
    ADD CONSTRAINT host_mac_conflicts_mac_source_check CHECK (mac_source IN ('arp', 'arp_router', 'interface'));

COMMENT ON COLUMN hosts.mac_source IS 'How the MAC was learned: local network (arp), gateway (arp_router), or scanner interface (interface).';
COMMENT ON COLUMN host_mac_conflicts.mac_source IS 'How the conflicting MAC was learned: local network (arp), gateway (arp_router), or scanner interface (interface).';

-- NULL retains the legacy counting policy for conflicts older than this migration.
ALTER TABLE host_mac_conflicts ADD COLUMN discovered boolean;

CREATE FUNCTION public.scan_sighting_owner(address inet, before_scan pg_snapshot, selected uuid, seen_mac macaddr, seen_vendor text, seen_at timestamp with time zone, remote boolean, seen_source text)
    RETURNS TABLE(owner uuid)
    LANGUAGE plpgsql
    AS $$
BEGIN
    SELECT o.owner INTO owner FROM scan_address_owner(address, before_scan, selected) o;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    IF NOT foreign_mac(owner, seen_mac) THEN
        RETURN QUERY SELECT o.owner FROM scan_write_owner(address, before_scan, selected, seen_mac) o;
        RETURN;
    END IF;
    IF NOT remote AND NOT EXISTS (
        SELECT 1 FROM address_periods p
        WHERE p.ip_address = address AND NOT pg_visible_in_snapshot(p.changed_in, before_scan)
    ) THEN
        INSERT INTO host_mac_conflicts AS c (host_id, reported_mac, vendor, mac_source, discovered, first_seen, last_seen)
        VALUES (owner, seen_mac, seen_vendor, seen_source, false, COALESCE(seen_at, now()), COALESCE(seen_at, now()))
        ON CONFLICT (host_id, reported_mac) DO UPDATE SET
            last_seen = GREATEST(c.last_seen, EXCLUDED.last_seen),
            vendor = COALESCE(EXCLUDED.vendor, c.vendor),
            mac_source = CASE WHEN c.mac_source = 'interface' THEN c.mac_source ELSE EXCLUDED.mac_source END,
            discovered = COALESCE(c.discovered, COALESCE(c.mac_source, 'arp') = 'arp');
    END IF;
END;
$$;

DROP FUNCTION public.scan_sighting_owner(inet, pg_snapshot, uuid, macaddr, text, timestamptz, boolean);
