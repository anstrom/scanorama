-- Evidence for a new address linked automatically at discovery. A missing
-- row makes no claim about how a device was identified. Never backfill from
-- today's MAC, device link, job or network membership.
CREATE TABLE IF NOT EXISTS device_assignment_evidence (
    assignment_id       UUID PRIMARY KEY REFERENCES device_address_assignments(id),
    prior_assignment_id UUID NOT NULL REFERENCES device_address_assignments(id),
    reason              TEXT NOT NULL CHECK (reason = 'discovery_mac_match'),
    prior_run_id        UUID NOT NULL,
    run_id              UUID NOT NULL,
    observed_mac        MACADDR NOT NULL,
    observed_network_id UUID NOT NULL,
    observed_network    CIDR NOT NULL,
    observer_kind       TEXT NOT NULL,
    observer_id         UUID NOT NULL,
    prior_observer_name TEXT NOT NULL,
    observer_name       TEXT NOT NULL,
    prior_method        TEXT NOT NULL,
    method              TEXT NOT NULL,
    prior_observed_at   TIMESTAMPTZ NOT NULL,
    observed_at         TIMESTAMPTZ NOT NULL,
    recorded_at         TIMESTAMPTZ NOT NULL,
    CHECK (prior_run_id <> run_id),
    CHECK (prior_observed_at < observed_at AND isfinite(prior_observed_at) AND isfinite(observed_at))
);

-- Retain the exact accepted sightings even after host deletion cascades to
-- host_observations. The writer supplies only the reason and four IDs. The
-- resolver still has to check direct visibility, competing claims and manual
-- decisions. Matching network scope alone does not establish any of these.
CREATE OR REPLACE FUNCTION snapshot_device_assignment_evidence() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION 'device assignment evidence is immutable' USING ERRCODE = '23514';
    END IF;

    SELECT n.observed_mac, n.observed_network_id, n.observed_network, n.observer_kind, n.observer_id,
           p.observer_name, n.observer_name, p.discovery_method, n.discovery_method, p.observed_at, n.observed_at
    INTO NEW.observed_mac, NEW.observed_network_id, NEW.observed_network, NEW.observer_kind, NEW.observer_id,
         NEW.prior_observer_name, NEW.observer_name, NEW.prior_method, NEW.method, NEW.prior_observed_at, NEW.observed_at
    FROM device_address_assignments a
    JOIN device_address_assignments b ON b.device_id = a.device_id
    JOIN host_observations p ON p.host_id = a.host_id AND p.observed_ip = a.ip_address
        AND p.device_id_at_observation = a.device_id AND p.observation_kind = 'discovery' AND p.run_id = NEW.prior_run_id
    JOIN host_observations n ON n.host_id = b.host_id AND n.observed_ip = b.ip_address
        AND n.device_id_at_observation = b.device_id AND n.observation_kind = 'discovery' AND n.run_id = NEW.run_id
    WHERE a.id = NEW.prior_assignment_id AND b.id = NEW.assignment_id AND a.ip_address <> b.ip_address
        AND a.ended_at IS NULL AND b.ended_at IS NULL
        -- A fast observer clock cannot carry a report across a detach and relink.
        AND p.observed_at >= COALESCE(a.linked_at, a.recorded_at)
        AND p.recorded_at BETWEEN COALESCE(a.linked_at, a.recorded_at) AND b.linked_at
        -- Discovery precedes the new link. The writer must stamp the creation
        -- sighting with clock_timestamp() after linking, not transaction start.
        AND n.created_host AND n.observed_at <= b.linked_at AND n.recorded_at >= b.linked_at
        AND n.recorded_at <= clock_timestamp()
        AND p.observed_mac = n.observed_mac AND p.observed_network_id = n.observed_network_id
        AND p.observed_network = n.observed_network
        AND p.observer_kind = n.observer_kind AND p.observer_id = n.observer_id
    FOR SHARE OF a, b, p, n;

    IF NOT FOUND THEN
        RAISE EXCEPTION 'expected matching discovery sightings for both assignments' USING ERRCODE = '23514';
    END IF;
    NEW.recorded_at := clock_timestamp();
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS snapshot_device_assignment_evidence ON device_assignment_evidence;
CREATE TRIGGER snapshot_device_assignment_evidence
    BEFORE INSERT OR UPDATE OR DELETE ON device_assignment_evidence
    FOR EACH ROW EXECUTE FUNCTION snapshot_device_assignment_evidence();
