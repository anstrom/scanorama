-- Scoped findings start empty. Leave pre-release data untouched for the
-- baseline in #748. The application no longer uses those tables or columns.
CREATE TABLE IF NOT EXISTS identity_findings (
    host_id uuid PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    findings jsonb NOT NULL
);

-- The current ownership period in address_ports determines whether a listener
-- has closed. Keep actual observations, without a second, unscoped closure log.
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

DROP FUNCTION IF EXISTS materialize_identity_closures(uuid) RESTRICT;
-- The resolver uses ownership periods and address_ports. Neither the open
-- report lookup for closure replay nor the retired-address lookup remains.
DROP INDEX IF EXISTS identity_open_ports, identity_retired_by_address RESTRICT;

-- Host lists and network counts use the live inventory. The old cleanup
-- function was the only caller of the refresh function. Retention is handled
-- by the repository, which preserves the latest state before purging scans.
DROP FUNCTION IF EXISTS cleanup_old_scan_data(integer) RESTRICT;
DROP FUNCTION IF EXISTS refresh_summary_views() RESTRICT;
DROP VIEW IF EXISTS active_hosts, network_summary RESTRICT;
DROP MATERIALIZED VIEW IF EXISTS host_summary, network_summary_mv RESTRICT;
