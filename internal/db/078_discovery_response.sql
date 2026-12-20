-- The requested method and the response that actually identified a neighbour
-- are different facts. A ping job can receive an ARP response. An ARP job
-- alone says nothing about the source of a reported MAC. Leave legacy rows
-- unknown. Keep the response on each report, including those held for review.
ALTER TABLE host_observations ADD COLUMN IF NOT EXISTS discovery_response TEXT;
ALTER TABLE host_address_candidate_observations ADD COLUMN IF NOT EXISTS discovery_response TEXT;
ALTER TABLE device_assignment_evidence ADD COLUMN IF NOT EXISTS discovery_response TEXT;

DO $$
DECLARE
    history REGCLASS;
BEGIN
    FOREACH history IN ARRAY ARRAY['host_observations'::regclass, 'host_address_candidate_observations'::regclass]
    LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_constraint WHERE conrelid = history AND conname = 'local_discovery_response'
        ) THEN
            EXECUTE format($check$
                ALTER TABLE %s ADD CONSTRAINT local_discovery_response CHECK (
                    discovery_response IS NULL OR (
                        discovery_response = 'arp-response' AND observation_kind = 'discovery'
                        -- Only the inventory's reserved local observer can supply this response.
                        AND observer_kind = 'server' AND observer_id = '00000000-0000-0000-0000-000000000001'::uuid
                        AND observed_ip IS NOT NULL AND family(observed_ip) = 4
                    )
                ) NOT VALID
            $check$, history);
        END IF;
    END LOOP;
END;
$$;

COMMENT ON COLUMN host_observations.discovery_response IS
    'Response reported by local discovery, independent of the requested method. NULL means unknown.';
COMMENT ON COLUMN host_address_candidate_observations.discovery_response IS
    'Response for this held report. Other reports on the same candidate can have different sources.';
COMMENT ON COLUMN device_assignment_evidence.discovery_response IS
    'Response common to both reports when linked. An ARP response may come from a proxy.';

-- Retain the assignment and time checks from 077. For new automatic links,
-- require a local ARP response at both addresses and exclude locally administered
-- MACs. Neither condition proves ownership. The resolver must still rule out
-- proxies, competing sightings and explicit decisions before writing a link.
CREATE OR REPLACE FUNCTION snapshot_device_assignment_evidence() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION 'device assignment evidence is immutable' USING ERRCODE = '23514';
    END IF;

    SELECT n.discovery_response, n.observed_mac, n.observed_network_id, n.observed_network,
           n.observer_kind, n.observer_id,
           p.observer_name, n.observer_name, p.discovery_method, n.discovery_method, p.observed_at, n.observed_at
    INTO NEW.discovery_response, NEW.observed_mac, NEW.observed_network_id, NEW.observed_network,
         NEW.observer_kind, NEW.observer_id,
         NEW.prior_observer_name, NEW.observer_name, NEW.prior_method, NEW.method,
         NEW.prior_observed_at, NEW.observed_at
    FROM device_address_assignments a
    JOIN device_address_assignments b ON b.device_id = a.device_id
    JOIN host_observations p ON p.host_id = a.host_id AND p.observed_ip = a.ip_address
        AND p.device_id_at_observation = a.device_id AND p.observation_kind = 'discovery'
        AND p.run_id = NEW.prior_run_id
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
        AND p.discovery_response = 'arp-response' AND n.discovery_response = 'arp-response'
        AND (n.observed_mac & '02:00:00:00:00:00'::macaddr) = '00:00:00:00:00:00'::macaddr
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
