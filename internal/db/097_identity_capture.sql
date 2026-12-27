-- The preview of 096 shipped as 095_product_identity. Keep that migration's
-- checksum intact and repair both fresh installations and preview upgrades here.

-- A report can arrive after a listener closed. Keep only the most recent
-- closure for each listener, independent of scan retention. A later filtered
-- scan can replace the retained port state without proving that it reopened.
CREATE TABLE IF NOT EXISTS identity_port_closures (
    host_id uuid NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    address inet NOT NULL,
    port integer NOT NULL,
    transport text NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (host_id, address, port, transport)
);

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
            AND transport = proto AND observed_at <= NEW.scanned_at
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

-- 096 grouped NULL and explicit TCP separately. Only its seeds reused
-- port observation IDs. Discard a superseded seed before first publication
-- using the same time and ID ordering as the inventory. Never remove a run.
DELETE FROM identity_observations o USING port_observations seed
WHERE o.id = seed.id AND o.host_id = seed.host_id AND o.source = 'port-scan' AND o.transport = 'tcp'
AND NOT EXISTS (SELECT 1 FROM identity_runs r WHERE r.observation_id = o.id)
AND EXISTS (
    SELECT 1 FROM port_observations newer
    WHERE newer.host_id = seed.host_id AND newer.port = seed.port
    AND coalesce(newer.protocol, 'tcp') = 'tcp' AND newer.protocol IS DISTINCT FROM seed.protocol
    AND (newer.scanned_at, newer.id) > (seed.scanned_at, seed.id)
);

-- Recover the last closure per normalized listener for unambiguous addresses.
-- This also closes any already published preview claims without rewriting them.
INSERT INTO identity_port_closures(host_id, address, port, transport, observed_at)
SELECT p.host_id, h.ip_address, p.port, coalesce(p.protocol,'tcp'), max(p.scanned_at)
FROM port_observations p JOIN hosts h ON h.id = p.host_id
WHERE p.state = 'closed' AND p.scanned_at IS NOT NULL AND NOT h.ip_vacated
AND NOT EXISTS (SELECT 1 FROM host_ip_history i WHERE i.host_id = h.id AND i.ip_address <> h.ip_address)
GROUP BY p.host_id, h.ip_address, p.port, coalesce(p.protocol,'tcp')
ON CONFLICT (host_id, address, port, transport) DO UPDATE SET observed_at = excluded.observed_at
WHERE identity_port_closures.observed_at < excluded.observed_at;

-- Called under the host lock before publishing products. Start with the
-- host's product evidence, so even a full port sweep need not publish
-- thousands of empty observations. A listener closure covers every route.
CREATE OR REPLACE FUNCTION materialize_identity_closures(uuid) RETURNS void
LANGUAGE sql AS $$
    INSERT INTO identity_observations(host_id, observed_at, address, port, transport, state, source)
    SELECT DISTINCT c.host_id, c.observed_at, c.address, c.port, c.transport, 'closed', 'port-scan'
    FROM identity_observations o JOIN identity_port_closures c USING (host_id, address, port, transport)
    WHERE o.host_id = $1 AND o.state = 'open' AND o.observed_at <= c.observed_at
    AND NOT EXISTS (
        SELECT 1 FROM identity_observations prior
        WHERE prior.host_id = o.host_id AND prior.address = o.address AND prior.port = o.port
        AND prior.transport = o.transport AND prior.state = 'closed' AND prior.virtual_host = ''
        AND prior.observed_at >= o.observed_at
    );
$$;

-- Repository writes omit os_details from SET when the scan supplied none.
-- UPDATE OF therefore distinguishes an identical new detection from retained
-- JSON. A pinned host's display fields belong to the operator, not the scan.
CREATE OR REPLACE FUNCTION capture_pinned_os_detection() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('scanorama.merging_host', true) = 'on' THEN RETURN NULL; END IF;
    INSERT INTO identity_observations(host_id, observed_at, address, source, evidence)
    VALUES (NEW.id, NEW.os_detected_at, NEW.ip_address, 'host-os',
            jsonb_build_array(jsonb_build_object('signal','os','name',NEW.os_details->>'name',
                                                 'version',coalesce(NEW.os_details->>'generation',''))));
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS identity_pinned_os ON hosts;
CREATE TRIGGER identity_pinned_os AFTER UPDATE OF os_details ON hosts FOR EACH ROW
WHEN (NEW.os_source IN ('manual','confirmed') AND OLD.os_source = NEW.os_source
      AND NEW.os_detected_at IS NOT NULL AND OLD.os_detected_at IS DISTINCT FROM NEW.os_detected_at
      AND btrim(coalesce(NEW.os_details->>'name','')) <> '')
