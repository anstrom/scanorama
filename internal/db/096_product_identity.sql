-- Save just the structured fields needed for identification. Capture the
-- address at write time, before a DHCP move or scan retention loses it.
CREATE TABLE IF NOT EXISTS identity_observations (
    id uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    host_id uuid NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    observed_at timestamptz NOT NULL,
    address inet NOT NULL,
    port integer NOT NULL DEFAULT 0,
    transport text NOT NULL DEFAULT '',
    virtual_host text NOT NULL DEFAULT '',
    state text NOT NULL DEFAULT '',
    source text NOT NULL,
    evidence jsonb NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS identity_observations_subject
    ON identity_observations(host_id, address, port, transport, observed_at);

CREATE INDEX IF NOT EXISTS identity_open_ports
    ON identity_observations(host_id, port, transport) WHERE state = 'open';

CREATE TABLE IF NOT EXISTS identity_runs (
    observation_id uuid REFERENCES identity_observations(id) ON DELETE CASCADE,
    revision text NOT NULL,
    published bigint GENERATED ALWAYS AS IDENTITY,
    claims jsonb NOT NULL,
    PRIMARY KEY(observation_id, published)
);
CREATE TABLE IF NOT EXISTS identity_reviews (
    host_id uuid PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    decisions jsonb NOT NULL DEFAULT '[]',
    findings jsonb NOT NULL DEFAULT '[]'
);
CREATE TABLE IF NOT EXISTS identity_schedules (
    id text PRIMARY KEY,
    fetched_at timestamptz NOT NULL,
    snapshot jsonb NOT NULL
);

CREATE OR REPLACE FUNCTION capture_product_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    addr inet;
    evidence_items jsonb := '[]';
BEGIN
    IF NEW.scanned_at IS NULL THEN RETURN NULL; END IF;
    -- Avoid visiting the host for the many closed ports with no history.
    IF NEW.state = 'closed' AND NOT EXISTS (
        SELECT 1 FROM identity_observations WHERE host_id = NEW.host_id
        AND port = NEW.port AND transport = coalesce(NEW.protocol,'tcp') AND state = 'open'
    ) THEN RETURN NULL; END IF;
    SELECT ip_address INTO addr FROM hosts WHERE id = NEW.host_id AND NOT ip_vacated;
    IF addr IS NULL THEN RETURN NULL; END IF;
    IF NEW.state = 'open' AND btrim(coalesce(NEW.service_product,'')) <> '' THEN
        evidence_items := jsonb_build_array(jsonb_build_object('signal','service',
            'name', NEW.service_product, 'version', coalesce(NEW.service_version,'')));
    ELSIF NEW.state <> 'closed' OR (SELECT state FROM identity_observations
        WHERE host_id = NEW.host_id AND address = addr AND port = NEW.port
        AND transport = coalesce(NEW.protocol,'tcp') AND observed_at <= NEW.scanned_at
        ORDER BY observed_at DESC LIMIT 1) IS DISTINCT FROM 'open' THEN RETURN NULL;
    END IF;
    INSERT INTO identity_observations(host_id, observed_at, address, port, transport, state, source, evidence)
    VALUES (NEW.host_id, NEW.scanned_at, addr, NEW.port, coalesce(NEW.protocol,'tcp'),
            NEW.state, 'port-scan', evidence_items);
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS identity_port ON port_scans;
CREATE TRIGGER identity_port AFTER INSERT OR UPDATE OF service_product, service_version, state, scanned_at
ON port_scans FOR EACH ROW
WHEN (NEW.state = 'closed' OR (NEW.state = 'open' AND NEW.service_product IS NOT NULL))
EXECUTE FUNCTION capture_product_observation();

CREATE OR REPLACE FUNCTION capture_host_identity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NOT OLD.ip_vacated AND
        (OLD.ip_address <> NEW.ip_address OR NEW.ip_vacated) THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, state)
        VALUES (NEW.id, clock_timestamp(), OLD.ip_address, 'inventory', 'retired');
    END IF;
    IF coalesce(NEW.os_name,'') <> '' AND
       (TG_OP = 'INSERT' OR (NEW.os_name,NEW.os_version,NEW.os_detected_at,NEW.os_source)
        IS DISTINCT FROM (OLD.os_name,OLD.os_version,OLD.os_detected_at,OLD.os_source)) THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, evidence)
        VALUES (NEW.id, CASE WHEN NEW.os_source='manual' THEN clock_timestamp()
                ELSE coalesce(NEW.os_detected_at,clock_timestamp()) END,
                NEW.ip_address,'host-os',jsonb_build_array(jsonb_build_object('signal','os',
                'name',NEW.os_name,'version',coalesce(NEW.os_version,''))));
    END IF;
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS identity_host ON hosts;
CREATE TRIGGER identity_host AFTER INSERT OR UPDATE OF ip_address, ip_vacated, os_name, os_version, os_detected_at, os_source
ON hosts FOR EACH ROW EXECUTE FUNCTION capture_host_identity();

-- Seed the latest known service only where no other address is in history.
-- Never place a historical service on a host that has since moved.
WITH latest AS (
    SELECT DISTINCT ON (host_id,port,protocol) *
    FROM port_observations WHERE scanned_at IS NOT NULL
    ORDER BY host_id,port,protocol,scanned_at DESC,id DESC
)
INSERT INTO identity_observations(id,host_id,observed_at,address,port,transport,state,source,evidence)
SELECT p.id,h.id,p.scanned_at,h.ip_address,p.port,coalesce(p.protocol,'tcp'),p.state,'port-scan',
       jsonb_build_array(jsonb_build_object('signal','service','name',p.service_product,
                                            'version',coalesce(p.service_version,'')))
FROM latest p JOIN hosts h ON p.host_id=h.id
WHERE p.state='open' AND btrim(coalesce(p.service_product,''))<>'' AND NOT h.ip_vacated
AND NOT EXISTS (SELECT 1 FROM host_ip_history i WHERE i.host_id=h.id AND i.ip_address<>h.ip_address)
ON CONFLICT DO NOTHING;

-- Detected OS reports have a collection time. Do not assign a new
-- timestamp to an existing undated manual override.
INSERT INTO identity_observations(host_id,observed_at,address,source,evidence)
SELECT h.id,h.os_detected_at,h.ip_address,'host-os',
       jsonb_build_array(jsonb_build_object('signal','os','name',h.os_name,'version',coalesce(h.os_version,'')))
FROM hosts h WHERE h.os_detected_at IS NOT NULL AND h.os_source IS DISTINCT FROM 'manual'
AND btrim(coalesce(h.os_name,''))<>'' AND NOT h.ip_vacated
AND NOT EXISTS (SELECT 1 FROM identity_observations o WHERE o.host_id=h.id AND o.source='host-os')
AND NOT EXISTS (SELECT 1 FROM host_ip_history i WHERE i.host_id=h.id AND i.ip_address<>h.ip_address);
