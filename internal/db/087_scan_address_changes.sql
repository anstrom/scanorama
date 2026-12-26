-- Migration 087: guard scan writes across address changes (#2006).
--
-- Keep the last ownership change even after deletion or vacancy. A return
-- to a previous address is a change too, invisible in history.first_seen.
-- No backfill is needed: preexisting assignments precede every snapshot
-- taken after this migration. Ordinary sightings leave the marker alone.
-- Use the top-level transaction ID, not a timestamp or a row's xmin:
-- a move already underway when a scan starts may commit after the probe.
CREATE TABLE IF NOT EXISTS scan_address_changes (
    ip_address inet PRIMARY KEY,
    changed_in xid8 NOT NULL
);

CREATE OR REPLACE FUNCTION record_scan_address_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.ip_address = NEW.ip_address AND OLD.ip_vacated = NEW.ip_vacated THEN
        RETURN NULL;
    END IF;

    IF TG_OP <> 'INSERT' AND NOT OLD.ip_vacated THEN
        INSERT INTO scan_address_changes VALUES (OLD.ip_address, pg_current_xact_id())
        ON CONFLICT (ip_address) DO UPDATE SET changed_in = EXCLUDED.changed_in;
    END IF;
    IF TG_OP <> 'DELETE' AND NOT NEW.ip_vacated THEN
        INSERT INTO scan_address_changes VALUES (NEW.ip_address, pg_current_xact_id())
        ON CONFLICT (ip_address) DO UPDATE SET changed_in = EXCLUDED.changed_in;
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS track_scan_address_changes ON hosts;
CREATE TRIGGER track_scan_address_changes
AFTER INSERT OR DELETE OR UPDATE OF ip_address, ip_vacated ON hosts
FOR EACH ROW EXECUTE FUNCTION record_scan_address_change();

-- Return no row to drop a result, one NULL for an unclaimed address, or
-- the locked owner. VOLATILE gives the second query a fresh snapshot after
-- any wait on the first. The caller also checks the locked ID on conflict:
-- an empty address has no row to lock against a concurrent first insert.
CREATE OR REPLACE FUNCTION scan_address_owner(address inet, before_scan pg_snapshot, selected uuid)
RETURNS TABLE(owner uuid) LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    SELECT id INTO owner FROM hosts WHERE ip_address = address AND NOT ip_vacated FOR UPDATE;
    IF selected <> '00000000-0000-0000-0000-000000000000' AND selected IS DISTINCT FROM owner THEN
        RETURN;
    END IF;
    IF before_scan IS NOT NULL AND EXISTS (
        SELECT 1 FROM scan_address_changes
        WHERE ip_address = address AND NOT pg_visible_in_snapshot(changed_in, before_scan)
    ) THEN
        RETURN;
    END IF;
    RETURN NEXT;
END;
$$;