EXECUTE FUNCTION capture_pinned_os_detection();

CREATE OR REPLACE FUNCTION capture_host_identity() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    selection text := '';
    observed timestamptz := NEW.os_detected_at;
BEGIN
    IF TG_OP = 'UPDATE' AND NOT OLD.ip_vacated AND
        (OLD.ip_address <> NEW.ip_address OR NEW.ip_vacated) THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, state)
        VALUES (NEW.id, clock_timestamp(), OLD.ip_address, 'inventory', 'retired');
    END IF;
    -- A merge moves the observations with their original address and time.
    IF current_setting('scanorama.merging_host', true) = 'on' THEN RETURN NULL; END IF;
    IF TG_OP = 'UPDATE' AND OLD.os_source IN ('manual','confirmed')
        AND (NEW.os_source IN ('manual','confirmed')) IS NOT TRUE THEN
        -- Resume the original detection, if any. Clearing the override
        -- is not another observation of the detected product. Mark only
        -- this host's overrides now, before any future host merge can
        -- bring another host's still-active selection into its history.
        UPDATE identity_observations SET state = 'withdrawn'
        WHERE host_id = NEW.id AND source = 'host-os' AND state = 'override';
        INSERT INTO identity_observations(host_id, observed_at, address, source, state)
        VALUES (NEW.id, clock_timestamp(), NEW.ip_address, 'host-os', 'reset');
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' AND (NEW.os_name, NEW.os_version, NEW.os_source)
        IS NOT DISTINCT FROM (OLD.os_name, OLD.os_version, OLD.os_source) THEN
        IF NEW.os_source IN ('manual', 'confirmed') OR observed IS NOT DISTINCT FROM OLD.os_detected_at
            THEN RETURN NULL; END IF;
    ELSIF NEW.os_source IN ('manual', 'confirmed') THEN
        -- The operator's selection has its own time, independent of the scan.
        selection := 'override';
        observed := clock_timestamp();
    END IF;
    IF btrim(coalesce(NEW.os_name,'')) <> '' THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, state, evidence)
        VALUES (NEW.id, coalesce(observed, clock_timestamp()), NEW.ip_address, 'host-os', selection,
                jsonb_build_array(jsonb_build_object('signal','os','name',NEW.os_name,
                                                     'version',coalesce(NEW.os_version,''))));
    END IF;
    RETURN NULL;
END;
$$;

-- 096 also seeded confirmed display fields at the last detection time.
-- Correct unpublished seeds only when the stored detection identifies the OS.
UPDATE identity_observations o
SET evidence = jsonb_build_array(jsonb_build_object('signal','os','name',h.os_details->>'name',
                                                   'version',coalesce(h.os_details->>'generation','')))
FROM hosts h
WHERE o.host_id = h.id AND o.address = h.ip_address AND o.source = 'host-os'
AND h.os_source = 'confirmed' AND o.observed_at = h.os_detected_at
AND btrim(coalesce(h.os_details->>'name','')) <> ''
AND NOT EXISTS (SELECT 1 FROM identity_runs r WHERE r.observation_id = o.id);

-- The preview did not label operator selections. A host can have several
-- selections since its last detection. Retire all of them together on
-- reset, preserving the evidence and published claims for each.
UPDATE identity_observations o SET state = 'override'
FROM hosts h
WHERE o.host_id = h.id AND o.source = 'host-os' AND o.state = ''
AND h.os_source IN ('manual','confirmed')
AND (h.os_detected_at IS NULL OR o.observed_at > h.os_detected_at
     OR (o.observed_at = h.os_detected_at AND
         (o.evidence->0->>'name', coalesce(o.evidence->0->>'version','')) IS DISTINCT FROM
         (h.os_details->>'name', coalesce(h.os_details->>'generation',''))));

-- 096 skipped manual hosts. Retain the original detection for a later
-- reset when its time, name and address are known.
INSERT INTO identity_observations(host_id, observed_at, address, source, evidence)
SELECT h.id, h.os_detected_at, h.ip_address, 'host-os',
       jsonb_build_array(jsonb_build_object('signal','os','name',h.os_details->>'name',
                                            'version',coalesce(h.os_details->>'generation','')))
FROM hosts h
WHERE h.os_source IN ('manual','confirmed') AND h.os_detected_at IS NOT NULL AND NOT h.ip_vacated
AND btrim(coalesce(h.os_details->>'name','')) <> ''
AND NOT EXISTS (SELECT 1 FROM host_ip_history i WHERE i.host_id = h.id AND i.ip_address <> h.ip_address)
AND NOT EXISTS (SELECT 1 FROM identity_observations o WHERE o.host_id = h.id AND o.source = 'host-os'
                AND o.observed_at = h.os_detected_at AND o.state = '');
