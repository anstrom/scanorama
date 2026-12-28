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
-- clocks differ, and two events can have the same time. changed_in tells whether a
-- read that began earlier could see the last change; NULL means that there was
-- none. changed_at is when the current holder got the address. An address that no
-- host ever held has no row.
CREATE TABLE IF NOT EXISTS address_periods (
    ip_address inet PRIMARY KEY,
    period bigint NOT NULL,
    changed_in xid8,
    changed_at timestamptz NOT NULL
);

-- What was known of an address before this migration has no known period.
INSERT INTO address_periods (ip_address, period, changed_at)
SELECT ip_address, 0, now() FROM hosts WHERE NOT ip_vacated
ON CONFLICT DO NOTHING;

CREATE OR REPLACE FUNCTION address_period(address inet) RETURNS bigint LANGUAGE sql STABLE AS $$
    SELECT p.period FROM address_periods p WHERE p.ip_address = address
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
    IF TG_OP = 'INSERT' THEN
        -- The last holder ended its period when it left. This changes no hands: a
        -- scan stores the host it found before the evidence.
        IF NOT NEW.ip_vacated THEN
            INSERT INTO address_periods (ip_address, period, changed_at)
            VALUES (NEW.ip_address, 0, clock_timestamp())
            ON CONFLICT (ip_address) DO UPDATE SET changed_at = EXCLUDED.changed_at;
        END IF;
        RETURN NULL;
    END IF;
    IF TG_OP = 'DELETE' THEN
        IF NOT OLD.ip_vacated THEN
            PERFORM begin_address_period(OLD.ip_address);
        END IF;
        RETURN NULL;
    END IF;
    IF NOT OLD.ip_vacated AND (NEW.ip_address <> OLD.ip_address OR (NEW.ip_vacated AND NOT merging)) THEN
        PERFORM begin_address_period(OLD.ip_address);
    END IF;
    -- Learning the first MAC is no change of device. A floating address changes MAC by design.
    -- Neither does it end the period, unless a device with another MAC was seen in it.
    IF NOT merging AND NOT NEW.ip_vacated AND (OLD.ip_vacated OR NEW.ip_address <> OLD.ip_address
        OR (NOT NEW.is_vip AND NEW.mac_address IS DISTINCT FROM OLD.mac_address
            AND (OLD.mac_address IS NOT NULL OR EXISTS (
                SELECT 1 FROM address_ports p WHERE p.ip_address = NEW.ip_address
                AND p.period = address_period(NEW.ip_address) AND p.mac <> NEW.mac_address)))) THEN
        PERFORM begin_address_period(NEW.ip_address);
        -- What another device was probed for says nothing about this one.
        UPDATE port_banners SET extended_probe_done = false WHERE host_id = NEW.id AND extended_probe_done;
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS track_address_periods ON hosts;
CREATE TRIGGER track_address_periods
AFTER INSERT OR DELETE OR UPDATE OF ip_address, ip_vacated, mac_address ON hosts
FOR EACH ROW EXECUTE FUNCTION track_address_period();

-- foreign_mac tells whether a MAC that answered at the address of a host is that of
-- another device: neither the host's own nor a known one. Without either MAC it is
-- not known to be, and a floating address changes MAC by design.
CREATE OR REPLACE FUNCTION foreign_mac(host uuid, seen_mac macaddr) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM hosts h
        WHERE h.id = host AND NOT h.is_vip AND h.mac_address <> seen_mac
          AND NOT EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = seen_mac))
$$;

-- scan_sighting_owner is scan_write_owner for a scan that got an answer. As in
-- discovery, a host at which another device answered is left alone, and a scan this
-- server ran raises the same MAC conflict. A remote scan raises none: it may have
-- reached another segment that uses the same addresses. Nor does a scan that began
-- before the address last changed hands. VOLATILE, as in scan_write_owner.
CREATE OR REPLACE FUNCTION scan_sighting_owner(
    address inet, before_scan pg_snapshot, selected uuid, seen_mac macaddr, seen_vendor text,
    seen_at timestamptz, remote boolean
) RETURNS TABLE(owner uuid) LANGUAGE plpgsql VOLATILE AS $$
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
        INSERT INTO host_mac_conflicts AS c (host_id, reported_mac, vendor, mac_source, first_seen, last_seen)
        VALUES (owner, seen_mac, seen_vendor, 'arp', COALESCE(seen_at, now()), COALESCE(seen_at, now()))
        ON CONFLICT (host_id, reported_mac) DO UPDATE SET
            last_seen = GREATEST(c.last_seen, EXCLUDED.last_seen),
            vendor = COALESCE(EXCLUDED.vendor, c.vendor),
            mac_source = EXCLUDED.mac_source;
    END IF;
END;
$$;

-- evidence_owner is the one ownership check for whatever was read at an address:
-- ports, banners, certificates, replies and imports. It locks the holder of the
-- address, and returns it with the origin to store, if the read was its own:
--   * it is the selected host, when the reader names one;
--   * the address did not change hands since before_read. Without a selected host,
--     it did not get its first holder since either;
--   * no MAC conflict is pending, unless seen_mac, the MAC that answered, is one of
--     its own. A conflict dismissed during the read is none: a dismissal says that
--     both MACs are the same device, so the read may count;
--   * seen_mac is not that of another device.
-- The origin is NULL when nothing proves the current period, or the time is
-- unknown: the read can be stored, but never counts. Without before_read only a
-- time after the period began proves it. An equal one can be from before.
-- VOLATILE gives the checks a fresh snapshot after the wait for the lock.
CREATE OR REPLACE FUNCTION evidence_owner(
    address inet, before_read pg_snapshot, observed timestamptz, selected uuid, seen_mac macaddr
) RETURNS TABLE(owner uuid, origin evidence_origin) LANGUAGE plpgsql VOLATILE AS $$
DECLARE
    held address_periods;
