-- Where and when stored evidence was read: the address and the MAC its host had,
-- and when the read began. Recognition uses a value only while the host still
-- holds that address as the same device and the port was not found closed since.
DO $$ BEGIN
    IF to_regtype('evidence_origin') IS NULL THEN
        CREATE TYPE evidence_origin AS (address inet, mac macaddr, observed_at timestamptz);
    END IF;
END $$;

-- One read is one record: its values share one origin, and are replaced or kept
-- together. nmap's scripts and the banner grabber both read a port, so each has
-- its own record in the row. NULL means unknown: values stored before this
-- migration stay readable, but do not count until they are read again.
ALTER TABLE port_banners
    ADD COLUMN IF NOT EXISTS origin evidence_origin,        -- the banner grabber's columns
    ADD COLUMN IF NOT EXISTS script_banner text,            -- nmap's banner script
    ADD COLUMN IF NOT EXISTS script_title text,             -- nmap's http-title script
    ADD COLUMN IF NOT EXISTS script_origin evidence_origin; -- both script columns

-- The SHA-256 of the certificate, in hex. Equal names do not make two
-- certificates the same one.
ALTER TABLE certificates
    ADD COLUMN IF NOT EXISTS origin evidence_origin,
    ADD COLUMN IF NOT EXISTS fingerprint text;

-- The last time an address changed hands: its host left, another took it over, or
-- the host's MAC was replaced. scan_address_changes (087) does not see a new MAC,
-- and an address that returns to its former device leaves no other trace.
-- changed_in tells whether a read that began earlier could see the change, and
-- changed_at ends what was read before it.
CREATE TABLE IF NOT EXISTS address_device_changes (
    ip_address inet PRIMARY KEY,
    changed_in xid8 NOT NULL,
    changed_at timestamptz NOT NULL
);

CREATE OR REPLACE FUNCTION record_address_device_change() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    left_address boolean := false;
    new_device boolean := false;
BEGIN
    -- A merge joins two records of one device. The evidence keeps its origins.
    IF current_setting('scanorama.merging_host', true) = 'on' THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'DELETE' THEN
        left_address := NOT OLD.ip_vacated;
    ELSE
        left_address := NOT OLD.ip_vacated AND (NEW.ip_vacated OR NEW.ip_address <> OLD.ip_address);
        -- Learning the first MAC is no change. A floating address changes MAC by design.
        new_device := NOT NEW.ip_vacated AND (OLD.ip_vacated OR NEW.ip_address <> OLD.ip_address
            OR (NOT NEW.is_vip AND OLD.mac_address IS NOT NULL
                AND NEW.mac_address IS DISTINCT FROM OLD.mac_address));
    END IF;
    IF left_address THEN
        INSERT INTO address_device_changes VALUES (OLD.ip_address, pg_current_xact_id(), clock_timestamp())
        ON CONFLICT (ip_address) DO UPDATE
        SET changed_in = EXCLUDED.changed_in, changed_at = EXCLUDED.changed_at;
    END IF;
    IF new_device THEN
        INSERT INTO address_device_changes VALUES (NEW.ip_address, pg_current_xact_id(), clock_timestamp())
        ON CONFLICT (ip_address) DO UPDATE
        SET changed_in = EXCLUDED.changed_in, changed_at = EXCLUDED.changed_at;
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS track_address_device_changes ON hosts;
CREATE TRIGGER track_address_device_changes
AFTER DELETE OR UPDATE OF ip_address, ip_vacated, mac_address ON hosts
FOR EACH ROW EXECUTE FUNCTION record_address_device_change();

-- evidence_owner locks and returns the host selected, with its MAC or the one
-- seen, if what was read at address since before_read is its own: it holds the
-- address, no MAC conflict is pending (unless seen_mac, the MAC that answered, is
-- one of its own), seen_mac is not another device's, and the address did not
-- change hands since the read began. A scan stores the host it found before the
-- evidence, so a new host is no change.
-- VOLATILE gives the check a fresh snapshot after the wait for the lock.
CREATE OR REPLACE FUNCTION evidence_owner(
    address inet, before_read pg_snapshot, selected uuid, seen_mac macaddr
) RETURNS TABLE(owner uuid, mac macaddr) LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    SELECT o.owner INTO owner FROM scan_write_owner(address, NULL, selected, seen_mac) o;
    IF NOT FOUND OR owner IS NULL THEN
        RETURN;
    END IF;
    IF before_read IS NOT NULL AND EXISTS (
        SELECT 1 FROM address_device_changes c
        WHERE c.ip_address = address AND NOT pg_visible_in_snapshot(c.changed_in, before_read)
    ) THEN
        RETURN;
    END IF;
    IF EXISTS (
        SELECT 1 FROM hosts h
        WHERE h.id = owner AND NOT h.is_vip AND h.mac_address <> seen_mac
          AND NOT EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = seen_mac)
    ) THEN
        RETURN;
    END IF;
    SELECT COALESCE(h.mac_address, seen_mac) INTO mac FROM hosts h WHERE h.id = owner;
    RETURN NEXT;
END;
$$;

-- When the scan found the port in this state. scanned_at is when the result was
-- stored, which for an imported report can be weeks later. NULL means unknown.
ALTER TABLE port_scans ADD COLUMN IF NOT EXISTS observed_at timestamptz;

-- Migration 100's function, with the time of the observation instead of the time
-- it was stored: a closure ends only what was read before it.
CREATE OR REPLACE FUNCTION capture_product_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    addr inet;
    proto text := coalesce(NEW.protocol, 'tcp');
    seen timestamptz := coalesce(NEW.observed_at, NEW.scanned_at);
    evidence_items jsonb := '[]';
BEGIN
    IF seen IS NULL THEN RETURN NULL; END IF;
    SELECT ip_address INTO addr FROM hosts WHERE id = NEW.host_id AND NOT ip_vacated;
    IF addr IS NULL THEN RETURN NULL; END IF;
    IF NEW.state = 'closed' THEN
        INSERT INTO identity_port_closures(host_id, address, port, transport, observed_at)
        VALUES (NEW.host_id, addr, NEW.port, proto, seen)
        ON CONFLICT (host_id, address, port, transport) DO UPDATE SET observed_at = excluded.observed_at
        WHERE identity_port_closures.observed_at < excluded.observed_at;

        -- Keep the original open-to-closed transitions in product history.
        IF (SELECT state FROM identity_observations
            WHERE host_id = NEW.host_id AND address = addr AND port = NEW.port
            AND transport = proto AND observed_at <= seen AND state <> 'collected'
            ORDER BY observed_at DESC, state LIMIT 1) IS DISTINCT FROM 'open' THEN RETURN NULL; END IF;
    ELSIF NEW.state = 'open' AND btrim(coalesce(NEW.service_product,'')) <> '' THEN
        evidence_items := jsonb_build_array(jsonb_build_object('signal','service',
            'name', NEW.service_product, 'version', coalesce(NEW.service_version,'')));
    ELSE
        RETURN NULL;
    END IF;
    INSERT INTO identity_observations(host_id, observed_at, address, port, transport, state, source, evidence)
    VALUES (NEW.host_id, seen, addr, NEW.port, proto, NEW.state, 'port-scan', evidence_items);
    RETURN NULL;
END;
$$;
