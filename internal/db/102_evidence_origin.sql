-- Where and when stored evidence was read: the address, the MAC its host had, when
-- the read began, and the period of the address (see address_periods). Recognition
-- uses a value only in the period it was read in, while the host holds that address
-- as the same device and the port was not found closed since.
DO $$ BEGIN
    IF to_regtype('evidence_origin') IS NULL THEN
        CREATE TYPE evidence_origin AS (address inet, mac macaddr, observed_at timestamptz, period bigint);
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

-- Replies are stored as identity observations. NULL means unknown, as above.
ALTER TABLE identity_observations ADD COLUMN IF NOT EXISTS period bigint;

-- An address begins a new period whenever it changes hands: its host leaves,
-- another takes it over, or the host's MAC is replaced. Evidence and port states
-- belong to the period they were read in. Times cannot tell the periods apart:
-- clocks differ, and two events can have the same time. An address without a row
-- is in period 0. changed_in tells whether a read that began earlier could see the
-- last change. scan_address_changes (087) does not see a new MAC.
CREATE TABLE IF NOT EXISTS address_periods (
    ip_address inet PRIMARY KEY,
    period bigint NOT NULL,
    changed_in xid8 NOT NULL,
    changed_at timestamptz NOT NULL
);

CREATE OR REPLACE FUNCTION address_period(address inet) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT COALESCE((SELECT p.period FROM address_periods p WHERE p.ip_address = address), 0)
$$;

CREATE OR REPLACE FUNCTION begin_address_period(address inet) RETURNS void LANGUAGE sql AS $$
    INSERT INTO address_periods AS p VALUES (address, 1, pg_current_xact_id(), clock_timestamp())
    ON CONFLICT (ip_address) DO UPDATE
    SET period = p.period + 1, changed_in = EXCLUDED.changed_in, changed_at = EXCLUDED.changed_at
$$;

CREATE OR REPLACE FUNCTION track_address_period() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    -- A merge joins two records of one device. The address that survives keeps its
    -- period, whichever record does. One that is given up ends it as usual.
    merging boolean := COALESCE(current_setting('scanorama.merging_host', true), '') = 'on';
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF NOT OLD.ip_vacated THEN
            PERFORM begin_address_period(OLD.ip_address);
        END IF;
        RETURN NULL;
    END IF;
    IF NOT OLD.ip_vacated AND (NEW.ip_address <> OLD.ip_address OR (NEW.ip_vacated AND NOT merging)) THEN
        PERFORM begin_address_period(OLD.ip_address);
    END IF;
    -- Learning the first MAC is no change. A floating address changes MAC by design.
    IF NOT merging AND NOT NEW.ip_vacated AND (OLD.ip_vacated OR NEW.ip_address <> OLD.ip_address
        OR (NOT NEW.is_vip AND OLD.mac_address IS NOT NULL
            AND NEW.mac_address IS DISTINCT FROM OLD.mac_address)) THEN
        PERFORM begin_address_period(NEW.ip_address);
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS track_address_periods ON hosts;
CREATE TRIGGER track_address_periods
AFTER DELETE OR UPDATE OF ip_address, ip_vacated, mac_address ON hosts
FOR EACH ROW EXECUTE FUNCTION track_address_period();

-- evidence_owner locks and returns the host selected, with its MAC or the one
-- seen, if what was read at address since before_read is its own: it holds the
-- address, no MAC conflict is pending (unless seen_mac, the MAC that answered, is
-- one of its own), seen_mac is not another device's, and the address did not
-- change hands since the read began. So the read was made in the current period. A scan stores the host it found before the
-- evidence, so a new host is no change.
-- VOLATILE gives the check a fresh snapshot after the wait for the lock.
CREATE OR REPLACE FUNCTION evidence_owner(
    address inet, before_read pg_snapshot, selected uuid, seen_mac macaddr
) RETURNS TABLE(owner uuid, mac macaddr, period bigint) LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    SELECT o.owner INTO owner FROM scan_write_owner(address, NULL, selected, seen_mac) o;
    IF NOT FOUND OR owner IS NULL THEN
        RETURN;
    END IF;
    IF before_read IS NOT NULL AND EXISTS (
        SELECT 1 FROM address_periods p
        WHERE p.ip_address = address AND NOT pg_visible_in_snapshot(p.changed_in, before_read)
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
    SELECT COALESCE(h.mac_address, seen_mac), address_period(address) INTO mac, period FROM hosts h WHERE h.id = owner;
    RETURN NEXT;
END;
$$;

-- When the scan found the port in this state. scanned_at is when the result was
-- stored, which for an imported report can be weeks later. NULL means unknown.
ALTER TABLE port_scans ADD COLUMN IF NOT EXISTS observed_at timestamptz;

-- The ports whose state was found in a period of their address, and when each was
-- last found closed in it. Keyed by address, since that is what a period belongs to:
-- merging host records changes nothing here.
CREATE TABLE IF NOT EXISTS address_ports (
    ip_address inet NOT NULL,
    port integer NOT NULL,
    transport text NOT NULL,
    period bigint NOT NULL,
    closed_at timestamptz,
    PRIMARY KEY (ip_address, port, transport)
);

-- A scan passes the snapshot it took before it started (PortScanRepository.CreateBatch),
-- which proves the period. Without one, as for an imported report, the period is
-- the current one only if the state was found after it began. The state of an
-- earlier period no longer matters.
CREATE OR REPLACE FUNCTION capture_address_port() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    before_scan pg_snapshot := NULLIF(current_setting('scanorama.scan_snapshot', true), '')::pg_snapshot;
    seen timestamptz := COALESCE(NEW.observed_at, NEW.scanned_at);
BEGIN
    INSERT INTO address_ports AS a (ip_address, port, transport, period, closed_at)
    SELECT h.ip_address, NEW.port, COALESCE(NEW.protocol, 'tcp'), COALESCE(p.period, 0),
        CASE WHEN NEW.state = 'closed' THEN seen END
    FROM hosts h LEFT JOIN address_periods p ON p.ip_address = h.ip_address
    WHERE h.id = NEW.host_id AND NOT h.ip_vacated AND (p.period IS NULL OR
        CASE WHEN before_scan IS NULL THEN seen > p.changed_at
             ELSE pg_visible_in_snapshot(p.changed_in, before_scan) END)
    ON CONFLICT (ip_address, port, transport) DO UPDATE SET
        period = EXCLUDED.period,
        closed_at = CASE WHEN a.period = EXCLUDED.period
            THEN GREATEST(a.closed_at, EXCLUDED.closed_at) ELSE EXCLUDED.closed_at END
    WHERE a.period < EXCLUDED.period
       OR (a.period = EXCLUDED.period AND EXCLUDED.closed_at > COALESCE(a.closed_at, '-infinity'));
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS capture_address_ports ON port_scans;
CREATE TRIGGER capture_address_ports
AFTER INSERT OR UPDATE OF state, scanned_at, observed_at ON port_scans
FOR EACH ROW EXECUTE FUNCTION capture_address_port();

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