BEGIN
    SELECT o.owner INTO owner FROM scan_write_owner(
        address, CASE WHEN selected IS NULL THEN before_read END, selected, seen_mac) o;
    IF owner IS NULL THEN
        RETURN;
    END IF;
    SELECT * INTO held FROM address_periods p WHERE p.ip_address = address;
    IF NOT pg_visible_in_snapshot(held.changed_in, before_read) OR foreign_mac(owner, seen_mac) THEN
        RETURN;
    END IF;
    IF observed IS NOT NULL AND (before_read IS NOT NULL OR observed > held.changed_at) THEN
        SELECT address, COALESCE(h.mac_address, seen_mac), observed, held.period
        INTO origin FROM hosts h WHERE h.id = owner;
    END IF;
    RETURN NEXT;
END;
$$;

-- address_ports is the one authority for the state of listeners: the newest one
-- found in a period of an address. It is keyed by address, since that is what a
-- period belongs to: merging host records changes nothing here, and neither does
-- deleting old scans. closed_at is when the port was last found closed in the
-- period. What was read before it stays ended when the port opens again. mac is the
-- one that answered, NULL when it was not known.
CREATE TABLE IF NOT EXISTS address_ports (
    ip_address inet NOT NULL,
    port integer NOT NULL,
    transport text NOT NULL,
    period bigint NOT NULL,
    state text NOT NULL,
    service text,
    observed_at timestamptz NOT NULL,
    report_id uuid NOT NULL, -- the port_scans or identity_observations row
    closed_at timestamptz,
    mac macaddr,
    PRIMARY KEY (ip_address, port, transport)
);

-- port_state_rank orders the states found at the same time: closed beats open.
CREATE OR REPLACE FUNCTION port_state_rank(state text) RETURNS integer LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE(array_position(ARRAY['filtered', 'open', 'closed'], state), 0)
$$;

-- record_port_state is the only writer of address_ports. The newest observation of
-- the newest period wins, in whatever order they are stored. One without an origin
-- (see evidence_owner) does not count. A virtual host is not a listener, so callers
-- leave its state out.
CREATE OR REPLACE FUNCTION record_port_state(
    origin evidence_origin, port integer, transport text, state text, service text, report_id uuid
) RETURNS void LANGUAGE sql AS $$
    INSERT INTO address_ports AS a
    SELECT origin.address, port, transport, origin.period, state, service, origin.observed_at, report_id,
        CASE WHEN state = 'closed' THEN origin.observed_at END, origin.mac
    WHERE origin.observed_at IS NOT NULL
    ON CONFLICT (ip_address, port, transport) DO UPDATE SET
        (period, state, service, observed_at, report_id, mac) = (
            SELECT w.period, w.state, w.service, w.observed_at, w.report_id, w.mac
            FROM (VALUES
                (a.period, a.state, a.service, a.observed_at, a.report_id, a.mac),
                (EXCLUDED.period, EXCLUDED.state, EXCLUDED.service, EXCLUDED.observed_at, EXCLUDED.report_id,
                 EXCLUDED.mac)
            ) w(period, state, service, observed_at, report_id, mac)
            ORDER BY w.period DESC, w.observed_at DESC, port_state_rank(w.state) DESC, w.report_id DESC
            LIMIT 1),
        closed_at = CASE WHEN a.period = EXCLUDED.period
            THEN GREATEST(a.closed_at, EXCLUDED.closed_at) ELSE EXCLUDED.closed_at END
    WHERE a.period <= EXCLUDED.period
$$;

-- current_ports has the state of the listeners of each host, for everything that
-- infers something from them. port_observations is the history.
CREATE OR REPLACE VIEW current_ports AS
SELECT h.id AS host_id, p.port, p.transport, p.state, p.service, p.observed_at
FROM hosts h
JOIN address_ports p ON p.ip_address = h.ip_address AND p.period = address_period(h.ip_address)
WHERE NOT h.ip_vacated
  AND (h.is_vip OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id));

-- Where and when the scan found the port in this state, from evidence_owner.
-- scanned_at is when the result was stored, which for an imported report can be
-- weeks later. NULL means unknown.
ALTER TABLE port_scans ADD COLUMN IF NOT EXISTS origin evidence_origin;

CREATE OR REPLACE FUNCTION capture_address_port() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM record_port_state(NEW.origin, NEW.port, COALESCE(NEW.protocol, 'tcp'), NEW.state,
        NEW.service_name, NEW.id);
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS capture_address_ports ON port_scans;
CREATE TRIGGER capture_address_ports
AFTER INSERT OR UPDATE OF state, origin ON port_scans
FOR EACH ROW EXECUTE FUNCTION capture_address_port();

-- Migration 100's function, with the address, time and period of the observation
-- instead of the current address and the time it was stored: a closure ends only
-- what was read there before it.
CREATE OR REPLACE FUNCTION capture_product_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    addr inet := (NEW.origin).address;
    proto text := coalesce(NEW.protocol, 'tcp');
    seen timestamptz := (NEW.origin).observed_at;
    evidence_items jsonb := '[]';
BEGIN
    IF seen IS NULL THEN RETURN NULL; END IF;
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
    INSERT INTO identity_observations(host_id, observed_at, address, port, transport, state, source, evidence, period)
    VALUES (NEW.host_id, seen, addr, NEW.port, proto, NEW.state, 'port-scan', evidence_items, (NEW.origin).period);
    RETURN NULL;
END;
$$;
