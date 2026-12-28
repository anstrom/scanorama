-- Keep every reply on the same timeline as ownership and listener changes.
-- The network ID is historical scope and survives deleting the network.
-- NULL means local address scope. Port zero denotes a host assertion.
ALTER TABLE identity_observations
    ADD COLUMN IF NOT EXISTS network_scope uuid,
    ADD COLUMN IF NOT EXISTS observed_mac macaddr,
    ADD COLUMN IF NOT EXISTS probe_state smallint;

CREATE INDEX IF NOT EXISTS identity_collected_by_host
    ON identity_observations(host_id, address, source, transport, port, observed_at DESC)
    WHERE state = 'collected';
CREATE INDEX IF NOT EXISTS identity_retired_by_address
    ON identity_observations(host_id, address, observed_at DESC) WHERE state = 'retired';

-- Preserve the 097 service history trigger. Ignore collected replies when
-- locating the last service state so a plugin cannot hide an open -> closed
-- transition from the product timeline.
CREATE OR REPLACE FUNCTION capture_product_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    addr inet;
    proto text := coalesce(NEW.protocol, 'tcp');
    evidence_items jsonb := '[]';
BEGIN
    IF NEW.scanned_at IS NULL THEN RETURN NULL; END IF;
    SELECT ip_address INTO addr FROM hosts WHERE id = NEW.host_id AND NOT ip_vacated;
    IF addr IS NULL THEN RETURN NULL; END IF;
    IF NEW.state = 'closed' THEN
        INSERT INTO identity_port_closures(host_id, address, port, transport, observed_at)
        VALUES (NEW.host_id, addr, NEW.port, proto, NEW.scanned_at)
        ON CONFLICT (host_id, address, port, transport) DO UPDATE SET observed_at = excluded.observed_at
        WHERE identity_port_closures.observed_at < excluded.observed_at;

        -- Keep the original open-to-closed transitions in product history.
        IF (SELECT state FROM identity_observations
            WHERE host_id = NEW.host_id AND address = addr AND port = NEW.port
            AND transport = proto AND observed_at <= NEW.scanned_at AND state <> 'collected'
            ORDER BY observed_at DESC, state LIMIT 1) IS DISTINCT FROM 'open' THEN RETURN NULL; END IF;
    ELSIF NEW.state = 'open' AND btrim(coalesce(NEW.service_product,'')) <> '' THEN
        evidence_items := jsonb_build_array(jsonb_build_object('signal','service',
            'name', NEW.service_product, 'version', coalesce(NEW.service_version,'')));
    ELSE
        RETURN NULL;
    END IF;
    INSERT INTO identity_observations(host_id, observed_at, address, port, transport, state, source, evidence)
    VALUES (NEW.host_id, NEW.scanned_at, addr, NEW.port, proto, NEW.state, 'port-scan', evidence_items);
    RETURN NULL;
END;
$$;
