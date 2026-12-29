-- Scanorama 1.0 baseline generated from pre-release migrations 001 through 106.
SET LOCAL check_function_bodies = false;
SET LOCAL standard_conforming_strings = on;

--
-- Name: btree_gist; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public;


--
-- Name: uuid-ossp; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA public;


--
-- Name: alert_trigger; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.alert_trigger AS ENUM (
    'online',
    'offline',
    'both'
);


--
-- Name: evidence_origin; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.evidence_origin AS (
	address inet,
	mac macaddr,
	observed_at timestamp with time zone,
	period bigint
);


--
-- Name: address_period(inet); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.address_period(address inet) RETURNS bigint
    LANGUAGE sql STABLE
    AS $$
    SELECT p.period FROM address_periods p WHERE p.ip_address = address
$$;


--
-- Name: begin_address_period(inet); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.begin_address_period(address inet) RETURNS void
    LANGUAGE sql
    AS $$
    INSERT INTO address_periods AS p VALUES (address, 1, pg_current_xact_id(), clock_timestamp())
    ON CONFLICT (ip_address) DO UPDATE
    SET period = p.period + 1, changed_in = EXCLUDED.changed_in, changed_at = EXCLUDED.changed_at
$$;


--
-- Name: capture_address_port(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.capture_address_port() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    PERFORM record_port_state(NEW.origin, NEW.port, COALESCE(NEW.protocol, 'tcp'), NEW.state,
        NEW.service_name, NEW.id);
    RETURN NULL;
END;
$$;


--
-- Name: capture_host_identity(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.capture_host_identity() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NOT OLD.ip_vacated AND (OLD.ip_address <> NEW.ip_address OR NEW.ip_vacated) THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, state)
        VALUES (NEW.id, clock_timestamp(), OLD.ip_address, 'inventory', 'retired');
    END IF;
    RETURN NULL;
END;
$$;


--
-- Name: capture_product_observation(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.capture_product_observation() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: cleanup_expired_api_keys(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.cleanup_expired_api_keys() RETURNS integer
    LANGUAGE plpgsql
    AS $$
DECLARE
    deactivated_count INTEGER;
BEGIN
    UPDATE api_keys
    SET    is_active  = false,
           updated_at = NOW()
    WHERE  is_active    = true
      AND  expires_at IS NOT NULL
      AND  expires_at  < NOW();

    GET DIAGNOSTICS deactivated_count = ROW_COUNT;
    RETURN deactivated_count;
END;
$$;


--
-- Name: enrichment_host(uuid, inet); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.enrichment_host(host_id_arg uuid, probed_ip inet) RETURNS SETOF uuid
    LANGUAGE plpgsql
    AS $$
DECLARE
    floating boolean;
BEGIN
    SELECT is_vip INTO floating FROM hosts
    WHERE id = host_id_arg AND ip_address = probed_ip AND NOT ip_vacated
    FOR UPDATE;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    -- Match noMACConflictSQL: a floating address can change MAC by design.
    IF floating OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts WHERE host_id = host_id_arg) THEN
        RETURN NEXT host_id_arg;
    END IF;
END;
$$;


--
-- Name: evidence_owner(inet, pg_snapshot, timestamp with time zone, uuid, macaddr); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.evidence_owner(address inet, before_read pg_snapshot, observed timestamp with time zone, selected uuid, seen_mac macaddr) RETURNS TABLE(owner uuid, origin public.evidence_origin)
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: foreign_mac(uuid, macaddr); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.foreign_mac(host uuid, seen_mac macaddr) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
    SELECT EXISTS (
        SELECT 1 FROM hosts h
        WHERE h.id = host AND NOT h.is_vip AND h.mac_address <> seen_mac
          AND NOT EXISTS (SELECT 1 FROM host_known_macs m WHERE m.host_id = h.id AND m.mac_address = seen_mac))
$$;


--
-- Name: generate_host_ips(cidr, integer); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.generate_host_ips(network_cidr cidr, max_hosts integer DEFAULT 1024) RETURNS TABLE(ip_address inet)
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE
    net_info   RECORD;
    current_ip INET;
    host_count INTEGER := 0;
BEGIN
    SELECT * INTO net_info FROM get_network_info(network_cidr);

    IF masklen(network_cidr) >= 31 THEN
        current_ip := network(network_cidr);
        WHILE current_ip <= broadcast(network_cidr) AND host_count < max_hosts LOOP
            ip_address := current_ip;
            RETURN NEXT;
            current_ip := current_ip + 1;
            host_count := host_count + 1;
        END LOOP;
        RETURN;
    END IF;

    current_ip := net_info.host_min;
    WHILE current_ip <= net_info.host_max AND host_count < max_hosts LOOP
        ip_address := current_ip;
        RETURN NEXT;
        current_ip := current_ip + 1;
        host_count := host_count + 1;
    END LOOP;
END;
$$;


--
-- Name: FUNCTION generate_host_ips(network_cidr cidr, max_hosts integer); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.generate_host_ips(network_cidr cidr, max_hosts integer) IS 'Generate valid host IP addresses for a network, excluding network/broadcast addresses';


--
-- Name: generate_host_ips_with_exclusions(cidr, uuid, integer); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.generate_host_ips_with_exclusions(network_cidr cidr, target_network_id uuid DEFAULT NULL::uuid, max_hosts integer DEFAULT 1024) RETURNS TABLE(ip_address inet)
    LANGUAGE plpgsql STABLE
    AS $$
DECLARE
    net_info   RECORD;
    current_ip INET;
    host_count INTEGER := 0;
BEGIN
    SELECT * INTO net_info FROM get_network_info(network_cidr);

    IF masklen(network_cidr) >= 31 THEN
        current_ip := network(network_cidr);
        WHILE current_ip <= broadcast(network_cidr) AND host_count < max_hosts LOOP
            IF NOT is_ip_excluded(current_ip, target_network_id) THEN
                ip_address := current_ip;
                RETURN NEXT;
                host_count := host_count + 1;
            END IF;
            current_ip := current_ip + 1;
        END LOOP;
        RETURN;
    END IF;

    current_ip := net_info.host_min;
    WHILE current_ip <= net_info.host_max AND host_count < max_hosts LOOP
        IF NOT is_ip_excluded(current_ip, target_network_id) THEN
            ip_address := current_ip;
            RETURN NEXT;
            host_count := host_count + 1;
        END IF;
        current_ip := current_ip + 1;
    END LOOP;
END;
$$;


--
-- Name: FUNCTION generate_host_ips_with_exclusions(network_cidr cidr, target_network_id uuid, max_hosts integer); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.generate_host_ips_with_exclusions(network_cidr cidr, target_network_id uuid, max_hosts integer) IS 'Generate host IPs for a network, excluding network/broadcast and explicit exclusions';


--
-- Name: get_network_info(cidr); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.get_network_info(network_cidr cidr) RETURNS TABLE(network_addr inet, broadcast_addr inet, netmask inet, host_min inet, host_max inet, total_hosts bigint)
    LANGUAGE plpgsql STABLE
    AS $$
BEGIN
    RETURN QUERY
    SELECT
        network(network_cidr)::INET                             AS network_addr,
        broadcast(network_cidr)::INET                           AS broadcast_addr,
        netmask(network_cidr)::INET                             AS netmask,
        (network(network_cidr) + 1)::INET                       AS host_min,
        (broadcast(network_cidr) - 1)::INET                     AS host_max,
        CASE
            WHEN masklen(network_cidr) >= 31 THEN
                (2^(32 - masklen(network_cidr)))::BIGINT
            ELSE
                (2^(32 - masklen(network_cidr)) - 2)::BIGINT
        END                                                     AS total_hosts;
END;
$$;


--
-- Name: FUNCTION get_network_info(network_cidr cidr); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.get_network_info(network_cidr cidr) IS 'Calculate network addressing information for a CIDR range';


--
-- Name: get_recommended_udp_ports(text); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.get_recommended_udp_ports(target_os_family text DEFAULT NULL::text) RETURNS text
    LANGUAGE plpgsql
    AS $$
DECLARE
    recommended_ports TEXT;
BEGIN
    SELECT sp.ports INTO recommended_ports
    FROM scan_profiles sp
    WHERE sp.scan_type = 'udp'
      AND sp.built_in = true
      AND (target_os_family IS NULL OR target_os_family = ANY(sp.os_family) OR sp.os_family = ARRAY[]::TEXT[])
    ORDER BY sp.priority DESC
    LIMIT 1;

    RETURN COALESCE(recommended_ports, '53,161,123,1900');
END;
$$;


--
-- Name: FUNCTION get_recommended_udp_ports(target_os_family text); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.get_recommended_udp_ports(target_os_family text) IS 'Returns recommended UDP ports for scanning based on target OS family';


--
-- Name: is_ip_excluded(inet, uuid); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.is_ip_excluded(check_ip inet, target_network_id uuid DEFAULT NULL::uuid) RETURNS boolean
    LANGUAGE plpgsql STABLE
    AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM network_exclusions
        WHERE network_id IS NULL
          AND enabled = true
          AND check_ip <<= excluded_cidr
    ) THEN
        RETURN true;
    END IF;

    IF target_network_id IS NOT NULL THEN
        IF EXISTS (
            SELECT 1 FROM network_exclusions
            WHERE network_id = target_network_id
              AND enabled = true
              AND check_ip <<= excluded_cidr
        ) THEN
            RETURN true;
        END IF;
    END IF;

    RETURN false;
END;
$$;


--
-- Name: FUNCTION is_ip_excluded(check_ip inet, target_network_id uuid); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.is_ip_excluded(check_ip inet, target_network_id uuid) IS 'Check if an IP address is excluded for a given network';


--
-- Name: is_valid_scan_type(text); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.is_valid_scan_type(scan_type_input text) RETURNS boolean
    LANGUAGE plpgsql IMMUTABLE
    AS $$
BEGIN
    RETURN scan_type_input IN ('connect', 'syn', 'ack', 'udp', 'aggressive', 'comprehensive');
END;
$$;


--
-- Name: FUNCTION is_valid_scan_type(scan_type_input text); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.is_valid_scan_type(scan_type_input text) IS 'Validates if a scan type is supported by the system';


--
-- Name: port_state_rank(text); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.port_state_rank(state text) RETURNS integer
    LANGUAGE sql IMMUTABLE
    AS $$
    SELECT COALESCE(array_position(ARRAY['filtered', 'open', 'closed'], state), 0)
$$;


--
-- Name: prepare_network_deletion(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.prepare_network_deletion() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    UPDATE scan_jobs
    SET status = 'failed', started_at = NOW(), completed_at = NOW(),
        error_message = 'network was deleted'
    WHERE network_id = OLD.id AND status = 'pending';

    UPDATE scheduled_jobs
    SET enabled = false, next_run = NULL, updated_at = NOW()
    WHERE config->>'network_id' = OLD.id::text AND (enabled OR next_run IS NOT NULL);

    RETURN OLD;
END;
$$;


--
-- Name: record_port_state(public.evidence_origin, integer, text, text, text, uuid); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.record_port_state(origin public.evidence_origin, port integer, transport text, state text, service text, report_id uuid) RETURNS void
    LANGUAGE sql
    AS $$
    INSERT INTO address_ports AS a (ip_address, port, transport, period, state, service, observed_at, report_id,
        closed_at, mac, opened_at)
    SELECT origin.address, port, transport, origin.period, state, service, origin.observed_at, report_id,
        CASE WHEN state = 'closed' THEN origin.observed_at END, origin.mac,
        CASE WHEN state = 'open' THEN origin.observed_at END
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
            THEN GREATEST(a.closed_at, EXCLUDED.closed_at) ELSE EXCLUDED.closed_at END,
        opened_at = CASE WHEN a.period = EXCLUDED.period
            THEN GREATEST(a.opened_at, EXCLUDED.opened_at) ELSE EXCLUDED.opened_at END
    WHERE a.period <= EXCLUDED.period
$$;


--
-- Name: record_scan_address_change(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.record_scan_address_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: scan_address_owner(inet, pg_snapshot, uuid); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.scan_address_owner(address inet, before_scan pg_snapshot, selected uuid) RETURNS TABLE(owner uuid)
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: scan_sighting_owner(inet, pg_snapshot, uuid, macaddr, text, timestamp with time zone, boolean); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.scan_sighting_owner(address inet, before_scan pg_snapshot, selected uuid, seen_mac macaddr, seen_vendor text, seen_at timestamp with time zone, remote boolean) RETURNS TABLE(owner uuid)
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: scan_uses_service_detection(jsonb); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.scan_uses_service_detection(details jsonb) RETURNS boolean
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT COALESCE(details->>'scan_type' IN ('aggressive', 'comprehensive'), false)
        OR COALESCE(details->'run_options'->>'service_detection' = 'true', false)
$$;


--
-- Name: scan_write_owner(inet, pg_snapshot, uuid, macaddr); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.scan_write_owner(address inet, before_scan pg_snapshot, selected uuid, seen_mac macaddr) RETURNS TABLE(owner uuid)
    LANGUAGE plpgsql
    AS $$
BEGIN
    SELECT o.owner INTO owner FROM scan_address_owner(address, before_scan, selected) o;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    IF EXISTS (
        SELECT 1 FROM hosts h
        WHERE h.id = owner AND NOT h.is_vip
          AND EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id)
          -- Two NULLs are no match: a down host shows no MAC.
          AND (h.mac_address = seen_mac) IS NOT TRUE
          AND NOT EXISTS (SELECT 1 FROM host_known_macs m
              WHERE m.host_id = h.id AND m.mac_address = seen_mac)
    ) THEN
        RETURN;
    END IF;
    RETURN NEXT;
END;
$$;


--
-- Name: set_host_unobserved_seen(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.set_host_unobserved_seen() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.last_observed_at IS NULL THEN
        NEW.last_unobserved_seen_at := COALESCE(
            NEW.last_unobserved_seen_at, NEW.last_seen,
            CASE WHEN NEW.status = 'gone' THEN NEW.status_changed_at END, NOW());
    ELSIF NEW.last_unobserved_seen_at <= NEW.last_observed_at THEN
        NEW.last_unobserved_seen_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: stamp_network_last_discovery(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.stamp_network_last_discovery() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.network_id IS NOT NULL
       AND NEW.status IN ('completed', 'failed')
       AND (OLD.status IS DISTINCT FROM NEW.status)
    THEN
        UPDATE networks
        SET last_discovery = NOW()
        WHERE id = NEW.network_id;
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: track_address_period(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.track_address_period() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: track_host_status_change(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.track_host_status_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    -- Capture the transition.
    NEW.previous_status   := OLD.status;
    NEW.status_changed_at := NOW();

    INSERT INTO host_status_events (host_id, from_status, to_status)
    VALUES (NEW.id, OLD.status, NEW.status);

    PERFORM pg_notify('host_status_change', json_build_object(
        'host_id',    NEW.id,
        'ip_address', host(NEW.ip_address),
        'old_status', OLD.status,
        'new_status', NEW.status,
        'changed_at', NEW.status_changed_at
    )::text);

    RETURN NEW;
END;
$$;


--
-- Name: update_api_keys_updated_at(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_api_keys_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;


--
-- Name: update_modified_by(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_modified_by() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.modified_by = COALESCE(NEW.modified_by, 'system');
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;


--
-- Name: update_network_exclusions_updated_at(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_network_exclusions_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;


--
-- Name: update_network_host_counts(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_network_host_counts() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    network_record RECORD;
BEGIN
    FOR network_record IN
        SELECT id, cidr FROM networks
        WHERE (TG_OP IN ('INSERT', 'UPDATE') AND NEW.ip_address <<= cidr)
           OR (TG_OP IN ('UPDATE', 'DELETE') AND OLD.ip_address <<= cidr)
    LOOP
        UPDATE networks SET
            host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE NOT ip_vacated AND ip_address <<= network_record.cidr
            ),
            active_host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE NOT ip_vacated AND ip_address <<= network_record.cidr AND status = 'up'
            ),
            updated_at = NOW()
        WHERE id = network_record.id;
    END LOOP;
    RETURN NULL;
END;
$$;


--
-- Name: FUNCTION update_network_host_counts(); Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON FUNCTION public.update_network_host_counts() IS 'Maintain accurate host counts in networks table when hosts change';


--
-- Name: update_networks_updated_at(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_networks_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;


--
-- Name: update_updated_at_column(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.update_updated_at_column() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;



--
-- Name: address_periods; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.address_periods (
    ip_address inet NOT NULL,
    period bigint NOT NULL,
    changed_in xid8,
    changed_at timestamp with time zone NOT NULL
);


--
-- Name: address_ports; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.address_ports (
    ip_address inet NOT NULL,
    port integer NOT NULL,
    transport text NOT NULL,
    period bigint NOT NULL,
    state text NOT NULL,
    service text,
    observed_at timestamp with time zone NOT NULL,
    report_id uuid NOT NULL,
    closed_at timestamp with time zone,
    mac macaddr,
    opened_at timestamp with time zone
);


--
-- Name: alert_rules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.alert_rules (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    host_id uuid,
    group_id uuid,
    tag text,
    trigger public.alert_trigger NOT NULL,
    channel_type text DEFAULT 'webhook'::text NOT NULL,
    channel_url text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT alert_rules_single_target CHECK ((((((host_id IS NOT NULL))::integer + ((group_id IS NOT NULL))::integer) + ((tag IS NOT NULL))::integer) = 1))
);


--
-- Name: api_key_roles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_key_roles (
    api_key_id uuid NOT NULL,
    role_id uuid NOT NULL,
    granted_at timestamp with time zone DEFAULT now() NOT NULL,
    granted_by uuid
);


--
-- Name: TABLE api_key_roles; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.api_key_roles IS 'Many-to-many relationship between API keys and roles';


--
-- Name: COLUMN api_key_roles.granted_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_key_roles.granted_at IS 'When this role was granted to the API key';


--
-- Name: COLUMN api_key_roles.granted_by; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_key_roles.granted_by IS 'Admin user who granted this role (future feature)';


--
-- Name: api_keys; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_keys (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    key_hash character varying(255) NOT NULL,
    key_prefix character varying(20) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone,
    expires_at timestamp with time zone,
    is_active boolean DEFAULT true NOT NULL,
    usage_count integer DEFAULT 0 NOT NULL,
    permissions jsonb,
    created_by uuid,
    notes text,
    revoked_at timestamp with time zone,
    CONSTRAINT api_keys_expires_after_created CHECK (((expires_at IS NULL) OR (expires_at > created_at))),
    CONSTRAINT api_keys_key_prefix_length CHECK (((char_length((key_prefix)::text) >= 8) AND (char_length((key_prefix)::text) <= 20))),
    CONSTRAINT api_keys_name_length CHECK (((char_length((name)::text) >= 1) AND (char_length((name)::text) <= 255))),
    CONSTRAINT api_keys_revoked_inactive CHECK (((revoked_at IS NULL) OR (NOT is_active))),
    CONSTRAINT api_keys_usage_count_positive CHECK ((usage_count >= 0))
);


--
-- Name: TABLE api_keys; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.api_keys IS 'Runtime-managed API keys for authentication, replacing static configuration-based keys';


--
-- Name: COLUMN api_keys.key_hash; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.key_hash IS 'bcrypt hash of the actual API key (never store plaintext keys)';


--
-- Name: COLUMN api_keys.key_prefix; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.key_prefix IS 'Display-safe prefix of the key for identification in UI (e.g., sk_abc123...)';


--
-- Name: COLUMN api_keys.expires_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.expires_at IS 'Optional expiration timestamp - key becomes invalid after this time';


--
-- Name: COLUMN api_keys.usage_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.usage_count IS 'Number of times this key has been used for authentication';


--
-- Name: COLUMN api_keys.permissions; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.permissions IS 'JSONB object containing granular permissions (deprecated - use roles instead)';


--
-- Name: COLUMN api_keys.revoked_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.api_keys.revoked_at IS 'When the key was revoked; NULL when it was not, also for a key deactivated because it expired';


--
-- Name: certificates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.certificates (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    host_id uuid NOT NULL,
    port integer NOT NULL,
    subject_cn text,
    sans text[] DEFAULT '{}'::text[],
    issuer text,
    not_before timestamp with time zone,
    not_after timestamp with time zone,
    key_type character varying(20),
    tls_version character varying(10),
    raw_banner text,
    scanned_at timestamp with time zone DEFAULT now() NOT NULL,
    cipher_suite character varying(100),
    dns_names text[] DEFAULT '{}'::text[] NOT NULL,
    dns_checked_at timestamp with time zone,
    origin public.evidence_origin,
    fingerprint text
);


--
-- Name: host_mac_conflicts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_mac_conflicts (
    host_id uuid NOT NULL,
    reported_mac macaddr NOT NULL,
    vendor character varying(255),
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL,
    mac_source character varying(32),
    CONSTRAINT host_mac_conflicts_mac_source_check CHECK (((mac_source IS NULL) OR ((mac_source)::text = ANY ((ARRAY['arp'::character varying, 'arp_router'::character varying])::text[]))))
);


--
-- Name: COLUMN host_mac_conflicts.mac_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.host_mac_conflicts.mac_source IS 'Who reported reported_mac: arp (local segment) or arp_router (gateway ARP table over SNMP).';


--
-- Name: hosts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.hosts (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    ip_address inet NOT NULL,
    hostname character varying(255),
    mac_address macaddr,
    vendor character varying(255),
    os_family character varying(50),
    os_name character varying(255),
    os_version character varying(100),
    os_confidence integer,
    os_detected_at timestamp with time zone,
    os_method character varying(50),
    os_details jsonb,
    discovery_method character varying(20),
    response_time_ms integer,
    discovery_count integer DEFAULT 0,
    ignore_scanning boolean DEFAULT false,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL,
    status character varying(20) DEFAULT 'up'::character varying,
    status_changed_at timestamp with time zone,
    previous_status character varying(20),
    timeout_count integer DEFAULT 0 NOT NULL,
    response_time_min_ms integer,
    response_time_max_ms integer,
    response_time_avg_ms integer,
    tags text[] DEFAULT '{}'::text[] NOT NULL,
    knowledge_score smallint DEFAULT 0 NOT NULL,
    mdns_name text,
    custom_name character varying(255),
    hostname_source character varying(32),
    notes text,
    device_type character varying(20),
    device_type_source character varying(10),
    device_type_confidence smallint,
    device_type_evidence jsonb,
    os_source character varying(10),
    exclude_scheduled_scans boolean DEFAULT false NOT NULL,
    ip_vacated boolean DEFAULT false NOT NULL,
    mdns_model text,
    mdns_osxvers text,
    mac_source character varying(32),
    is_vip boolean DEFAULT false NOT NULL,
    vip_reason text,
    last_timeout_at timestamp with time zone,
    response_time_count integer DEFAULT 0 NOT NULL,
    response_time_sum_ms bigint DEFAULT 0 NOT NULL,
    last_observed_at timestamp with time zone,
    last_unobserved_seen_at timestamp with time zone,
    last_port_scan_at timestamp with time zone,
    last_port_scan_ports integer,
    hardware_override text,
    CONSTRAINT check_confidence_range CHECK (((os_confidence IS NULL) OR ((os_confidence >= 0) AND (os_confidence <= 100)))),
    CONSTRAINT hosts_device_type_check CHECK (((device_type)::text = ANY ((ARRAY['router'::character varying, 'switch'::character varying, 'access_point'::character varying, 'firewall'::character varying, 'server'::character varying, 'workstation'::character varying, 'laptop'::character varying, 'hypervisor'::character varying, 'nas'::character varying, 'printer'::character varying, 'camera'::character varying, 'phone'::character varying, 'tablet'::character varying, 'tv_media'::character varying, 'appliance'::character varying, 'climate'::character varying, 'energy'::character varying, 'iot'::character varying, 'smart_home'::character varying, 'game_console'::character varying, 'voip'::character varying, 'unknown'::character varying])::text[]))),
    CONSTRAINT hosts_device_type_confidence_check CHECK (((device_type_confidence >= 0) AND (device_type_confidence <= 100))),
    CONSTRAINT hosts_device_type_source_check CHECK (((device_type_source)::text = ANY ((ARRAY['inferred'::character varying, 'manual'::character varying, 'confirmed'::character varying])::text[]))),
    CONSTRAINT hosts_hardware_override_check CHECK ((hardware_override = ANY (ARRAY['physical'::text, 'virtual'::text, 'unknown'::text]))),
    CONSTRAINT hosts_hostname_source_check CHECK (((hostname_source IS NULL) OR ((hostname_source)::text = ANY ((ARRAY['manual'::character varying, 'ptr'::character varying, 'mdns'::character varying, 'snmp'::character varying, 'cert'::character varying])::text[])))),
    CONSTRAINT hosts_last_port_scan_ports_check CHECK ((last_port_scan_ports > 0)),
    CONSTRAINT hosts_mac_source_check CHECK (((mac_source IS NULL) OR ((mac_source)::text = ANY ((ARRAY['arp'::character varying, 'arp_router'::character varying])::text[])))),
    CONSTRAINT hosts_observation_evidence CHECK (((COALESCE(last_observed_at, last_unobserved_seen_at) IS NOT NULL) AND ((last_observed_at IS NULL) OR (last_unobserved_seen_at IS NULL) OR (last_unobserved_seen_at > last_observed_at)))),
    CONSTRAINT hosts_os_source_check CHECK (((os_source)::text = ANY ((ARRAY['detected'::character varying, 'manual'::character varying, 'confirmed'::character varying])::text[]))),
    CONSTRAINT hosts_status_check CHECK (((status)::text = ANY ((ARRAY['up'::character varying, 'down'::character varying, 'unknown'::character varying, 'gone'::character varying])::text[])))
);


--
-- Name: TABLE hosts; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.hosts IS 'Discovered hosts with their properties';


--
-- Name: COLUMN hosts.ip_address; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.ip_address IS 'IPv4 or IPv6 address using PostgreSQL inet type';


--
-- Name: COLUMN hosts.mac_address; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.mac_address IS 'MAC address using PostgreSQL macaddr type';


--
-- Name: COLUMN hosts.os_family; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.os_family IS 'Normalized OS family: Linux, Windows, macOS, iOS, Android, BSD, Embedded or Other. nmap''s raw class (vendor, family, generation, device_class) is kept in os_details.';


--
-- Name: COLUMN hosts.status_changed_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.status_changed_at IS 'Timestamp of the most recent status transition';


--
-- Name: COLUMN hosts.previous_status; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.previous_status IS 'Status value before the most recent transition';


--
-- Name: COLUMN hosts.timeout_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.timeout_count IS 'Consecutive discovery runs without an answer up to last_timeout_at; restarts once last_seen is later';


--
-- Name: COLUMN hosts.response_time_min_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.response_time_min_ms IS 'Minimum response time observed across all discovery runs (ms)';


--
-- Name: COLUMN hosts.response_time_max_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.response_time_max_ms IS 'Maximum response time observed across all discovery runs (ms)';


--
-- Name: COLUMN hosts.response_time_avg_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.response_time_avg_ms IS 'response_time_sum_ms / response_time_count, rounded; an older average while the count is 0 (ms)';


--
-- Name: COLUMN hosts.tags; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.tags IS 'User-defined labels as db.NormalizeHostTags returns them: lowercase, trimmed, without duplicates';


--
-- Name: COLUMN hosts.custom_name; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.custom_name IS 'User-defined display-name override. Wins over any auto-discovered name when non-null. Never written by enrichers.';


--
-- Name: COLUMN hosts.hostname_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.hostname_source IS 'Where hosts.hostname came from: one of manual|ptr|mdns|snmp|cert. NULL means not known, as for each PTR name stored before migration 083';


--
-- Name: COLUMN hosts.device_type; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.device_type IS 'Kind of device (router, printer, camera, ...). NULL = not classified yet.';


--
-- Name: COLUMN hosts.device_type_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.device_type_source IS 'Provenance of device_type: inferred (classifier), confirmed (inferred, and a user agreed) or manual (user override).';


--
-- Name: COLUMN hosts.device_type_confidence; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.device_type_confidence IS 'Classifier confidence 0-100 for inferred device types; NULL for manual.';


--
-- Name: COLUMN hosts.device_type_evidence; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.device_type_evidence IS 'Signals behind an inferred device_type: JSON array of {source, detail, points}. NULL when manual or unclassified.';


--
-- Name: COLUMN hosts.os_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.os_source IS 'manual when a user set the OS, confirmed when a user confirmed the detected one (scans keep both); detected or NULL when it comes from scans.';


--
-- Name: COLUMN hosts.ip_vacated; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.ip_vacated IS 'True when another host took over this host''s last IP. ip_address stays populated as last known IP.';


--
-- Name: COLUMN hosts.mac_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.mac_source IS 'How mac_address was learned: arp (local segment) or arp_router (gateway ARP table over SNMP).';


--
-- Name: COLUMN hosts.last_timeout_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.last_timeout_at IS 'Last discovery run that probed the host and got no answer';


--
-- Name: COLUMN hosts.response_time_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.response_time_count IS 'Response times measured since migration 082; sightings without one are not counted';


--
-- Name: COLUMN hosts.response_time_sum_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.response_time_sum_ms IS 'Sum of the response times in response_time_count (ms)';


--
-- Name: COLUMN hosts.last_observed_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.last_observed_at IS 'Latest time a sweep or a scan got an answer from the host; never a storage time';


--
-- Name: COLUMN hosts.last_unobserved_seen_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.last_unobserved_seen_at IS 'Latest time the record was seen without an observation behind it; NULL once an observation has reached it';


--
-- Name: COLUMN hosts.last_port_scan_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.last_port_scan_at IS 'Latest time a scan stored port results for the host; NULL if none ever did';


--
-- Name: COLUMN hosts.last_port_scan_ports; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.hosts.last_port_scan_ports IS 'Ports that scan probed; NULL when not recorded';


--
-- Name: current_ports; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.current_ports AS
 SELECT h.id AS host_id,
    p.port,
    p.transport,
    p.state,
    p.service,
    p.observed_at,
    p.ip_address,
    p.period,
    p.closed_at,
        CASE
            WHEN (NOT h.is_vip) THEN h.mac_address
            ELSE NULL::macaddr
        END AS mac
   FROM ((public.hosts h
     JOIN public.address_periods held ON ((held.ip_address = h.ip_address)))
     JOIN public.address_ports p ON (((p.ip_address = h.ip_address) AND (p.period = held.period))))
  WHERE ((NOT h.ip_vacated) AND (h.is_vip OR (NOT (EXISTS ( SELECT 1
           FROM public.host_mac_conflicts c
          WHERE (c.host_id = h.id))))));


--
-- Name: discovery_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.discovery_jobs (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    network cidr NOT NULL,
    method character varying(20) NOT NULL,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    hosts_discovered integer DEFAULT 0,
    hosts_responsive integer DEFAULT 0,
    status character varying(20) DEFAULT 'pending'::character varying,
    created_at timestamp with time zone DEFAULT now(),
    network_id uuid,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    error_message text,
    unprivileged boolean DEFAULT false NOT NULL,
    remote boolean DEFAULT false NOT NULL,
    CONSTRAINT discovery_jobs_status_check CHECK (((status)::text = ANY ((ARRAY['pending'::character varying, 'running'::character varying, 'completed'::character varying, 'failed'::character varying])::text[])))
);


--
-- Name: TABLE discovery_jobs; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.discovery_jobs IS 'Network discovery job tracking';


--
-- Name: COLUMN discovery_jobs.network_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.discovery_jobs.network_id IS 'FK to the registered network this job was triggered from; NULL for ad-hoc jobs';


--
-- Name: COLUMN discovery_jobs.updated_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.discovery_jobs.updated_at IS 'When the job row last changed; maintained by trigger_discovery_jobs_updated_at';


--
-- Name: COLUMN discovery_jobs.error_message; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.discovery_jobs.error_message IS 'Why a failed job failed: the run''s error, "stopped by user" or "interrupted by server restart"; NULL otherwise';


--
-- Name: COLUMN discovery_jobs.unprivileged; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.discovery_jobs.unprivileged IS 'nmap ran without raw sockets: TCP connect probes only, no ICMP or ARP, no MAC addresses';


--
-- Name: COLUMN discovery_jobs.remote; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.discovery_jobs.remote IS 'another machine ran the sweep and sent its nmap report to this server';


--
-- Name: dns_cache; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.dns_cache (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    direction character varying(8) NOT NULL,
    lookup_key text NOT NULL,
    resolved_value text DEFAULT ''::text NOT NULL,
    resolved_at timestamp with time zone DEFAULT now() NOT NULL,
    ttl_seconds integer DEFAULT 3600 NOT NULL,
    last_error text,
    CONSTRAINT dns_cache_direction_check CHECK (((direction)::text = ANY ((ARRAY['forward'::character varying, 'reverse'::character varying])::text[]))),
    CONSTRAINT dns_cache_ttl_seconds_check CHECK ((ttl_seconds > 0))
);


--
-- Name: TABLE dns_cache; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.dns_cache IS 'Server-side DNS lookup cache for both forward (name->IP) and reverse (IP->name) resolutions';


--
-- Name: COLUMN dns_cache.direction; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.direction IS '"forward" for A/AAAA queries, "reverse" for PTR queries';


--
-- Name: COLUMN dns_cache.lookup_key; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.lookup_key IS 'The name or IP that was looked up';


--
-- Name: COLUMN dns_cache.resolved_value; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.resolved_value IS 'The result of the lookup; empty string for successful but empty responses';


--
-- Name: COLUMN dns_cache.resolved_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.resolved_at IS 'Wall-clock time of the most recent lookup attempt';


--
-- Name: COLUMN dns_cache.ttl_seconds; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.ttl_seconds IS 'Seconds until this entry is considered stale and should be re-resolved';


--
-- Name: COLUMN dns_cache.last_error; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.dns_cache.last_error IS 'Resolver error from the last attempt, NULL when the last attempt succeeded';


--
-- Name: dns_zone_records; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.dns_zone_records (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    zone_id uuid NOT NULL,
    fqdn character varying(255) NOT NULL,
    record_type character varying(16) NOT NULL,
    value text NOT NULL,
    resolved_ip inet,
    ttl integer DEFAULT 0 NOT NULL,
    host_id uuid,
    last_seen timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: dns_zones; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.dns_zones (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    zone_name character varying(255) NOT NULL,
    provider character varying(32) NOT NULL,
    network_id uuid,
    config jsonb DEFAULT '{}'::jsonb NOT NULL,
    secret_enc text,
    enabled boolean DEFAULT true NOT NULL,
    sync_interval_minutes integer DEFAULT 60 NOT NULL,
    last_synced_at timestamp with time zone,
    last_attempted_at timestamp with time zone,
    last_serial bigint,
    last_record_count integer DEFAULT 0 NOT NULL,
    last_matched_hosts integer DEFAULT 0 NOT NULL,
    last_error text,
    config_version bigint DEFAULT 1 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT dns_zones_provider_check CHECK (((provider)::text = ANY ((ARRAY['axfr'::character varying, 'azure_dns'::character varying, 'azure_private_dns'::character varying])::text[]))),
    CONSTRAINT dns_zones_sync_interval_minutes_check CHECK (((sync_interval_minutes = 0) OR (sync_interval_minutes >= 5))),
    CONSTRAINT dns_zones_zone_name_check CHECK ((((zone_name)::text <> ''::text) AND ((zone_name)::text = lower((zone_name)::text)) AND ((zone_name)::text !~~ '%.'::text)))
);


--
-- Name: host_dismissed_duplicates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_dismissed_duplicates (
    host_low uuid NOT NULL,
    host_high uuid NOT NULL,
    dismissed_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_dismissed_duplicates_order CHECK ((host_low < host_high))
);


--
-- Name: host_dns_records; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_dns_records (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    host_id uuid NOT NULL,
    record_type character varying(10) NOT NULL,
    value text NOT NULL,
    ttl integer,
    resolved_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: host_group_members; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_group_members (
    host_id uuid NOT NULL,
    group_id uuid NOT NULL,
    added_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: host_groups; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_groups (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name character varying(100) NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    filter_rule jsonb,
    color character varying(7),
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: host_history; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_history (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    host_id uuid NOT NULL,
    job_id uuid NOT NULL,
    event_type character varying(50) NOT NULL,
    old_value jsonb,
    new_value jsonb,
    created_at timestamp with time zone DEFAULT now(),
    changed_by character varying(100),
    change_reason text,
    client_ip inet
);


--
-- Name: TABLE host_history; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.host_history IS 'Audit trail of host changes over time';


--
-- Name: host_ip_history; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_ip_history (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    host_id uuid NOT NULL,
    ip_address inet NOT NULL,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL,
    is_current boolean DEFAULT true NOT NULL
);


--
-- Name: host_known_macs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_known_macs (
    host_id uuid NOT NULL,
    mac_address macaddr NOT NULL,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: networks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.networks (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    cidr cidr NOT NULL,
    description text,
    discovery_method character varying(20) DEFAULT 'tcp'::character varying NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    scan_enabled boolean DEFAULT true NOT NULL,
    last_discovery timestamp with time zone,
    last_scan timestamp with time zone,
    host_count integer DEFAULT 0,
    active_host_count integer DEFAULT 0,
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now(),
    created_by character varying(100),
    scan_interval_seconds integer DEFAULT 3600 NOT NULL,
    scan_ports text DEFAULT '22,80,443,8080'::text NOT NULL,
    scan_type character varying(20) DEFAULT 'connect'::character varying NOT NULL,
    modified_by character varying(100),
    gateway_ip inet,
    CONSTRAINT networks_discovery_method_check CHECK (((discovery_method)::text = ANY ((ARRAY['ping'::character varying, 'tcp'::character varying, 'arp'::character varying, 'icmp'::character varying, 'dns'::character varying])::text[]))),
    CONSTRAINT networks_host_counts_check CHECK (((host_count >= 0) AND (active_host_count >= 0) AND (active_host_count <= host_count))),
    CONSTRAINT networks_scan_type_check CHECK (((scan_type)::text = ANY ((ARRAY['connect'::character varying, 'syn'::character varying, 'ack'::character varying, 'udp'::character varying, 'aggressive'::character varying, 'comprehensive'::character varying])::text[])))
);


--
-- Name: TABLE networks; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.networks IS 'Network discovery targets with CIDR ranges and configuration';


--
-- Name: COLUMN networks.cidr; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.cidr IS 'Network CIDR range (e.g., 192.168.1.0/24)';


--
-- Name: COLUMN networks.discovery_method; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.discovery_method IS 'Method for discovering hosts (ping, tcp, arp, icmp, dns)';


--
-- Name: COLUMN networks.is_active; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.is_active IS 'Whether this network is enabled for discovery';


--
-- Name: COLUMN networks.scan_enabled; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.scan_enabled IS 'Whether this network is enabled for detailed scanning';


--
-- Name: COLUMN networks.host_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.host_count IS 'Total number of discovered hosts in this network';


--
-- Name: COLUMN networks.active_host_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.active_host_count IS 'Number of hosts with status=up in this network';


--
-- Name: COLUMN networks.gateway_ip; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.networks.gateway_ip IS 'Router whose SNMP ARP table supplies MAC addresses for hosts on this network. NULL: none.';


--
-- Name: host_network_memberships; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.host_network_memberships AS
 SELECT h.id AS host_id,
    n.id AS network_id,
    h.ip_address,
    n.cidr,
    masklen((n.cidr)::inet) AS mask_len
   FROM (public.hosts h
     JOIN public.networks n ON ((h.ip_address <<= (n.cidr)::inet)));


--
-- Name: VIEW host_network_memberships; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON VIEW public.host_network_memberships IS 'Derived host↔network membership via CIDR containment. A host is a member of every registered network whose CIDR contains its IP. Use mask_len DESC for longest-prefix ordering.';


--
-- Name: host_scan_timings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_scan_timings (
    job_id uuid NOT NULL,
    host_id uuid NOT NULL,
    duration_ms integer NOT NULL,
    port_count integer,
    CONSTRAINT host_scan_timings_duration_ms_check CHECK ((duration_ms > 0)),
    CONSTRAINT host_scan_timings_port_count_check CHECK ((port_count > 0))
);


--
-- Name: host_snmp_data; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_snmp_data (
    host_id uuid NOT NULL,
    sys_name text,
    sys_descr text,
    sys_location text,
    sys_contact text,
    sys_uptime bigint,
    if_count integer,
    interfaces jsonb DEFAULT '[]'::jsonb,
    community character varying(100),
    collected_at timestamp with time zone DEFAULT now() NOT NULL,
    sys_object_id text,
    origin public.evidence_origin
);


--
-- Name: COLUMN host_snmp_data.sys_object_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.host_snmp_data.sys_object_id IS 'SNMP sysObjectID (1.3.6.1.2.1.1.2.0), e.g. .1.3.6.1.4.1.14988.1; NULL when not reported.';


--
-- Name: host_status_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_status_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    host_id uuid NOT NULL,
    from_status character varying(20) NOT NULL,
    to_status character varying(20) NOT NULL,
    changed_at timestamp with time zone DEFAULT now() NOT NULL,
    source character varying(50),
    alert_evaluated_at timestamp with time zone
);


--
-- Name: TABLE host_status_events; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.host_status_events IS 'Audit log of every host status transition';


--
-- Name: COLUMN host_status_events.alert_evaluated_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.host_status_events.alert_evaluated_at IS 'When the alert rules were checked against this event; NULL until then';


--
-- Name: host_timeout_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.host_timeout_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    host_id uuid NOT NULL,
    source character varying(50) DEFAULT 'discovery'::character varying NOT NULL,
    discovery_run_id uuid,
    recorded_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT host_timeout_events_source_check CHECK (((source)::text = ANY ((ARRAY['discovery'::character varying, 'scan'::character varying])::text[])))
);


--
-- Name: TABLE host_timeout_events; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.host_timeout_events IS 'One row per discovery run for each host that did not respond and is gone after the run';


--
-- Name: COLUMN host_timeout_events.source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.host_timeout_events.source IS 'Context that produced the timeout: discovery or scan';


--
-- Name: COLUMN host_timeout_events.discovery_run_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.host_timeout_events.discovery_run_id IS 'Discovery job that triggered this event; NULL for scan-sourced timeouts';


--
-- Name: identity_decision_supersedes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_decision_supersedes (
    decision_id uuid NOT NULL,
    superseded_id uuid NOT NULL
);


--
-- Name: identity_decisions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_decisions (
    id uuid NOT NULL,
    host_id uuid NOT NULL,
    action text NOT NULL,
    kind text NOT NULL,
    address inet,
    transport text NOT NULL,
    port integer NOT NULL,
    virtual_host text NOT NULL,
    product_id text NOT NULL,
    label text NOT NULL,
    family text NOT NULL,
    version text NOT NULL,
    edition text NOT NULL,
    build text NOT NULL,
    confirmed boolean NOT NULL,
    reason text NOT NULL,
    decided_at timestamp with time zone NOT NULL,
    CONSTRAINT identity_decisions_action_check CHECK ((action = ANY (ARRAY['select'::text, 'reject'::text, 'unknown'::text, 'none'::text, 'revoke'::text]))),
    CONSTRAINT identity_decisions_check CHECK (((action = 'revoke'::text) = (kind = ''::text))),
    CONSTRAINT identity_decisions_check1 CHECK (((product_id = ''::text) OR (label = ''::text))),
    CONSTRAINT identity_decisions_check2 CHECK (
CASE
    WHEN (kind = 'software'::text) THEN ((address IS NOT NULL) AND (transport = ANY (ARRAY['tcp'::text, 'udp'::text])) AND ((port >= 1) AND (port <= 65535)))
    ELSE ((address IS NULL) AND (transport = ''::text) AND (port = 0) AND (virtual_host = ''::text))
END),
    CONSTRAINT identity_decisions_kind_check CHECK ((kind = ANY (ARRAY[''::text, 'hardware'::text, 'os'::text, 'software'::text])))
);


--
-- Name: identity_findings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_findings (
    host_id uuid NOT NULL,
    findings jsonb NOT NULL
);


--
-- Name: identity_live_decisions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_live_decisions (
    host_id uuid NOT NULL,
    decision_id uuid NOT NULL
);


--
-- Name: identity_observations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_observations (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    host_id uuid NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    address inet NOT NULL,
    port integer DEFAULT 0 NOT NULL,
    transport text DEFAULT ''::text NOT NULL,
    virtual_host text DEFAULT ''::text NOT NULL,
    state text DEFAULT ''::text NOT NULL,
    source text NOT NULL,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    network_scope uuid,
    observed_mac macaddr,
    probe_state smallint,
    period bigint
);


--
-- Name: identity_schedules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.identity_schedules (
    id text NOT NULL,
    fetched_at timestamp with time zone NOT NULL,
    snapshot jsonb NOT NULL
);


--
-- Name: retained_host_history; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.retained_host_history (
    host_id uuid NOT NULL,
    first_job_id uuid,
    first_scanned_at timestamp with time zone,
    timing_job_id uuid,
    timing_completed_at timestamp with time zone,
    duration_ms integer,
    port_count integer
);


--
-- Name: TABLE retained_host_history; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.retained_host_history IS 'First scan and latest completed timing from scan history the retention task deleted';


--
-- Name: scan_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scan_jobs (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    network_id uuid,
    profile_id character varying(100),
    status character varying(20) DEFAULT 'pending'::character varying,
    started_at timestamp with time zone,
    completed_at timestamp with time zone,
    error_message text,
    scan_stats jsonb,
    created_at timestamp with time zone DEFAULT now(),
    progress_percent integer DEFAULT 0,
    timeout_at timestamp with time zone,
    execution_details jsonb,
    worker_id character varying(100),
    created_by character varying(100),
    source character varying(50),
    queued_at timestamp with time zone,
    results_purged_at timestamp with time zone,
    CONSTRAINT check_job_timing CHECK (((completed_at IS NULL) OR (started_at IS NULL) OR (completed_at >= started_at))),
    CONSTRAINT check_progress_range CHECK (((progress_percent >= 0) AND (progress_percent <= 100))),
    CONSTRAINT check_status_timing CHECK (((((status)::text = 'pending'::text) AND (started_at IS NULL)) OR (((status)::text = 'running'::text) AND (started_at IS NOT NULL)) OR (((status)::text = ANY ((ARRAY['completed'::character varying, 'failed'::character varying])::text[])) AND (started_at IS NOT NULL)))),
    CONSTRAINT scan_jobs_status_check CHECK (((status)::text = ANY ((ARRAY['pending'::character varying, 'running'::character varying, 'completed'::character varying, 'failed'::character varying])::text[])))
);


--
-- Name: TABLE scan_jobs; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.scan_jobs IS 'Individual scan job tracking and status';


--
-- Name: COLUMN scan_jobs.progress_percent; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.progress_percent IS 'Scan completion percentage (0-100)';


--
-- Name: COLUMN scan_jobs.timeout_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.timeout_at IS 'When the scan job should timeout';


--
-- Name: COLUMN scan_jobs.execution_details; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.execution_details IS 'Additional execution context and metadata';


--
-- Name: COLUMN scan_jobs.worker_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.worker_id IS 'Identifier of worker/process executing the scan';


--
-- Name: COLUMN scan_jobs.source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.source IS 'Origin of the scan: api (user-triggered), auto (post-scan auto-progression), scheduled (cron job)';


--
-- Name: COLUMN scan_jobs.queued_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.queued_at IS 'When the scan was submitted for execution; a pending scan with queued_at set is waiting for a worker';


--
-- Name: COLUMN scan_jobs.results_purged_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scan_jobs.results_purged_at IS 'When the retention task last deleted results of this scan; NULL if it never did';


--
-- Name: latest_host_scan_timing; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.latest_host_scan_timing AS
 SELECT DISTINCT ON (t.host_id) t.host_id,
    t.duration_ms,
    t.port_count,
    ((t.duration_ms)::double precision / (t.port_count)::double precision) AS ms_per_port,
    ((t.duration_ms >= 10000) AND ((t.duration_ms)::bigint >= ((100)::bigint * t.port_count))) AS slow
   FROM ( SELECT s.host_id,
            s.duration_ms,
            s.port_count,
            j.completed_at,
            j.id AS job_id
           FROM (public.host_scan_timings s
             JOIN public.scan_jobs j ON ((j.id = s.job_id)))
          WHERE (((j.status)::text = 'completed'::text) AND (NOT public.scan_uses_service_detection(j.execution_details)))
        UNION ALL
         SELECT retained_host_history.host_id,
            retained_host_history.duration_ms,
            retained_host_history.port_count,
            retained_host_history.timing_completed_at,
            retained_host_history.timing_job_id
           FROM public.retained_host_history
          WHERE (retained_host_history.duration_ms IS NOT NULL)) t
  ORDER BY t.host_id, t.completed_at DESC NULLS LAST, t.job_id DESC;


--
-- Name: network_exclusions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_exclusions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    network_id uuid,
    excluded_cidr cidr NOT NULL,
    reason text,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by character varying(100)
);


--
-- Name: TABLE network_exclusions; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.network_exclusions IS 'IP addresses and ranges to exclude from discovery and scanning';


--
-- Name: COLUMN network_exclusions.network_id; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.network_exclusions.network_id IS 'Network to apply exclusion to, NULL for global exclusions';


--
-- Name: COLUMN network_exclusions.excluded_cidr; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.network_exclusions.excluded_cidr IS 'CIDR range to exclude, use /32 for single IPs';


--
-- Name: COLUMN network_exclusions.reason; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.network_exclusions.reason IS 'Human-readable reason for exclusion (e.g., "Router", "Critical server")';


--
-- Name: port_banners; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.port_banners (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    host_id uuid NOT NULL,
    port integer NOT NULL,
    protocol character varying(10) DEFAULT 'tcp'::character varying NOT NULL,
    raw_banner text,
    service character varying(100),
    version character varying(100),
    scanned_at timestamp with time zone DEFAULT now() NOT NULL,
    http_title text,
    ssh_key_fingerprint text,
    http_status_code smallint,
    http_redirect text,
    http_response_headers jsonb,
    extended_probe_done boolean DEFAULT false NOT NULL,
    service_guessed boolean DEFAULT false NOT NULL,
    origin public.evidence_origin,
    script_banner text,
    script_title text,
    script_origin public.evidence_origin
);


--
-- Name: COLUMN port_banners.service_guessed; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.port_banners.service_guessed IS 'TRUE when service comes from the port catalog rather than the banner or a fingerprint rule';


--
-- Name: port_definitions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.port_definitions (
    port integer NOT NULL,
    protocol character varying(10) NOT NULL,
    service character varying(100) NOT NULL,
    description text,
    category character varying(50),
    os_families text[] DEFAULT '{}'::text[],
    is_standard boolean DEFAULT true NOT NULL
);


--
-- Name: port_scans; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.port_scans (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    job_id uuid NOT NULL,
    host_id uuid NOT NULL,
    port integer NOT NULL,
    protocol character varying(10) DEFAULT 'tcp'::character varying,
    state character varying(20) NOT NULL,
    service_name character varying(100),
    service_version character varying(255),
    service_product character varying(255),
    banner text,
    scanned_at timestamp with time zone DEFAULT now(),
    scan_duration_ms integer,
    origin public.evidence_origin,
    CONSTRAINT port_scans_port_check CHECK (((port >= 1) AND (port <= 65535))),
    CONSTRAINT port_scans_protocol_check CHECK (((protocol)::text = ANY ((ARRAY['tcp'::character varying, 'udp'::character varying])::text[]))),
    CONSTRAINT port_scans_state_check CHECK (((state)::text = ANY ((ARRAY['open'::character varying, 'closed'::character varying, 'filtered'::character varying, 'unknown'::character varying])::text[])))
);


--
-- Name: TABLE port_scans; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.port_scans IS 'Port scan results for each host';


--
-- Name: COLUMN port_scans.scanned_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.port_scans.scanned_at IS 'When the scan found the port in this state; when the result was stored if that is unknown (origin is NULL)';


--
-- Name: COLUMN port_scans.scan_duration_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.port_scans.scan_duration_ms IS 'Wall-clock milliseconds nmap spent scanning this host in this job, derived from the per-host start/end timestamps in the nmap XML output. NULL when nmap did not report per-host timing (e.g. host was down).';


--
-- Name: retained_port_states; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.retained_port_states (
    host_id uuid NOT NULL,
    port integer NOT NULL,
    protocol character varying(10) NOT NULL,
    id uuid NOT NULL,
    state character varying(20) NOT NULL,
    service_name character varying(100),
    service_version character varying(255),
    service_product character varying(255),
    banner text,
    scanned_at timestamp with time zone,
    first_open_at timestamp with time zone,
    first_open_job_id uuid,
    origin public.evidence_origin
);


--
-- Name: TABLE retained_port_states; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.retained_port_states IS 'Latest port state from scan history the retention task deleted; newer port_scans rows supersede it';


--
-- Name: COLUMN retained_port_states.first_open_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.retained_port_states.first_open_at IS 'When a deleted scan first saw the port open';


--
-- Name: port_observations; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.port_observations AS
 SELECT port_scans.id,
    port_scans.job_id,
    port_scans.host_id,
    port_scans.port,
    port_scans.protocol,
    port_scans.state,
    port_scans.service_name,
    port_scans.service_version,
    port_scans.service_product,
    port_scans.banner,
    port_scans.scanned_at,
        CASE
            WHEN ((port_scans.state)::text = 'open'::text) THEN port_scans.scanned_at
            ELSE NULL::timestamp with time zone
        END AS first_open_at,
        CASE
            WHEN ((port_scans.state)::text = 'open'::text) THEN port_scans.job_id
            ELSE NULL::uuid
        END AS first_open_job_id,
    port_scans.origin
   FROM public.port_scans
UNION ALL
 SELECT retained_port_states.id,
    NULL::uuid AS job_id,
    retained_port_states.host_id,
    retained_port_states.port,
    retained_port_states.protocol,
    retained_port_states.state,
    retained_port_states.service_name,
    retained_port_states.service_version,
    retained_port_states.service_product,
    retained_port_states.banner,
    retained_port_states.scanned_at,
    retained_port_states.first_open_at,
    retained_port_states.first_open_job_id,
    retained_port_states.origin
   FROM public.retained_port_states;


--
-- Name: roles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.roles (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(100) NOT NULL,
    description text,
    permissions jsonb DEFAULT '{}'::jsonb NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    is_system boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    created_by uuid,
    CONSTRAINT roles_name_format CHECK (((name)::text ~ '^[a-zA-Z][a-zA-Z0-9_-]*$'::text)),
    CONSTRAINT roles_name_length CHECK (((char_length((name)::text) >= 1) AND (char_length((name)::text) <= 100)))
);


--
-- Name: TABLE roles; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.roles IS 'Roles for role-based access control (RBAC) system';


--
-- Name: COLUMN roles.name; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.roles.name IS 'Unique role name (e.g., admin, readonly, operator)';


--
-- Name: COLUMN roles.description; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.roles.description IS 'Human-readable description of the role';


--
-- Name: COLUMN roles.permissions; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.roles.permissions IS 'JSONB object defining what actions this role can perform';


--
-- Name: COLUMN roles.is_system; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.roles.is_system IS 'System roles cannot be deleted and are managed by code';


--
-- Name: scan_address_changes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scan_address_changes (
    ip_address inet NOT NULL,
    changed_in xid8 NOT NULL
);


--
-- Name: scan_performance_stats; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.scan_performance_stats AS
 SELECT date_trunc('day'::text, sj.created_at) AS scan_date,
    count(*) AS total_jobs,
    count(*) FILTER (WHERE ((sj.status)::text = 'completed'::text)) AS completed_jobs,
    count(*) FILTER (WHERE ((sj.status)::text = 'failed'::text)) AS failed_jobs,
    avg(EXTRACT(epoch FROM (sj.completed_at - sj.started_at))) AS avg_duration_seconds,
    sum(COALESCE(((sj.scan_stats ->> 'total_hosts'::text))::integer, 0)) AS total_hosts_scanned,
    sum(COALESCE(((sj.scan_stats ->> 'hosts_up'::text))::integer, 0)) AS total_hosts_up
   FROM public.scan_jobs sj
  WHERE (sj.created_at > (now() - '30 days'::interval))
  GROUP BY (date_trunc('day'::text, sj.created_at))
  ORDER BY (date_trunc('day'::text, sj.created_at)) DESC;


--
-- Name: VIEW scan_performance_stats; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON VIEW public.scan_performance_stats IS 'Daily scan performance metrics for monitoring and reporting';


--
-- Name: scan_profiles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scan_profiles (
    id character varying(100) NOT NULL,
    name character varying(255) NOT NULL,
    description text,
    os_family text[],
    os_pattern text[],
    ports text NOT NULL,
    scan_type character varying(20) NOT NULL,
    timing character varying(20) DEFAULT 'normal'::character varying,
    scripts text[],
    options jsonb,
    priority integer DEFAULT 0,
    built_in boolean DEFAULT false,
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now(),
    CONSTRAINT scan_profiles_scan_type_check CHECK (((scan_type)::text = ANY ((ARRAY['connect'::character varying, 'syn'::character varying, 'ack'::character varying, 'udp'::character varying, 'aggressive'::character varying, 'comprehensive'::character varying])::text[])))
);


--
-- Name: TABLE scan_profiles; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.scan_profiles IS 'Scan profiles including comprehensive scan type configurations for TCP, UDP, and specialized scanning scenarios';


--
-- Name: scan_type_usage_stats; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.scan_type_usage_stats AS
 SELECT n.scan_type,
    count(DISTINCT n.id) AS target_count,
    count(sj.id) AS total_jobs,
    count(sj.id) FILTER (WHERE ((sj.status)::text = 'completed'::text)) AS completed_jobs,
    count(sj.id) FILTER (WHERE ((sj.status)::text = 'failed'::text)) AS failed_jobs,
    max(sj.completed_at) AS last_used
   FROM (public.networks n
     LEFT JOIN public.scan_jobs sj ON ((n.id = sj.network_id)))
  GROUP BY n.scan_type
  ORDER BY (count(sj.id)) DESC;


--
-- Name: VIEW scan_type_usage_stats; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON VIEW public.scan_type_usage_stats IS 'Statistics showing usage patterns of different scan types';


--
-- Name: scheduled_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_jobs (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    type character varying(20) NOT NULL,
    cron_expression character varying(100) NOT NULL,
    config jsonb NOT NULL,
    enabled boolean DEFAULT true,
    last_run timestamp with time zone,
    next_run timestamp with time zone,
    created_at timestamp with time zone DEFAULT now(),
    last_run_duration_ms integer,
    last_run_status character varying(20),
    consecutive_failures integer DEFAULT 0,
    max_failures integer DEFAULT 5,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    run_count integer DEFAULT 0 NOT NULL,
    success_count integer DEFAULT 0 NOT NULL,
    error_count integer DEFAULT 0 NOT NULL,
    last_error text,
    CONSTRAINT check_last_run_status CHECK (((last_run_status)::text = ANY ((ARRAY['success'::character varying, 'failed'::character varying, 'timeout'::character varying, 'cancelled'::character varying])::text[]))),
    CONSTRAINT scheduled_jobs_type_check CHECK (((type)::text = ANY ((ARRAY['discovery'::character varying, 'scan'::character varying, 'smart_scan'::character varying])::text[])))
);


--
-- Name: TABLE scheduled_jobs; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.scheduled_jobs IS 'Scheduled recurring scan and discovery jobs';


--
-- Name: COLUMN scheduled_jobs.consecutive_failures; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.consecutive_failures IS 'Number of consecutive failures for alerting';


--
-- Name: COLUMN scheduled_jobs.max_failures; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.max_failures IS 'Maximum failures before disabling job';


--
-- Name: COLUMN scheduled_jobs.updated_at; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.updated_at IS 'When the schedule''s settings or enabled state last changed';


--
-- Name: COLUMN scheduled_jobs.run_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.run_count IS 'Runs the scheduler started, including skipped ones';


--
-- Name: COLUMN scheduled_jobs.success_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.success_count IS 'Runs that succeeded';


--
-- Name: COLUMN scheduled_jobs.error_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.error_count IS 'Runs that failed';


--
-- Name: COLUMN scheduled_jobs.last_error; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.scheduled_jobs.last_error IS 'Why the last run failed; NULL when it did not';


--
-- Name: services; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.services (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    port_scan_id uuid NOT NULL,
    service_type character varying(100),
    version character varying(255),
    cpe character varying(255),
    confidence integer,
    details jsonb,
    detected_at timestamp with time zone DEFAULT now(),
    CONSTRAINT services_confidence_check CHECK (((confidence >= 0) AND (confidence <= 100)))
);


--
-- Name: TABLE services; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.services IS 'Detailed service detection results';


--
-- Name: settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.settings (
    key character varying(100) NOT NULL,
    value jsonb NOT NULL,
    description text,
    type character varying(20) DEFAULT 'string'::character varying NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: snmp_credentials; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.snmp_credentials (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    network_id uuid,
    version character varying(4) DEFAULT 'v2c'::character varying NOT NULL,
    community text,
    username text,
    auth_proto character varying(8),
    auth_pass text,
    priv_proto character varying(8),
    priv_pass text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT snmp_credentials_auth_proto_check CHECK (((auth_proto IS NULL) OR ((auth_proto)::text = ANY ((ARRAY['MD5'::character varying, 'SHA'::character varying])::text[])))),
    CONSTRAINT snmp_credentials_priv_proto_check CHECK (((priv_proto IS NULL) OR ((priv_proto)::text = ANY ((ARRAY['DES'::character varying, 'AES'::character varying])::text[])))),
    CONSTRAINT snmp_credentials_version_check CHECK (((version)::text = ANY ((ARRAY['v2c'::character varying, 'v3'::character varying])::text[])))
);


--
-- Name: ui_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ui_sessions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    token_hash character(64) NOT NULL,
    api_key_id uuid,
    config_key_hash character(64),
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    oidc_issuer text,
    oidc_subject text,
    display_name text,
    preferred_username text,
    role text,
    CONSTRAINT ui_sessions_expires_after_created CHECK ((expires_at > created_at)),
    CONSTRAINT ui_sessions_oidc_columns CHECK (((oidc_subject IS NOT NULL) OR ((role IS NULL) AND (oidc_issuer IS NULL) AND (display_name IS NULL) AND (preferred_username IS NULL)))),
    CONSTRAINT ui_sessions_oidc_identity CHECK (((oidc_subject IS NULL) OR ((oidc_issuer IS NOT NULL) AND (role = ANY (ARRAY['admin'::text, 'operator'::text, 'readonly'::text]))))),
    CONSTRAINT ui_sessions_one_credential CHECK ((((((api_key_id IS NOT NULL))::integer + ((config_key_hash IS NOT NULL))::integer) + ((oidc_subject IS NOT NULL))::integer) = 1))
);


--
-- Name: webhook_delivery_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webhook_delivery_log (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    endpoint_id uuid NOT NULL,
    event_type text NOT NULL,
    payload jsonb NOT NULL,
    status_code integer,
    attempt_count integer DEFAULT 0 NOT NULL,
    last_error text,
    delivered_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: webhook_endpoints; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webhook_endpoints (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    url text NOT NULL,
    secret text NOT NULL,
    events text[] NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: address_periods address_periods_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_periods
    ADD CONSTRAINT address_periods_pkey PRIMARY KEY (ip_address);


--
-- Name: address_ports address_ports_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.address_ports
    ADD CONSTRAINT address_ports_pkey PRIMARY KEY (ip_address, port, transport);


--
-- Name: alert_rules alert_rules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.alert_rules
    ADD CONSTRAINT alert_rules_pkey PRIMARY KEY (id);


--
-- Name: api_key_roles api_key_roles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_key_roles
    ADD CONSTRAINT api_key_roles_pkey PRIMARY KEY (api_key_id, role_id);


--
-- Name: api_keys api_keys_key_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_key_hash_key UNIQUE (key_hash);


--
-- Name: api_keys api_keys_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_pkey PRIMARY KEY (id);


--
-- Name: certificates certificates_host_id_port_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.certificates
    ADD CONSTRAINT certificates_host_id_port_key UNIQUE (host_id, port);


--
-- Name: certificates certificates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.certificates
    ADD CONSTRAINT certificates_pkey PRIMARY KEY (id);


--
-- Name: discovery_jobs discovery_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.discovery_jobs
    ADD CONSTRAINT discovery_jobs_pkey PRIMARY KEY (id);


--
-- Name: dns_cache dns_cache_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_cache
    ADD CONSTRAINT dns_cache_pkey PRIMARY KEY (id);


--
-- Name: dns_zone_records dns_zone_records_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_zone_records
    ADD CONSTRAINT dns_zone_records_pkey PRIMARY KEY (id);


--
-- Name: dns_zones dns_zones_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_zones
    ADD CONSTRAINT dns_zones_pkey PRIMARY KEY (id);


--
-- Name: host_dismissed_duplicates host_dismissed_duplicates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_dismissed_duplicates
    ADD CONSTRAINT host_dismissed_duplicates_pkey PRIMARY KEY (host_low, host_high);


--
-- Name: host_dns_records host_dns_records_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_dns_records
    ADD CONSTRAINT host_dns_records_pkey PRIMARY KEY (id);


--
-- Name: host_group_members host_group_members_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_group_members
    ADD CONSTRAINT host_group_members_pkey PRIMARY KEY (host_id, group_id);


--
-- Name: host_groups host_groups_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_groups
    ADD CONSTRAINT host_groups_pkey PRIMARY KEY (id);


--
-- Name: host_history host_history_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_history
    ADD CONSTRAINT host_history_pkey PRIMARY KEY (id);


--
-- Name: host_ip_history host_ip_history_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_ip_history
    ADD CONSTRAINT host_ip_history_pkey PRIMARY KEY (id);


--
-- Name: host_known_macs host_known_macs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_known_macs
    ADD CONSTRAINT host_known_macs_pkey PRIMARY KEY (host_id, mac_address);


--
-- Name: host_mac_conflicts host_mac_conflicts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_mac_conflicts
    ADD CONSTRAINT host_mac_conflicts_pkey PRIMARY KEY (host_id, reported_mac);


--
-- Name: host_scan_timings host_scan_timings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_scan_timings
    ADD CONSTRAINT host_scan_timings_pkey PRIMARY KEY (job_id, host_id);


--
-- Name: host_snmp_data host_snmp_data_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_snmp_data
    ADD CONSTRAINT host_snmp_data_pkey PRIMARY KEY (host_id);


--
-- Name: host_status_events host_status_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_status_events
    ADD CONSTRAINT host_status_events_pkey PRIMARY KEY (id);


--
-- Name: host_timeout_events host_timeout_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_timeout_events
    ADD CONSTRAINT host_timeout_events_pkey PRIMARY KEY (id);


--
-- Name: hosts hosts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosts
    ADD CONSTRAINT hosts_pkey PRIMARY KEY (id);


--
-- Name: identity_decision_supersedes identity_decision_supersedes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decision_supersedes
    ADD CONSTRAINT identity_decision_supersedes_pkey PRIMARY KEY (decision_id, superseded_id);


--
-- Name: identity_decision_supersedes identity_decision_supersedes_superseded_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decision_supersedes
    ADD CONSTRAINT identity_decision_supersedes_superseded_id_key UNIQUE (superseded_id);


--
-- Name: identity_decisions identity_decisions_host_id_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decisions
    ADD CONSTRAINT identity_decisions_host_id_id_key UNIQUE (host_id, id);


--
-- Name: identity_decisions identity_decisions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decisions
    ADD CONSTRAINT identity_decisions_pkey PRIMARY KEY (id);


--
-- Name: identity_findings identity_findings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_findings
    ADD CONSTRAINT identity_findings_pkey PRIMARY KEY (host_id);


--
-- Name: identity_live_decisions identity_live_decisions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_live_decisions
    ADD CONSTRAINT identity_live_decisions_pkey PRIMARY KEY (host_id, decision_id);


--
-- Name: identity_observations identity_observations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_observations
    ADD CONSTRAINT identity_observations_pkey PRIMARY KEY (id);


--
-- Name: identity_schedules identity_schedules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_schedules
    ADD CONSTRAINT identity_schedules_pkey PRIMARY KEY (id);


--
-- Name: network_exclusions network_exclusions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_exclusions
    ADD CONSTRAINT network_exclusions_pkey PRIMARY KEY (id);


--
-- Name: networks networks_cidr_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.networks
    ADD CONSTRAINT networks_cidr_key UNIQUE (cidr);


--
-- Name: networks networks_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.networks
    ADD CONSTRAINT networks_name_key UNIQUE (name);


--
-- Name: networks networks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.networks
    ADD CONSTRAINT networks_pkey PRIMARY KEY (id);


--
-- Name: port_banners port_banners_host_id_port_protocol_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_banners
    ADD CONSTRAINT port_banners_host_id_port_protocol_key UNIQUE (host_id, port, protocol);


--
-- Name: port_banners port_banners_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_banners
    ADD CONSTRAINT port_banners_pkey PRIMARY KEY (id);


--
-- Name: port_definitions port_definitions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_definitions
    ADD CONSTRAINT port_definitions_pkey PRIMARY KEY (port, protocol);


--
-- Name: port_scans port_scans_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_scans
    ADD CONSTRAINT port_scans_pkey PRIMARY KEY (id);


--
-- Name: retained_host_history retained_host_history_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retained_host_history
    ADD CONSTRAINT retained_host_history_pkey PRIMARY KEY (host_id);


--
-- Name: retained_port_states retained_port_states_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retained_port_states
    ADD CONSTRAINT retained_port_states_pkey PRIMARY KEY (host_id, port, protocol);


--
-- Name: roles roles_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_name_key UNIQUE (name);


--
-- Name: roles roles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.roles
    ADD CONSTRAINT roles_pkey PRIMARY KEY (id);


--
-- Name: scan_address_changes scan_address_changes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scan_address_changes
    ADD CONSTRAINT scan_address_changes_pkey PRIMARY KEY (ip_address);


--
-- Name: scan_jobs scan_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scan_jobs
    ADD CONSTRAINT scan_jobs_pkey PRIMARY KEY (id);


--
-- Name: scan_profiles scan_profiles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scan_profiles
    ADD CONSTRAINT scan_profiles_pkey PRIMARY KEY (id);


--
-- Name: scheduled_jobs scheduled_jobs_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_jobs
    ADD CONSTRAINT scheduled_jobs_name_key UNIQUE (name);


--
-- Name: scheduled_jobs scheduled_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_jobs
    ADD CONSTRAINT scheduled_jobs_pkey PRIMARY KEY (id);


--
-- Name: services services_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.services
    ADD CONSTRAINT services_pkey PRIMARY KEY (id);


--
-- Name: settings settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.settings
    ADD CONSTRAINT settings_pkey PRIMARY KEY (key);


--
-- Name: snmp_credentials snmp_credentials_network_id_version_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snmp_credentials
    ADD CONSTRAINT snmp_credentials_network_id_version_key UNIQUE NULLS NOT DISTINCT (network_id, version);


--
-- Name: snmp_credentials snmp_credentials_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snmp_credentials
    ADD CONSTRAINT snmp_credentials_pkey PRIMARY KEY (id);


--
-- Name: ui_sessions ui_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ui_sessions
    ADD CONSTRAINT ui_sessions_pkey PRIMARY KEY (id);


--
-- Name: ui_sessions ui_sessions_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ui_sessions
    ADD CONSTRAINT ui_sessions_token_hash_key UNIQUE (token_hash);


--
-- Name: port_scans unique_host_port_protocol_scan; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_scans
    ADD CONSTRAINT unique_host_port_protocol_scan UNIQUE (job_id, host_id, port, protocol);


--
-- Name: dns_cache uq_dns_cache_entry; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_cache
    ADD CONSTRAINT uq_dns_cache_entry UNIQUE (direction, lookup_key, resolved_value);


--
-- Name: host_groups uq_host_groups_name; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_groups
    ADD CONSTRAINT uq_host_groups_name UNIQUE (name);


--
-- Name: webhook_delivery_log webhook_delivery_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhook_delivery_log
    ADD CONSTRAINT webhook_delivery_log_pkey PRIMARY KEY (id);


--
-- Name: webhook_endpoints webhook_endpoints_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhook_endpoints
    ADD CONSTRAINT webhook_endpoints_pkey PRIMARY KEY (id);


--
-- Name: alert_rules_group_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX alert_rules_group_id_idx ON public.alert_rules USING btree (group_id) WHERE (group_id IS NOT NULL);


--
-- Name: alert_rules_host_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX alert_rules_host_id_idx ON public.alert_rules USING btree (host_id) WHERE (host_id IS NOT NULL);


--
-- Name: alert_rules_tag_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX alert_rules_tag_idx ON public.alert_rules USING btree (tag) WHERE (tag IS NOT NULL);


--
-- Name: host_scan_timings_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX host_scan_timings_host ON public.host_scan_timings USING btree (host_id);


--
-- Name: identity_collected_by_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX identity_collected_by_host ON public.identity_observations USING btree (host_id, address, source, transport, port, observed_at DESC) WHERE (state = 'collected'::text);


--
-- Name: identity_decisions_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX identity_decisions_history ON public.identity_decisions USING btree (host_id, decided_at, id);


--
-- Name: identity_observations_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX identity_observations_subject ON public.identity_observations USING btree (host_id, address, port, transport, observed_at);


--
-- Name: idx_api_key_roles_api_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_key_roles_api_key ON public.api_key_roles USING btree (api_key_id);


--
-- Name: idx_api_key_roles_granted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_key_roles_granted_at ON public.api_key_roles USING btree (granted_at DESC);


--
-- Name: idx_api_key_roles_role; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_key_roles_role ON public.api_key_roles USING btree (role_id);


--
-- Name: idx_api_keys_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_active ON public.api_keys USING btree (is_active) WHERE (is_active = true);


--
-- Name: idx_api_keys_active_valid; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_active_valid ON public.api_keys USING btree (key_hash, last_used_at) WHERE (is_active = true);


--
-- Name: idx_api_keys_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_created_at ON public.api_keys USING btree (created_at DESC);


--
-- Name: idx_api_keys_expires_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_expires_at ON public.api_keys USING btree (expires_at) WHERE ((expires_at IS NOT NULL) AND (is_active = true));


--
-- Name: idx_api_keys_key_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_key_hash ON public.api_keys USING btree (key_hash) WHERE (is_active = true);


--
-- Name: idx_api_keys_last_used; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_keys_last_used ON public.api_keys USING btree (last_used_at DESC) WHERE (is_active = true);


--
-- Name: idx_certificates_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_certificates_expiry ON public.certificates USING btree (not_after);


--
-- Name: idx_certificates_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_certificates_host ON public.certificates USING btree (host_id);


--
-- Name: idx_discovery_jobs_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_discovery_jobs_created_at ON public.discovery_jobs USING btree (created_at);


--
-- Name: idx_discovery_jobs_network; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_discovery_jobs_network ON public.discovery_jobs USING btree (network);


--
-- Name: idx_discovery_jobs_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_discovery_jobs_network_id ON public.discovery_jobs USING btree (network_id);


--
-- Name: idx_discovery_jobs_one_running_per_network; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_discovery_jobs_one_running_per_network ON public.discovery_jobs USING btree (network_id) WHERE (((status)::text = 'running'::text) AND (network_id IS NOT NULL));


--
-- Name: INDEX idx_discovery_jobs_one_running_per_network; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON INDEX public.idx_discovery_jobs_one_running_per_network IS 'At most one running discovery job per registered network (#1307)';


--
-- Name: idx_discovery_jobs_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_discovery_jobs_status ON public.discovery_jobs USING btree (status);


--
-- Name: idx_dns_cache_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_cache_lookup ON public.dns_cache USING btree (direction, lookup_key);


--
-- Name: idx_dns_cache_resolved_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_cache_resolved_at ON public.dns_cache USING btree (resolved_at);


--
-- Name: idx_dns_zone_records_fqdn; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zone_records_fqdn ON public.dns_zone_records USING btree (lower((fqdn)::text));


--
-- Name: idx_dns_zone_records_host_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zone_records_host_id ON public.dns_zone_records USING btree (host_id) WHERE (host_id IS NOT NULL);


--
-- Name: idx_dns_zone_records_resolved_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zone_records_resolved_ip ON public.dns_zone_records USING btree (resolved_ip) WHERE (resolved_ip IS NOT NULL);


--
-- Name: idx_dns_zone_records_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_dns_zone_records_unique ON public.dns_zone_records USING btree (zone_id, fqdn, record_type, md5(value), resolved_ip) NULLS NOT DISTINCT;


--
-- Name: idx_dns_zone_records_zone_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zone_records_zone_id ON public.dns_zone_records USING btree (zone_id);


--
-- Name: idx_dns_zones_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_dns_zones_name ON public.dns_zones USING btree (lower((name)::text));


--
-- Name: idx_dns_zones_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zones_network_id ON public.dns_zones USING btree (network_id) WHERE (network_id IS NOT NULL);


--
-- Name: idx_dns_zones_zone_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_dns_zones_zone_name ON public.dns_zones USING btree (zone_name);


--
-- Name: idx_host_dns_records_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_dns_records_host ON public.host_dns_records USING btree (host_id);


--
-- Name: idx_host_group_members_group_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_group_members_group_id ON public.host_group_members USING btree (group_id);


--
-- Name: idx_host_history_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_history_created_at ON public.host_history USING btree (created_at);


--
-- Name: idx_host_history_event_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_history_event_type ON public.host_history USING btree (event_type);


--
-- Name: idx_host_history_host_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_history_host_created ON public.host_history USING btree (host_id, created_at);


--
-- Name: idx_host_history_host_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_history_host_id ON public.host_history USING btree (host_id);


--
-- Name: idx_host_ip_history_host_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_host_ip_history_host_ip ON public.host_ip_history USING btree (host_id, ip_address);


--
-- Name: idx_host_ip_history_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_ip_history_ip ON public.host_ip_history USING btree (ip_address);


--
-- Name: idx_host_known_macs_mac; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_known_macs_mac ON public.host_known_macs USING btree (mac_address);


--
-- Name: idx_host_status_events_alert_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_status_events_alert_pending ON public.host_status_events USING btree (changed_at) WHERE (alert_evaluated_at IS NULL);


--
-- Name: idx_host_status_events_changed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_status_events_changed_at ON public.host_status_events USING btree (changed_at DESC);


--
-- Name: idx_host_status_events_host_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_status_events_host_id ON public.host_status_events USING btree (host_id, changed_at DESC);


--
-- Name: idx_host_timeout_events_host_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_timeout_events_host_id ON public.host_timeout_events USING btree (host_id, recorded_at DESC);


--
-- Name: idx_host_timeout_events_run_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_host_timeout_events_run_id ON public.host_timeout_events USING btree (discovery_run_id) WHERE (discovery_run_id IS NOT NULL);


--
-- Name: idx_hosts_current_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_hosts_current_ip ON public.hosts USING btree (ip_address) WHERE (NOT ip_vacated);


--
-- Name: idx_hosts_device_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_device_type ON public.hosts USING btree (device_type);


--
-- Name: idx_hosts_discovery_method; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_discovery_method ON public.hosts USING btree (discovery_method) WHERE (discovery_method IS NOT NULL);


--
-- Name: idx_hosts_discovery_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_discovery_status ON public.hosts USING btree (discovery_method, status, last_seen) WHERE (discovery_method IS NOT NULL);


--
-- Name: idx_hosts_gone; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_gone ON public.hosts USING btree (last_seen DESC) WHERE ((status)::text = 'gone'::text);


--
-- Name: idx_hosts_ignore_scanning; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_ignore_scanning ON public.hosts USING btree (ignore_scanning) WHERE (ignore_scanning = false);


--
-- Name: idx_hosts_ip_address; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_ip_address ON public.hosts USING gist (ip_address);


--
-- Name: idx_hosts_last_seen; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_last_seen ON public.hosts USING btree (last_seen);


--
-- Name: idx_hosts_mac_address; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_mac_address ON public.hosts USING btree (mac_address) WHERE (mac_address IS NOT NULL);


--
-- Name: idx_hosts_os_family; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_os_family ON public.hosts USING btree (os_family) WHERE (os_family IS NOT NULL);


--
-- Name: idx_hosts_os_family_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_os_family_status ON public.hosts USING btree (os_family, status) WHERE ((os_family IS NOT NULL) AND ((status)::text = 'up'::text));


--
-- Name: idx_hosts_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_status ON public.hosts USING btree (status);


--
-- Name: idx_hosts_status_changed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_status_changed_at ON public.hosts USING btree (status_changed_at) WHERE (status_changed_at IS NOT NULL);


--
-- Name: idx_hosts_status_last_seen; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_status_last_seen ON public.hosts USING btree (status, last_seen) WHERE ((status)::text = 'up'::text);


--
-- Name: idx_hosts_tags; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosts_tags ON public.hosts USING gin (tags);


--
-- Name: idx_network_exclusions_cidr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_exclusions_cidr ON public.network_exclusions USING gist (excluded_cidr);


--
-- Name: idx_network_exclusions_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_exclusions_created_at ON public.network_exclusions USING btree (created_at);


--
-- Name: idx_network_exclusions_enabled; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_exclusions_enabled ON public.network_exclusions USING btree (enabled) WHERE (enabled = true);


--
-- Name: idx_network_exclusions_global_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_network_exclusions_global_unique ON public.network_exclusions USING btree (excluded_cidr) WHERE ((network_id IS NULL) AND (enabled = true));


--
-- Name: idx_network_exclusions_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_exclusions_network_id ON public.network_exclusions USING btree (network_id);


--
-- Name: idx_network_exclusions_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_network_exclusions_unique ON public.network_exclusions USING btree (network_id, excluded_cidr) WHERE (enabled = true);


--
-- Name: idx_networks_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_active ON public.networks USING btree (is_active) WHERE (is_active = true);


--
-- Name: idx_networks_cidr; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_cidr ON public.networks USING gist (cidr);


--
-- Name: idx_networks_discovery_method; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_discovery_method ON public.networks USING btree (discovery_method);


--
-- Name: idx_networks_last_discovery; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_last_discovery ON public.networks USING btree (last_discovery);


--
-- Name: idx_networks_last_scan; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_last_scan ON public.networks USING btree (last_scan);


--
-- Name: idx_networks_scan_enabled; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_networks_scan_enabled ON public.networks USING btree (scan_enabled) WHERE (scan_enabled = true);


--
-- Name: idx_port_banners_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_banners_host ON public.port_banners USING btree (host_id);


--
-- Name: idx_port_definitions_category; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_definitions_category ON public.port_definitions USING btree (category);


--
-- Name: idx_port_scans_host_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_host_id ON public.port_scans USING btree (host_id);


--
-- Name: idx_port_scans_host_port_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_host_port_state ON public.port_scans USING btree (host_id, port, state) WHERE ((state)::text = 'open'::text);


--
-- Name: idx_port_scans_job_host; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_job_host ON public.port_scans USING btree (job_id, host_id);


--
-- Name: idx_port_scans_job_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_job_id ON public.port_scans USING btree (job_id);


--
-- Name: idx_port_scans_latest_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_latest_state ON public.port_scans USING btree (host_id, port, COALESCE(protocol, 'tcp'::character varying), scanned_at DESC NULLS LAST, id DESC);


--
-- Name: idx_port_scans_port; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_port ON public.port_scans USING btree (port);


--
-- Name: idx_port_scans_scanned_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_scanned_at ON public.port_scans USING btree (scanned_at);


--
-- Name: idx_port_scans_service_detection; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_service_detection ON public.port_scans USING btree (service_name, service_version) WHERE (service_name IS NOT NULL);


--
-- Name: idx_port_scans_service_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_service_name ON public.port_scans USING btree (service_name) WHERE (service_name IS NOT NULL);


--
-- Name: idx_port_scans_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_port_scans_state ON public.port_scans USING btree (state) WHERE ((state)::text = 'open'::text);


--
-- Name: idx_roles_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_roles_active ON public.roles USING btree (is_active) WHERE (is_active = true);


--
-- Name: idx_roles_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_roles_name ON public.roles USING btree (name) WHERE (is_active = true);


--
-- Name: idx_roles_system; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_roles_system ON public.roles USING btree (is_system);


--
-- Name: idx_scan_jobs_profile_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_profile_id ON public.scan_jobs USING btree (profile_id);


--
-- Name: idx_scan_jobs_queued; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_queued ON public.scan_jobs USING btree (queued_at) WHERE (((status)::text = 'pending'::text) AND (queued_at IS NOT NULL));


--
-- Name: idx_scan_jobs_results_purged; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_results_purged ON public.scan_jobs USING btree (results_purged_at) WHERE (results_purged_at IS NOT NULL);


--
-- Name: idx_scan_jobs_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_source ON public.scan_jobs USING btree (source) WHERE (source IS NOT NULL);


--
-- Name: idx_scan_jobs_started_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_started_at ON public.scan_jobs USING btree (started_at);


--
-- Name: idx_scan_jobs_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_status ON public.scan_jobs USING btree (status);


--
-- Name: idx_scan_jobs_status_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_jobs_status_created ON public.scan_jobs USING btree (status, created_at);


--
-- Name: idx_scan_profiles_os_family; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_profiles_os_family ON public.scan_profiles USING gin (os_family);


--
-- Name: idx_scan_profiles_priority; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_profiles_priority ON public.scan_profiles USING btree (priority DESC);


--
-- Name: idx_scan_profiles_scan_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_profiles_scan_type ON public.scan_profiles USING btree (scan_type);


--
-- Name: idx_scan_profiles_udp_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scan_profiles_udp_type ON public.scan_profiles USING btree (scan_type) WHERE ((scan_type)::text = 'udp'::text);


--
-- Name: idx_scheduled_jobs_enabled; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_jobs_enabled ON public.scheduled_jobs USING btree (enabled) WHERE (enabled = true);


--
-- Name: idx_scheduled_jobs_failures; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_jobs_failures ON public.scheduled_jobs USING btree (consecutive_failures, enabled) WHERE ((consecutive_failures > 0) AND (enabled = true));


--
-- Name: idx_scheduled_jobs_next_run; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_jobs_next_run ON public.scheduled_jobs USING btree (next_run) WHERE (enabled = true);


--
-- Name: idx_scheduled_jobs_next_run_enabled; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_jobs_next_run_enabled ON public.scheduled_jobs USING btree (next_run, enabled) WHERE (enabled = true);


--
-- Name: idx_scheduled_jobs_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_jobs_type ON public.scheduled_jobs USING btree (type);


--
-- Name: idx_services_details; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_services_details ON public.services USING gin (details);


--
-- Name: idx_services_port_scan_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_services_port_scan_id ON public.services USING btree (port_scan_id);


--
-- Name: idx_services_service_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_services_service_type ON public.services USING btree (service_type);


--
-- Name: idx_ui_sessions_expires_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ui_sessions_expires_at ON public.ui_sessions USING btree (expires_at);


--
-- Name: idx_ui_sessions_oidc_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ui_sessions_oidc_subject ON public.ui_sessions USING btree (oidc_issuer, oidc_subject) WHERE (oidc_subject IS NOT NULL);


--
-- Name: webhook_delivery_log_endpoint_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX webhook_delivery_log_endpoint_id_idx ON public.webhook_delivery_log USING btree (endpoint_id);


--
-- Name: port_scans capture_address_ports; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER capture_address_ports AFTER INSERT OR UPDATE OF state, origin ON public.port_scans FOR EACH ROW EXECUTE FUNCTION public.capture_address_port();


--
-- Name: hosts host_status_change; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER host_status_change BEFORE UPDATE OF status ON public.hosts FOR EACH ROW WHEN (((old.status)::text IS DISTINCT FROM (new.status)::text)) EXECUTE FUNCTION public.track_host_status_change();


--
-- Name: hosts host_unobserved_seen; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER host_unobserved_seen BEFORE INSERT ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.set_host_unobserved_seen();


--
-- Name: hosts identity_host; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER identity_host AFTER UPDATE OF ip_address, ip_vacated ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.capture_host_identity();


--
-- Name: port_scans identity_port; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER identity_port AFTER INSERT OR UPDATE OF service_product, service_version, state, scanned_at ON public.port_scans FOR EACH ROW WHEN ((((new.state)::text = 'closed'::text) OR (((new.state)::text = 'open'::text) AND (new.service_product IS NOT NULL)))) EXECUTE FUNCTION public.capture_product_observation();


--
-- Name: networks prepare_network_deletion; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER prepare_network_deletion BEFORE DELETE ON public.networks FOR EACH ROW EXECUTE FUNCTION public.prepare_network_deletion();


--
-- Name: hosts track_address_periods; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER track_address_periods AFTER INSERT OR DELETE OR UPDATE OF ip_address, ip_vacated, mac_address ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.track_address_period();


--
-- Name: hosts track_scan_address_changes; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER track_scan_address_changes AFTER INSERT OR DELETE OR UPDATE OF ip_address, ip_vacated ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.record_scan_address_change();


--
-- Name: discovery_jobs trg_stamp_network_last_discovery; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_stamp_network_last_discovery AFTER UPDATE ON public.discovery_jobs FOR EACH ROW EXECUTE FUNCTION public.stamp_network_last_discovery();


--
-- Name: api_keys trigger_api_keys_updated_at; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_api_keys_updated_at BEFORE UPDATE ON public.api_keys FOR EACH ROW EXECUTE FUNCTION public.update_api_keys_updated_at();


--
-- Name: discovery_jobs trigger_discovery_jobs_updated_at; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_discovery_jobs_updated_at BEFORE UPDATE ON public.discovery_jobs FOR EACH ROW EXECUTE FUNCTION public.update_updated_at_column();


--
-- Name: network_exclusions trigger_network_exclusions_updated_at; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_network_exclusions_updated_at BEFORE UPDATE ON public.network_exclusions FOR EACH ROW EXECUTE FUNCTION public.update_network_exclusions_updated_at();


--
-- Name: networks trigger_networks_updated_at; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_networks_updated_at BEFORE UPDATE ON public.networks FOR EACH ROW EXECUTE FUNCTION public.update_networks_updated_at();


--
-- Name: hosts trigger_update_network_counts_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_update_network_counts_delete AFTER DELETE ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.update_network_host_counts();


--
-- Name: hosts trigger_update_network_counts_insert; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_update_network_counts_insert AFTER INSERT ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.update_network_host_counts();


--
-- Name: hosts trigger_update_network_counts_update; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trigger_update_network_counts_update AFTER UPDATE OF ip_address, status, ip_vacated ON public.hosts FOR EACH ROW EXECUTE FUNCTION public.update_network_host_counts();


--
-- Name: alert_rules alert_rules_group_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.alert_rules
    ADD CONSTRAINT alert_rules_group_id_fkey FOREIGN KEY (group_id) REFERENCES public.host_groups(id) ON DELETE CASCADE;


--
-- Name: alert_rules alert_rules_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.alert_rules
    ADD CONSTRAINT alert_rules_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: api_key_roles api_key_roles_api_key_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_key_roles
    ADD CONSTRAINT api_key_roles_api_key_id_fkey FOREIGN KEY (api_key_id) REFERENCES public.api_keys(id) ON DELETE CASCADE;


--
-- Name: api_key_roles api_key_roles_role_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_key_roles
    ADD CONSTRAINT api_key_roles_role_id_fkey FOREIGN KEY (role_id) REFERENCES public.roles(id) ON DELETE CASCADE;


--
-- Name: certificates certificates_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.certificates
    ADD CONSTRAINT certificates_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: discovery_jobs discovery_jobs_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.discovery_jobs
    ADD CONSTRAINT discovery_jobs_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.networks(id) ON DELETE SET NULL;


--
-- Name: dns_zone_records dns_zone_records_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_zone_records
    ADD CONSTRAINT dns_zone_records_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE SET NULL;


--
-- Name: dns_zone_records dns_zone_records_zone_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_zone_records
    ADD CONSTRAINT dns_zone_records_zone_id_fkey FOREIGN KEY (zone_id) REFERENCES public.dns_zones(id) ON DELETE CASCADE;


--
-- Name: dns_zones dns_zones_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dns_zones
    ADD CONSTRAINT dns_zones_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.networks(id) ON DELETE SET NULL;


--
-- Name: host_dismissed_duplicates host_dismissed_duplicates_host_high_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_dismissed_duplicates
    ADD CONSTRAINT host_dismissed_duplicates_host_high_fkey FOREIGN KEY (host_high) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_dismissed_duplicates host_dismissed_duplicates_host_low_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_dismissed_duplicates
    ADD CONSTRAINT host_dismissed_duplicates_host_low_fkey FOREIGN KEY (host_low) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_dns_records host_dns_records_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_dns_records
    ADD CONSTRAINT host_dns_records_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_group_members host_group_members_group_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_group_members
    ADD CONSTRAINT host_group_members_group_id_fkey FOREIGN KEY (group_id) REFERENCES public.host_groups(id) ON DELETE CASCADE;


--
-- Name: host_group_members host_group_members_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_group_members
    ADD CONSTRAINT host_group_members_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_history host_history_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_history
    ADD CONSTRAINT host_history_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_history host_history_job_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_history
    ADD CONSTRAINT host_history_job_id_fkey FOREIGN KEY (job_id) REFERENCES public.scan_jobs(id) ON DELETE CASCADE;


--
-- Name: host_ip_history host_ip_history_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_ip_history
    ADD CONSTRAINT host_ip_history_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_known_macs host_known_macs_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_known_macs
    ADD CONSTRAINT host_known_macs_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_mac_conflicts host_mac_conflicts_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_mac_conflicts
    ADD CONSTRAINT host_mac_conflicts_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_scan_timings host_scan_timings_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_scan_timings
    ADD CONSTRAINT host_scan_timings_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_scan_timings host_scan_timings_job_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_scan_timings
    ADD CONSTRAINT host_scan_timings_job_id_fkey FOREIGN KEY (job_id) REFERENCES public.scan_jobs(id) ON DELETE CASCADE;


--
-- Name: host_snmp_data host_snmp_data_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_snmp_data
    ADD CONSTRAINT host_snmp_data_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_status_events host_status_events_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_status_events
    ADD CONSTRAINT host_status_events_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: host_timeout_events host_timeout_events_discovery_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_timeout_events
    ADD CONSTRAINT host_timeout_events_discovery_run_id_fkey FOREIGN KEY (discovery_run_id) REFERENCES public.discovery_jobs(id) ON DELETE SET NULL;


--
-- Name: host_timeout_events host_timeout_events_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.host_timeout_events
    ADD CONSTRAINT host_timeout_events_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: identity_decision_supersedes identity_decision_supersedes_decision_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decision_supersedes
    ADD CONSTRAINT identity_decision_supersedes_decision_id_fkey FOREIGN KEY (decision_id) REFERENCES public.identity_decisions(id) ON DELETE CASCADE;


--
-- Name: identity_decision_supersedes identity_decision_supersedes_superseded_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decision_supersedes
    ADD CONSTRAINT identity_decision_supersedes_superseded_id_fkey FOREIGN KEY (superseded_id) REFERENCES public.identity_decisions(id) ON DELETE CASCADE;


--
-- Name: identity_decisions identity_decisions_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_decisions
    ADD CONSTRAINT identity_decisions_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: identity_findings identity_findings_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_findings
    ADD CONSTRAINT identity_findings_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: identity_live_decisions identity_live_decisions_host_id_decision_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_live_decisions
    ADD CONSTRAINT identity_live_decisions_host_id_decision_id_fkey FOREIGN KEY (host_id, decision_id) REFERENCES public.identity_decisions(host_id, id) ON UPDATE CASCADE ON DELETE CASCADE;


--
-- Name: identity_observations identity_observations_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.identity_observations
    ADD CONSTRAINT identity_observations_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: network_exclusions network_exclusions_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_exclusions
    ADD CONSTRAINT network_exclusions_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.networks(id) ON DELETE CASCADE;


--
-- Name: port_banners port_banners_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_banners
    ADD CONSTRAINT port_banners_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: port_scans port_scans_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_scans
    ADD CONSTRAINT port_scans_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: port_scans port_scans_job_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.port_scans
    ADD CONSTRAINT port_scans_job_id_fkey FOREIGN KEY (job_id) REFERENCES public.scan_jobs(id) ON DELETE CASCADE;


--
-- Name: retained_host_history retained_host_history_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retained_host_history
    ADD CONSTRAINT retained_host_history_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: retained_port_states retained_port_states_host_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retained_port_states
    ADD CONSTRAINT retained_port_states_host_id_fkey FOREIGN KEY (host_id) REFERENCES public.hosts(id) ON DELETE CASCADE;


--
-- Name: scan_jobs scan_jobs_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scan_jobs
    ADD CONSTRAINT scan_jobs_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.networks(id) ON DELETE SET NULL;


--
-- Name: scan_jobs scan_jobs_profile_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scan_jobs
    ADD CONSTRAINT scan_jobs_profile_id_fkey FOREIGN KEY (profile_id) REFERENCES public.scan_profiles(id) ON DELETE SET NULL;


--
-- Name: services services_port_scan_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.services
    ADD CONSTRAINT services_port_scan_id_fkey FOREIGN KEY (port_scan_id) REFERENCES public.port_scans(id) ON DELETE CASCADE;


--
-- Name: snmp_credentials snmp_credentials_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snmp_credentials
    ADD CONSTRAINT snmp_credentials_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.networks(id) ON DELETE CASCADE;


--
-- Name: ui_sessions ui_sessions_api_key_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ui_sessions
    ADD CONSTRAINT ui_sessions_api_key_id_fkey FOREIGN KEY (api_key_id) REFERENCES public.api_keys(id) ON DELETE CASCADE;


--
-- Name: webhook_delivery_log webhook_delivery_log_endpoint_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhook_delivery_log
    ADD CONSTRAINT webhook_delivery_log_endpoint_id_fkey FOREIGN KEY (endpoint_id) REFERENCES public.webhook_endpoints(id) ON DELETE CASCADE;

INSERT INTO public.roles (name, description, permissions, is_active, is_system, created_by) VALUES
('admin', 'Full administrative access to all resources', '{"*": ["*"]}', 'true', 'true', NULL),
('operator', 'Operational access for scans and discovery', '{"hosts": ["read"], "scans": ["*"], "networks": ["read"], "discovery": ["*"]}', 'true', 'true', NULL),
('readonly', 'Read-only access to all resources', '{"*": ["read"]}', 'true', 'true', NULL);

INSERT INTO public.scan_profiles (id, name, description, os_family, os_pattern, ports, scan_type, timing, scripts, options, priority, built_in) VALUES
('device-identification', 'Device identification', 'Probes the ports the device type classifier has rules for (media, smart home, cameras, printers, network gear) with service detection and page titles. Used by smart scan for hosts whose device type is unknown or uncertain.', '{}', '{}', 'T:22,23,25,53,80,88,135,139,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3074,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9100,9295,21064,27017,32400,34567,37777,49152,51826,62078,U:53,67,161,500,631,1194,1900,3074,4500,5060,5683,10001', 'syn', 'polite', '{http-title}', '{"os_detection": false, "service_detection": true}', '0', 'true'),
('generic', 'Generic', 'Default scan for unknown OS', '{}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9295,21064,27017,32400,34567,37777,49152,51826,62078,U:53,123,161,500,1900,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '10', 'true'),
('linux-server', 'Linux Server', 'Comprehensive scan for Linux servers', '{linux}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,465,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9200,9295,9300,10250,21064,27017,32400,34567,37777,49152,51826,62078,U:53,111,123,161,162,500,514,1900,2049,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '90', 'true'),
('linux-workstation', 'Linux Workstation', 'Scan for Linux workstations', '{linux}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9295,21064,27017,32400,34567,37777,49152,51826,62078,U:53,123,161,500,631,1900,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '80', 'true'),
('macos', 'macOS', 'Scan for macOS systems', '{macos}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3283,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9295,21064,27017,32400,34567,37777,49152,51826,62078,U:53,123,161,500,631,1900,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '85', 'true'),
('template-database-server', 'Database Server', 'Port scan for database hosts. Covers MSSQL, Oracle, MySQL, PostgreSQL, Redis, MongoDB, Elasticsearch.', NULL, NULL, '1433,1521,3306,5432,6379,9200,27017', 'connect', 'normal', NULL, NULL, '0', 'true'),
('template-full-tcp', 'Full TCP', 'Scans all 65535 TCP ports. Use for thorough host investigation where complete port coverage is needed. Requires root/CAP_NET_RAW. Slower than targeted profiles — prefer a targeted profile for routine scans.', NULL, NULL, '1-65535', 'syn', 'normal', NULL, NULL, '0', 'true'),
('template-iot-embedded', 'IoT / Embedded', 'Port scan for IoT devices, embedded systems, and industrial equipment. Covers Telnet, Modbus, MQTT.', NULL, NULL, '22,23,80,443,502,1883,8883', 'connect', 'polite', NULL, NULL, '0', 'true'),
('template-linux-standard', 'Linux Standard', 'Standard port scan for Linux/Unix hosts. Covers common services: SSH, web, NFS, databases.', NULL, NULL, '22,80,443,111,2049,3306,5432,8080,8443', 'connect', 'normal', NULL, NULL, '0', 'true'),
('template-network-device', 'Network Device', 'Port scan tuned for switches, routers, and managed appliances. Includes SNMP and Netconf.', NULL, NULL, '22,23,80,161,443,830', 'connect', 'polite', NULL, NULL, '0', 'true'),
('template-web-server', 'Web Server', 'Port scan for web-facing hosts. Covers HTTP, HTTPS, and common alternative ports.', NULL, NULL, '80,443,3000,8080,8443,8888', 'connect', 'normal', NULL, NULL, '0', 'true'),
('template-windows-standard', 'Windows Standard', 'Standard port scan for Windows hosts. Covers SMB, RDP, WinRM, web.', NULL, NULL, '80,135,139,443,445,3389,5985,5986', 'connect', 'normal', NULL, NULL, '0', 'true'),
('windows-server', 'Windows Server', 'Comprehensive scan for Windows servers', '{windows}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,464,465,502,515,548,554,587,593,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3268,3269,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,5986,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9295,21064,27017,32400,34567,37777,49152,49153-49157,51826,62078,U:53,88,123,137,138,161,162,389,445,500,1900,4500,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '90', 'true'),
('windows-workstation', 'Windows Workstation', 'Scan for Windows workstations', '{windows}', '{}', 'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3000,3074,3128,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,9100,9295,21064,27017,32400,34567,37777,49152,49153-49155,51826,62078,U:53,123,137,138,161,500,1900,5353,10001', 'syn', 'normal', '{}', '{"os_detection": false}', '80', 'true');

INSERT INTO public.settings (key, value, description, type) VALUES
('discovery.auto_enrich_new_hosts', 'true', 'Run lightweight DNS and mDNS enrichment immediately when discovery finds new hosts', 'bool'),
('discovery.auto_scan_max_hosts', '25', 'Maximum newly discovered hosts queued for Smart Scan per discovery run (0 = default 25)', 'int'),
('discovery.auto_scan_new_hosts', 'false', 'Automatically queue Smart Scan onboarding for newly discovered hosts', 'bool'),
('identity.rank_order', '["cert", "mdns", "snmp", "dns_zone", "ptr"]', 'Ordered list of automatic name sources for display_name resolution', 'string[]'),
('retention.auto_purge_days', '0', 'Auto-purge scan data older than N days (0=disabled)', 'int'),
('retention.max_scan_history', '0', 'Max scan history per host (0=unlimited)', 'int'),
('smartscan.auto_full_tcp', 'false', 'Automatically queue a Full TCP (1-65535) scan for fast, non-filtered hosts after initial scanning', 'bool'),
('smartscan.full_tcp_cooldown_days', '30', 'Minimum days between automatic Full TCP scans for the same host (0 = default 30)', 'int'),
('smartscan.full_tcp_max_ms_per_port', '20', 'Maximum latest ms/port allowed for automatic Full TCP eligibility (0 = default 20)', 'int'),
('smartscan.full_tcp_min_sample_ports', '20', 'Minimum ports scanned in the latest timing sample before Full TCP eligibility (0 = default 20)', 'int'),
('smartscan.identity_enrichment.ports', '"22,80,443"', 'Base port list for the identity_enrichment SmartScan stage', 'string'),
('smartscan.os_detection.ports', '"22,80,135,443,445,3389"', 'Base port list for the os_detection SmartScan stage', 'string'),
('smartscan.refresh.ports', '"1-1024"', 'Base port list for the refresh SmartScan stage', 'string'),
('smartscan.top_ports_limit', '256', 'Maximum merged port count across all sources (0 = use default 256)', 'int');

INSERT INTO public.port_definitions (port, protocol, service, description, category, os_families, is_standard) VALUES
('1', 'tcp', 'tcpmux', 'TCP Port Service Multiplexer', 'other', '{}', 'true'),
('1', 'udp', 'tcpmux', 'TCP Port Service Multiplexer', 'other', '{}', 'true'),
('1000', 'tcp', 'cadlock2', 'cadlock2', 'other', '{}', 'true'),
('1000', 'udp', 'cadlock2', 'cadlock2', 'other', '{}', 'true'),
('10000', 'tcp', 'webmin', 'Webmin administration panel', 'remote', '{linux}', 'false'),
('10000', 'udp', 'webmin-udp', 'Webmin (UDP broadcast)', 'web', '{}', 'false'),
('10001', 'udp', 'ubiquiti-discovery', 'Ubiquiti device discovery', 'network', '{}', 'false'),
('1001', 'tcp', 'webpush', 'HTTP Web Push', 'web', '{}', 'true'),
('10010', 'tcp', 'containerd-stream', 'containerd CRI streaming', 'container', '{}', 'false'),
('10011', 'tcp', 'teamspeak-query', 'TeamSpeak 3 ServerQuery', 'voip', '{}', 'false'),
('10024', 'tcp', 'amavis', 'Amavis content filter', 'email', '{}', 'false'),
('10025', 'tcp', 'postfix-reinject', 'Postfix re-injection', 'email', '{}', 'false'),
('10050', 'tcp', 'zabbix-agent', 'Zabbix agent', 'monitoring', '{}', 'true'),
('10051', 'tcp', 'zabbix-trapper', 'Zabbix server trapper', 'monitoring', '{}', 'true'),
('101', 'tcp', 'hostname', 'NIC Host Name Server', 'other', '{}', 'true'),
('101', 'udp', 'hostname', 'NIC Host Name Server', 'other', '{}', 'true'),
('1010', 'tcp', 'surf', 'surf', 'other', '{}', 'true'),
('1010', 'udp', 'surf', 'surf', 'other', '{}', 'true'),
('10123', 'tcp', 'sccm-notify', 'SCCM client notification', 'windows', '{windows}', 'false'),
('10161', 'udp', 'snmp-tls', 'SNMP over DTLS', 'network', '{}', 'true'),
('10162', 'udp', 'snmptrap-tls', 'SNMP traps over DTLS', 'network', '{}', 'true'),
('102', 'tcp', 's7comm', 'Siemens S7 / ISO-TSAP', 'iot', '{}', 'true'),
('102', 'udp', 'iso-tsap', 'ISO-TSAP Class 0', 'other', '{}', 'true'),
('1021', 'tcp', 'exp1', 'RFC3692-style Experiment 1', 'other', '{}', 'true'),
('1021', 'udp', 'exp1', 'RFC3692-style Experiment 1', 'other', '{}', 'true'),
('1022', 'tcp', 'exp2', 'RFC3692-style Experiment 2', 'other', '{}', 'true'),
('1022', 'udp', 'exp2', 'RFC3692-style Experiment 2', 'other', '{}', 'true'),
('10243', 'tcp', 'wmp-sharing', 'Windows Media Player network sharing', 'media', '{windows}', 'false'),
('10249', 'tcp', 'kube-proxy-metrics', 'Kubernetes kube-proxy metrics', 'container', '{}', 'false'),
('10250', 'tcp', 'kubelet', 'Kubernetes Kubelet API', 'container', '{linux}', 'false'),
('10255', 'tcp', 'kubelet-readonly', 'Kubernetes kubelet read-only API (deprecated)', 'container', '{}', 'false'),
('10256', 'tcp', 'kube-proxy-health', 'Kubernetes kube-proxy health', 'container', '{}', 'false'),
('10257', 'tcp', 'kube-controller-manager', 'Kubernetes controller manager (HTTPS)', 'container', '{}', 'false'),
('10259', 'tcp', 'kube-scheduler', 'Kubernetes scheduler (HTTPS)', 'container', '{}', 'false'),
('103', 'tcp', 'gppitnp', 'Genesis Point-to-Point Trans Net', 'other', '{}', 'true'),
('103', 'udp', 'gppitnp', 'Genesis Point-to-Point Trans Net', 'other', '{}', 'true'),
('104', 'tcp', 'dicom', 'DICOM medical imaging', 'network', '{}', 'true'),
('104', 'udp', 'acr-nema', 'ACR-NEMA Digital Imag. & Comm. 300', 'other', '{}', 'true'),
('10443', 'tcp', 'fortinet-ssl-vpn', 'FortiGate SSL VPN / admin', 'security', '{}', 'false'),
('105', 'tcp', 'cso', 'CCSO name server protocol', 'other', '{}', 'true'),
('105', 'udp', 'cso', 'CCSO name server protocol', 'other', '{}', 'true'),
('106', 'tcp', '3com-tsmux', '3COM-TSMUX', 'other', '{}', 'true'),
('106', 'udp', '3com-tsmux', '3COM-TSMUX', 'other', '{}', 'true'),
('107', 'tcp', 'rtelnet', 'Remote Telnet Service', 'remote', '{}', 'true'),
('107', 'udp', 'rtelnet', 'Remote Telnet Service', 'remote', '{}', 'true'),
('108', 'tcp', 'snagas', 'SNA Gateway Access Server', 'other', '{}', 'true'),
('108', 'udp', 'snagas', 'SNA Gateway Access Server', 'other', '{}', 'true'),
('1080', 'tcp', 'socks', 'SOCKS proxy', 'proxy', '{}', 'true'),
('1080', 'udp', 'socks-udp', 'SOCKS (UDP associate)', 'proxy', '{}', 'false'),
('109', 'tcp', 'pop2', 'Post Office Protocol - Version 2', 'email', '{}', 'true'),
('109', 'udp', 'pop2', 'Post Office Protocol - Version 2', 'email', '{}', 'true'),
('10902', 'tcp', 'thanos-sidecar', 'Thanos sidecar gRPC', 'monitoring', '{linux}', 'false'),
('11', 'tcp', 'systat', 'Active Users', 'monitoring', '{}', 'true'),
('11', 'udp', 'systat', 'Active Users', 'monitoring', '{}', 'true'),
('110', 'tcp', 'pop3', 'Post Office Protocol v3', 'email', '{}', 'true'),
('110', 'udp', 'pop3', 'Post Office Protocol - Version 3', 'email', '{}', 'true'),
('111', 'tcp', 'rpcbind', 'ONC RPC portmapper', 'linux', '{linux}', 'true'),
('111', 'udp', 'sunrpc', 'ONC RPC portmapper', 'storage', '{}', 'true'),
('1119', 'tcp', 'battlenet-2', 'Blizzard Battle.net', 'gaming', '{}', 'false'),
('112', 'tcp', 'mcidas', 'McIDAS Data Transmission Protocol', 'other', '{}', 'true'),
('112', 'udp', 'mcidas', 'McIDAS Data Transmission Protocol', 'other', '{}', 'true'),
('11210', 'tcp', 'couchbase-data', 'Couchbase data service', 'database', '{}', 'false'),
('11211', 'tcp', 'memcached', 'Memcached in-memory cache', 'database', '{linux}', 'true'),
('11211', 'udp', 'memcached', 'Memcached (UDP — amplification risk)', 'database', '{}', 'false'),
('113', 'tcp', 'ident', 'ident', 'security', '{}', 'true'),
('113', 'udp', 'auth', 'Authentication Service', 'security', '{}', 'true'),
('11332', 'tcp', 'rspamd-proxy', 'Rspamd proxy', 'email', '{}', 'false'),
('11334', 'tcp', 'rspamd', 'Rspamd web UI', 'email', '{}', 'false'),
('11434', 'tcp', 'ollama', 'Ollama LLM inference server', 'web', '{linux,macos}', 'false'),
('115', 'tcp', 'sftp-legacy', 'Simple File Transfer Protocol (legacy)', 'transfer', '{}', 'true'),
('115', 'udp', 'sftp', 'Simple File Transfer Protocol', 'transfer', '{}', 'true'),
('116', 'tcp', 'ansanotify', 'ANSA REX Notify', 'other', '{}', 'true'),
('116', 'udp', 'ansanotify', 'ANSA REX Notify', 'other', '{}', 'true'),
('117', 'tcp', 'uucp-path', 'UUCP Path Service', 'email', '{}', 'true'),
('117', 'udp', 'uucp-path', 'UUCP Path Service', 'email', '{}', 'true'),
('118', 'tcp', 'sqlserv', 'SQL Services', 'database', '{}', 'true'),
('118', 'udp', 'sqlserv', 'SQL Services', 'database', '{}', 'true'),
('119', 'tcp', 'nntp', 'Network News Transfer Protocol', 'network', '{}', 'true'),
('119', 'udp', 'nntp', 'Network News Transfer Protocol', 'messaging', '{}', 'true'),
('1194', 'tcp', 'openvpn', 'OpenVPN', 'security', '{}', 'true'),
('1194', 'udp', 'openvpn', 'OpenVPN', 'security', '{}', 'true'),
('120', 'tcp', 'cfdptkt', 'CFDPTKT', 'other', '{}', 'true'),
('120', 'udp', 'cfdptkt', 'CFDPTKT', 'other', '{}', 'true'),
('121', 'tcp', 'erpc', 'Encore Expedited Remote Pro.Call', 'other', '{}', 'true'),
('121', 'udp', 'erpc', 'Encore Expedited Remote Pro.Call', 'other', '{}', 'true'),
('122', 'tcp', 'smakynet', 'SMAKYNET', 'other', '{}', 'true'),
('122', 'udp', 'smakynet', 'SMAKYNET', 'other', '{}', 'true'),
('12201', 'tcp', 'gelf-tcp', 'Graylog GELF over TCP', 'monitoring', '{}', 'false'),
('12201', 'udp', 'gelf', 'Graylog GELF', 'monitoring', '{}', 'false'),
('123', 'tcp', 'ntp', 'Network Time Protocol', 'network', '{}', 'true'),
('123', 'udp', 'ntp', 'Network Time Protocol', 'network', '{}', 'true'),
('1234', 'tcp', 'lm-studio', 'LM Studio local server', 'devops', '{}', 'false'),
('12345', 'tcp', 'grafana-alloy', 'Grafana Alloy / Agent UI', 'monitoring', '{}', 'false'),
('124', 'tcp', 'ansatrader', 'ANSA REX Trader', 'other', '{}', 'true'),
('124', 'udp', 'ansatrader', 'ANSA REX Trader', 'other', '{}', 'true'),
('125', 'tcp', 'locus-map', 'Locus PC-Interface Net Map Ser', 'other', '{}', 'true'),
('125', 'udp', 'locus-map', 'Locus PC-Interface Net Map Ser', 'other', '{}', 'true'),
('126', 'tcp', 'nxedit', 'NXEdit', 'other', '{}', 'true'),
('126', 'udp', 'nxedit', 'NXEdit', 'other', '{}', 'true'),
('127', 'tcp', 'locus-con', 'Locus PC-Interface Conn Server', 'other', '{}', 'true'),
('127', 'udp', 'locus-con', 'Locus PC-Interface Conn Server', 'other', '{}', 'true'),
('128', 'tcp', 'gss-xlicen', 'GSS X License Verification', 'other', '{}', 'true'),
('128', 'udp', 'gss-xlicen', 'GSS X License Verification', 'other', '{}', 'true'),
('129', 'tcp', 'pwdgen', 'Password Generator Protocol', 'other', '{}', 'true'),
('129', 'udp', 'pwdgen', 'Password Generator Protocol', 'other', '{}', 'true'),
('13', 'tcp', 'daytime', 'Daytime', 'monitoring', '{}', 'true'),
('13', 'udp', 'daytime', 'Daytime', 'monitoring', '{}', 'true'),
('130', 'tcp', 'cisco-fna', 'cisco FNATIVE', 'other', '{}', 'true'),
('130', 'udp', 'cisco-fna', 'cisco FNATIVE', 'other', '{}', 'true'),
('131', 'tcp', 'cisco-tna', 'cisco TNATIVE', 'other', '{}', 'true'),
('131', 'udp', 'cisco-tna', 'cisco TNATIVE', 'other', '{}', 'true'),
('13133', 'tcp', 'otel-health', 'OpenTelemetry collector health check', 'monitoring', '{}', 'false'),
('132', 'tcp', 'cisco-sys', 'cisco SYSMAINT', 'other', '{}', 'true'),
('132', 'udp', 'cisco-sys', 'cisco SYSMAINT', 'other', '{}', 'true'),
('133', 'tcp', 'statsrv', 'Statistics Service', 'other', '{}', 'true'),
('133', 'udp', 'statsrv', 'Statistics Service', 'other', '{}', 'true'),
('134', 'tcp', 'ingres-net', 'INGRES-NET Service', 'database', '{}', 'true'),
('134', 'udp', 'ingres-net', 'INGRES-NET Service', 'database', '{}', 'true'),
('135', 'tcp', 'msrpc', 'Microsoft RPC Endpoint Mapper', 'windows', '{windows}', 'true'),
('135', 'udp', 'msrpc', 'Microsoft RPC (UDP)', 'windows', '{windows}', 'true'),
('136', 'tcp', 'profile', 'PROFILE Naming System', 'other', '{}', 'true'),
('136', 'udp', 'profile', 'PROFILE Naming System', 'other', '{}', 'true'),
('137', 'tcp', 'netbios-ns', 'NetBIOS Name Service', 'windows', '{windows}', 'true'),
('137', 'udp', 'netbios-ns', 'NetBIOS Name Service', 'windows', '{windows}', 'true'),
('138', 'tcp', 'netbios-dgm', 'NetBIOS Datagram Service', 'windows', '{windows}', 'true'),
('138', 'udp', 'netbios-dgm', 'NetBIOS Datagram Service', 'windows', '{windows}', 'true'),
('139', 'tcp', 'netbios-ssn', 'NetBIOS Session Service', 'windows', '{windows}', 'true'),
('139', 'udp', 'netbios-ssn', 'NETBIOS Session Service', 'windows', '{}', 'true'),
('140', 'tcp', 'emfis-data', 'EMFIS Data Service', 'other', '{}', 'true'),
('140', 'udp', 'emfis-data', 'EMFIS Data Service', 'other', '{}', 'true'),
('1400', 'tcp', 'sonos', 'Sonos speaker control (UPnP)', 'smart-home', '{}', 'false'),
('141', 'tcp', 'emfis-cntl', 'EMFIS Control Service', 'other', '{}', 'true'),
('141', 'udp', 'emfis-cntl', 'EMFIS Control Service', 'other', '{}', 'true'),
('142', 'tcp', 'bl-idm', 'Britton-Lee IDM', 'other', '{}', 'true'),
('142', 'udp', 'bl-idm', 'Britton-Lee IDM', 'other', '{}', 'true'),
('14250', 'tcp', 'jaeger-grpc', 'Jaeger collector gRPC', 'monitoring', '{}', 'false'),
('14268', 'tcp', 'jaeger-http', 'Jaeger HTTP collector', 'monitoring', '{linux}', 'false'),
('143', 'tcp', 'imap', 'Internet Message Access Protocol', 'email', '{}', 'true'),
('1433', 'tcp', 'mssql', 'Microsoft SQL Server', 'database', '{windows}', 'true'),
('1434', 'tcp', 'mssql-mon', 'Microsoft SQL Server Monitor (UDP discovery)', 'database', '{windows}', 'false'),
('1434', 'udp', 'ms-sql-m', 'SQL Server Browser', 'database', '{windows}', 'true'),
('144', 'tcp', 'uma', 'Universal Management Architecture', 'other', '{}', 'true'),
('144', 'udp', 'uma', 'Universal Management Architecture', 'other', '{}', 'true'),
('1443', 'tcp', 'sonos-https', 'Sonos speaker control over TLS', 'smart-home', '{}', 'false'),
('145', 'tcp', 'uaac', 'UAAC Protocol', 'other', '{}', 'true'),
('145', 'udp', 'uaac', 'UAAC Protocol', 'other', '{}', 'true'),
('146', 'tcp', 'iso-tp0', 'ISO-IP0', 'other', '{}', 'true'),
('146', 'udp', 'iso-tp0', 'ISO-IP0', 'other', '{}', 'true'),
('147', 'tcp', 'iso-ip', 'ISO-IP', 'other', '{}', 'true'),
('147', 'udp', 'iso-ip', 'ISO-IP', 'other', '{}', 'true'),
('148', 'tcp', 'jargon', 'Jargon', 'other', '{}', 'true'),
('148', 'udp', 'jargon', 'Jargon', 'other', '{}', 'true'),
('149', 'tcp', 'aed-512', 'AED 512 Emulation Service', 'other', '{}', 'true'),
('149', 'udp', 'aed-512', 'AED 512 Emulation Service', 'other', '{}', 'true'),
('150', 'tcp', 'sql-net', 'SQL-NET', 'database', '{}', 'true'),
('150', 'udp', 'sql-net', 'SQL-NET', 'database', '{}', 'true'),
('15012', 'tcp', 'istio-pilot', 'Istio pilot discovery gRPC', 'network', '{linux}', 'false'),
('15021', 'tcp', 'istio-health', 'Istio health check endpoint', 'network', '{linux}', 'false'),
('151', 'tcp', 'hems', 'HEMS', 'other', '{}', 'true'),
('151', 'udp', 'hems', 'HEMS', 'other', '{}', 'true'),
('1514', 'tcp', 'wazuh-agent', 'Wazuh / OSSEC agent', 'security', '{}', 'false'),
('1515', 'tcp', 'wazuh-enrollment', 'Wazuh agent enrollment', 'security', '{}', 'false'),
('152', 'tcp', 'bftp', 'Background File Transfer Program', 'transfer', '{}', 'true'),
('152', 'udp', 'bftp', 'Background File Transfer Program', 'transfer', '{}', 'true'),
('1521', 'tcp', 'oracle', 'Oracle Database listener', 'database', '{}', 'true'),
('1522', 'tcp', 'oracle-alt', 'Oracle listener (alternate)', 'database', '{}', 'false'),
('153', 'tcp', 'sgmp', 'SGMP', 'monitoring', '{}', 'true'),
('153', 'udp', 'sgmp', 'SGMP', 'monitoring', '{}', 'true'),
('154', 'tcp', 'netsc-prod', 'NETSC', 'other', '{}', 'true'),
('154', 'udp', 'netsc-prod', 'NETSC', 'other', '{}', 'true'),
('155', 'tcp', 'netsc-dev', 'NETSC', 'other', '{}', 'true'),
('155', 'udp', 'netsc-dev', 'NETSC', 'other', '{}', 'true'),
('156', 'tcp', 'sqlsrv', 'SQL Service', 'database', '{}', 'true'),
('156', 'udp', 'sqlsrv', 'SQL Service', 'database', '{}', 'true'),
('15672', 'tcp', 'rabbitmq-mgmt', 'RabbitMQ management console', 'messaging', '{linux}', 'false'),
('157', 'tcp', 'knet-cmp', 'KNET/VM Command/Message Protocol', 'other', '{}', 'true'),
('157', 'udp', 'knet-cmp', 'KNET/VM Command/Message Protocol', 'other', '{}', 'true'),
('158', 'tcp', 'pcmail-srv', 'PCMail Server', 'other', '{}', 'true'),
('158', 'udp', 'pcmail-srv', 'PCMail Server', 'other', '{}', 'true'),
('1583', 'tcp', 'pervasive-btrieve', 'Pervasive / Btrieve', 'database', '{}', 'false'),
('159', 'tcp', 'nss-routing', 'NSS-Routing', 'other', '{}', 'true'),
('159', 'udp', 'nss-routing', 'NSS-Routing', 'other', '{}', 'true'),
('160', 'tcp', 'sgmp-traps', 'SGMP-TRAPS', 'monitoring', '{}', 'true'),
('160', 'udp', 'sgmp-traps', 'SGMP-TRAPS', 'monitoring', '{}', 'true'),
('161', 'tcp', 'snmp', 'Simple Network Management Protocol', 'network', '{network,linux}', 'true'),
('161', 'udp', 'snmp', 'Simple Network Management Protocol', 'network', '{network,linux}', 'true'),
('162', 'tcp', 'snmp-trap', 'SNMP trap receiver', 'network', '{network,linux}', 'true'),
('162', 'udp', 'snmp-trap', 'SNMP trap receiver', 'network', '{network,linux}', 'true'),
('16261', 'udp', 'zomboid', 'Project Zomboid server', 'gaming', '{}', 'false'),
('163', 'tcp', 'cmip-man', 'CMIP/TCP Manager', 'monitoring', '{}', 'true'),
('163', 'udp', 'cmip-man', 'CMIP/TCP Manager', 'monitoring', '{}', 'true'),
('16379', 'tcp', 'redis-cluster-bus', 'Redis cluster bus', 'database', '{}', 'false'),
('164', 'tcp', 'cmip-agent', 'CMIP/TCP Agent', 'monitoring', '{}', 'true'),
('164', 'udp', 'cmip-agent', 'CMIP/TCP Agent', 'monitoring', '{}', 'true'),
('16443', 'tcp', 'microk8s-api', 'MicroK8s API server', 'container', '{}', 'false'),
('1645', 'udp', 'radius-legacy', 'RADIUS authentication (legacy port)', 'security', '{}', 'false'),
('1646', 'udp', 'radius-acct-legacy', 'RADIUS accounting (legacy port)', 'security', '{}', 'false'),
('165', 'tcp', 'xns-courier', 'Xerox', 'other', '{}', 'true'),
('165', 'udp', 'xns-courier', 'Xerox', 'other', '{}', 'true'),
('16509', 'tcp', 'libvirt', 'libvirt (TCP)', 'virtualization', '{}', 'false'),
('16514', 'tcp', 'libvirt-tls', 'libvirt over TLS', 'virtualization', '{}', 'false'),
('166', 'tcp', 's-net', 'Sirius Systems', 'other', '{}', 'true'),
('166', 'udp', 's-net', 'Sirius Systems', 'other', '{}', 'true'),
('16686', 'tcp', 'jaeger-ui', 'Jaeger UI', 'monitoring', '{linux}', 'false'),
('167', 'tcp', 'namp', 'NAMP', 'other', '{}', 'true'),
('167', 'udp', 'namp', 'NAMP', 'other', '{}', 'true'),
('168', 'tcp', 'rsvd', 'RSVD', 'other', '{}', 'true'),
('168', 'udp', 'rsvd', 'RSVD', 'other', '{}', 'true'),
('1688', 'tcp', 'kms', 'Windows Key Management Service', 'windows', '{windows}', 'false'),
('169', 'tcp', 'send', 'SEND', 'other', '{}', 'true'),
('169', 'udp', 'send', 'SEND', 'other', '{}', 'true'),
('16992', 'tcp', 'amt-soap-http', 'Intel AMT SOAP over HTTP', 'remote', '{}', 'true'),
('16993', 'tcp', 'amt-soap-https', 'Intel AMT SOAP over HTTPS', 'remote', '{}', 'true'),
('16994', 'tcp', 'amt-redir-tcp', 'Intel AMT redirection', 'remote', '{}', 'true'),
('16995', 'tcp', 'amt-redir-tls', 'Intel AMT redirection over TLS', 'remote', '{}', 'true'),
('17', 'tcp', 'qotd', 'Quote of the Day', 'other', '{}', 'true'),
('17', 'udp', 'qotd', 'Quote of the Day', 'other', '{}', 'true'),
('170', 'tcp', 'print-srv', 'Network PostScript', 'printing', '{}', 'true'),
('170', 'udp', 'print-srv', 'Network PostScript', 'printing', '{}', 'true'),
('1701', 'tcp', 'l2tp', 'Layer 2 Tunneling Protocol', 'security', '{}', 'true'),
('1701', 'udp', 'l2tp', 'Layer 2 Tunneling Protocol', 'remote', '{}', 'true'),
('171', 'tcp', 'multiplex', 'Network Innovations Multiplex', 'other', '{}', 'true'),
('171', 'udp', 'multiplex', 'Network Innovations Multiplex', 'other', '{}', 'true'),
('1719', 'udp', 'h323-ras', 'H.323 gatekeeper RAS', 'voip', '{}', 'true'),
('172', 'tcp', 'cl-1', 'Network Innovations CL/1 IANA assigned this well-formed service name as a replacement for "cl/1".', 'other', '{}', 'true'),
('172', 'udp', 'cl-1', 'Network Innovations CL/1 IANA assigned this well-formed service name as a replacement for "cl/1".', 'other', '{}', 'true'),
('1720', 'tcp', 'h323', 'H.323 call signalling', 'voip', '{}', 'true'),
('1723', 'tcp', 'pptp', 'Point-to-Point Tunneling Protocol', 'security', '{}', 'true'),
('173', 'tcp', 'xyplex-mux', 'Xyplex', 'other', '{}', 'true'),
('173', 'udp', 'xyplex-mux', 'Xyplex', 'other', '{}', 'true'),
('174', 'tcp', 'mailq', 'MAILQ', 'email', '{}', 'true'),
('174', 'udp', 'mailq', 'MAILQ', 'email', '{}', 'true'),
('175', 'tcp', 'vmnet', 'VMNET', 'other', '{}', 'true'),
('175', 'udp', 'vmnet', 'VMNET', 'other', '{}', 'true'),
('176', 'tcp', 'genrad-mux', 'GENRAD-MUX', 'other', '{}', 'true'),
('176', 'udp', 'genrad-mux', 'GENRAD-MUX', 'other', '{}', 'true'),
('177', 'tcp', 'xdmcp', 'X Display Manager Control Protocol', 'remote', '{}', 'true'),
('177', 'udp', 'xdmcp', 'X Display Manager Control Protocol', 'remote', '{}', 'true'),
('178', 'tcp', 'nextstep', 'NextStep Window Server', 'other', '{}', 'true'),
('178', 'udp', 'nextstep', 'NextStep Window Server', 'other', '{}', 'true'),
('179', 'tcp', 'bgp', 'Border Gateway Protocol', 'network', '{network}', 'true'),
('179', 'udp', 'bgp', 'Border Gateway Protocol', 'network', '{}', 'true'),
('17988', 'tcp', 'ilo-vm', 'HPE iLO virtual media', 'remote', '{}', 'false'),
('17990', 'tcp', 'ilo-rc', 'HPE iLO remote console', 'remote', '{}', 'false'),
('18', 'tcp', 'msp', 'Message Send Protocol (historic)', 'other', '{}', 'true'),
('18', 'udp', 'msp', 'Message Send Protocol (historic)', 'other', '{}', 'true'),
('180', 'tcp', 'ris', 'Intergraph', 'other', '{}', 'true'),
('180', 'udp', 'ris', 'Intergraph', 'other', '{}', 'true'),
('1801', 'tcp', 'msmq', 'Microsoft Message Queuing', 'windows', '{windows}', 'true'),
('181', 'tcp', 'unify', 'Unify', 'other', '{}', 'true'),
('181', 'udp', 'unify', 'Unify', 'other', '{}', 'true'),
('1812', 'udp', 'radius', 'RADIUS authentication', 'security', '{}', 'true'),
('1813', 'udp', 'radius-acct', 'RADIUS accounting', 'security', '{}', 'true'),
('182', 'tcp', 'audit', 'Unisys Audit SITP', 'other', '{}', 'true'),
('182', 'udp', 'audit', 'Unisys Audit SITP', 'other', '{}', 'true'),
('18245', 'tcp', 'ge-srtp', 'GE SRTP PLC protocol', 'iot', '{}', 'false'),
('18264', 'tcp', 'checkpoint-ica', 'Check Point internal CA', 'security', '{}', 'false'),
('183', 'tcp', 'ocbinder', 'OCBinder', 'other', '{}', 'true'),
('183', 'udp', 'ocbinder', 'OCBinder', 'other', '{}', 'true'),
('184', 'tcp', 'ocserver', 'OCServer', 'other', '{}', 'true'),
('184', 'udp', 'ocserver', 'OCServer', 'other', '{}', 'true'),
('185', 'tcp', 'remote-kis', 'Remote-KIS', 'other', '{}', 'true'),
('185', 'udp', 'remote-kis', 'Remote-KIS', 'other', '{}', 'true'),
('186', 'tcp', 'kis', 'KIS Protocol', 'other', '{}', 'true'),
('186', 'udp', 'kis', 'KIS Protocol', 'other', '{}', 'true'),
('187', 'tcp', 'aci', 'Application Communication Interface', 'other', '{}', 'true'),
('187', 'udp', 'aci', 'Application Communication Interface', 'other', '{}', 'true'),
('188', 'tcp', 'mumps', 'Plus Five''s MUMPS', 'other', '{}', 'true'),
('188', 'udp', 'mumps', 'Plus Five''s MUMPS', 'other', '{}', 'true'),
('1880', 'tcp', 'node-red', 'Node-RED flow editor', 'smart-home', '{}', 'false'),
('1883', 'tcp', 'mqtt', 'MQTT (IoT messaging)', 'iot', '{iot,linux}', 'true'),
('1883', 'udp', 'mqtt-sn', 'MQTT-SN (sensor networks)', 'iot', '{}', 'false'),
('189', 'tcp', 'qft', 'Queued File Transport', 'other', '{}', 'true'),
('189', 'udp', 'qft', 'Queued File Transport', 'other', '{}', 'true'),
('19', 'tcp', 'chargen', 'Character Generator', 'other', '{}', 'true'),
('19', 'udp', 'chargen', 'Character Generator', 'other', '{}', 'true'),
('190', 'tcp', 'gacp', 'Gateway Access Control Protocol', 'other', '{}', 'true'),
('190', 'udp', 'gacp', 'Gateway Access Control Protocol', 'other', '{}', 'true'),
('1900', 'tcp', 'upnp', 'UPnP device description (HTTP)', 'network', '{}', 'false'),
('1900', 'udp', 'ssdp', 'SSDP / UPnP discovery', 'network', '{iot,windows}', 'false'),
('191', 'tcp', 'prospero', 'Prospero Directory Service', 'other', '{}', 'true'),
('191', 'udp', 'prospero', 'Prospero Directory Service', 'other', '{}', 'true'),
('1911', 'tcp', 'niagara-fox', 'Tridium Niagara Fox', 'iot', '{}', 'false'),
('19132', 'udp', 'minecraft-bedrock', 'Minecraft Bedrock server', 'gaming', '{}', 'false'),
('192', 'tcp', 'osu-nms', 'OSU Network Monitoring System', 'other', '{}', 'true'),
('192', 'udp', 'osu-nms', 'OSU Network Monitoring System', 'other', '{}', 'true'),
('1925', 'tcp', 'philips-tv', 'Philips Android TV JointSpace API', 'media', '{}', 'false'),
('193', 'tcp', 'srmp', 'Spider Remote Monitoring Protocol', 'other', '{}', 'true'),
('193', 'udp', 'srmp', 'Spider Remote Monitoring Protocol', 'other', '{}', 'true'),
('1935', 'tcp', 'rtmp', 'Real-Time Messaging Protocol', 'media', '{}', 'true'),
('1936', 'tcp', 'haproxy-stats', 'HAProxy statistics page', 'network', '{linux}', 'false'),
('194', 'tcp', 'irc', 'Internet Relay Chat (registered)', 'messaging', '{}', 'true'),
('194', 'udp', 'irc', 'Internet Relay Chat Protocol', 'messaging', '{}', 'true'),
('195', 'tcp', 'dn6-nlm-aud', 'DNSIX Network Level Module Audit', 'other', '{}', 'true'),
('195', 'udp', 'dn6-nlm-aud', 'DNSIX Network Level Module Audit', 'other', '{}', 'true'),
('19530', 'tcp', 'milvus', 'Milvus vector database gRPC', 'database', '{linux}', 'false'),
('196', 'tcp', 'dn6-smm-red', 'DNSIX Session Mgt Module Audit Redir', 'other', '{}', 'true'),
('196', 'udp', 'dn6-smm-red', 'DNSIX Session Mgt Module Audit Redir', 'other', '{}', 'true'),
('1962', 'tcp', 'pcworx', 'Phoenix Contact PCWorx', 'iot', '{}', 'false'),
('197', 'tcp', 'dls', 'Directory Location Service', 'other', '{}', 'true'),
('197', 'udp', 'dls', 'Directory Location Service', 'other', '{}', 'true'),
('1972', 'tcp', 'intersystems-cache', 'InterSystems Caché', 'database', '{}', 'true'),
('198', 'tcp', 'dls-mon', 'Directory Location Service Monitor', 'other', '{}', 'true'),
('198', 'udp', 'dls-mon', 'Directory Location Service Monitor', 'other', '{}', 'true'),
('1984', 'tcp', 'go2rtc', 'go2rtc API / web UI', 'camera', '{}', 'false'),
('1985', 'udp', 'hsrp', 'Hot Standby Router Protocol', 'network', '{}', 'true'),
('199', 'tcp', 'smux', 'SMUX', 'other', '{}', 'true'),
('199', 'udp', 'smux', 'SMUX', 'other', '{}', 'true'),
('19999', 'tcp', 'netdata', 'Netdata agent web UI', 'monitoring', '{}', 'false'),
('20', 'tcp', 'ftp-data', 'FTP data transfer', 'transfer', '{}', 'true'),
('20', 'udp', 'ftp-data', 'File Transfer [Default Data]', 'transfer', '{}', 'true'),
('200', 'tcp', 'src', 'IBM System Resource Controller', 'other', '{}', 'true'),
('200', 'udp', 'src', 'IBM System Resource Controller', 'other', '{}', 'true'),
('2000', 'tcp', 'cisco-sccp', 'Cisco SCCP (Skinny) / MikroTik bandwidth test', 'voip', '{}', 'true'),
('20000', 'tcp', 'dnp3', 'DNP3 SCADA protocol', 'iot', '{}', 'true'),
('20002', 'udp', 'tapo-discovery', 'TP-Link Tapo / Kasa (KLAP) discovery', 'smart-home', '{}', 'false'),
('2001', 'tcp', 'homematic-xmlrpc', 'HomeMatic BidCos-RF XML-RPC', 'smart-home', '{}', 'false'),
('2003', 'tcp', 'graphite', 'Graphite carbon plaintext', 'monitoring', '{}', 'false'),
('2004', 'tcp', 'graphite-pickle', 'Graphite carbon pickle', 'monitoring', '{}', 'false'),
('20048', 'tcp', 'mountd', 'NFS mount daemon (common static port)', 'storage', '{}', 'false'),
('20048', 'udp', 'mountd', 'NFS mount daemon', 'storage', '{}', 'false'),
('201', 'tcp', 'at-rtmp', 'AppleTalk Routing Maintenance', 'other', '{}', 'true'),
('201', 'udp', 'at-rtmp', 'AppleTalk Routing Maintenance', 'other', '{}', 'true'),
('2010', 'tcp', 'homematic-ip', 'HomeMatic IP XML-RPC', 'smart-home', '{}', 'false'),
('2019', 'tcp', 'caddy-admin', 'Caddy admin API', 'proxy', '{}', 'false'),
('202', 'tcp', 'at-nbp', 'AppleTalk Name Binding', 'other', '{}', 'true'),
('202', 'udp', 'at-nbp', 'AppleTalk Name Binding', 'other', '{}', 'true'),
('2020', 'tcp', 'onvif', 'ONVIF device service (TP-Link Tapo and others)', 'camera', '{}', 'false'),
('203', 'tcp', 'at-3', 'AppleTalk Unused', 'other', '{}', 'true'),
('203', 'udp', 'at-3', 'AppleTalk Unused', 'other', '{}', 'true'),
('204', 'tcp', 'at-echo', 'AppleTalk Echo', 'other', '{}', 'true'),
('204', 'udp', 'at-echo', 'AppleTalk Echo', 'other', '{}', 'true'),
('2049', 'tcp', 'nfs', 'Network File System', 'linux', '{linux}', 'true'),
('2049', 'udp', 'nfs', 'Network File System', 'storage', '{}', 'true'),
('205', 'tcp', 'at-5', 'AppleTalk Unused', 'other', '{}', 'true'),
('205', 'udp', 'at-5', 'AppleTalk Unused', 'other', '{}', 'true'),
('2055', 'udp', 'netflow', 'NetFlow export (Cisco default)', 'network', '{}', 'false'),
('20561', 'udp', 'mikrotik-mac-telnet', 'MikroTik MAC Telnet', 'network', '{}', 'false'),
('206', 'tcp', 'at-zis', 'AppleTalk Zone Information', 'other', '{}', 'true'),
('206', 'udp', 'at-zis', 'AppleTalk Zone Information', 'other', '{}', 'true'),
('207', 'tcp', 'at-7', 'AppleTalk Unused', 'other', '{}', 'true'),
('207', 'udp', 'at-7', 'AppleTalk Unused', 'other', '{}', 'true'),
('208', 'tcp', 'at-8', 'AppleTalk Unused', 'other', '{}', 'true'),
('208', 'udp', 'at-8', 'AppleTalk Unused', 'other', '{}', 'true'),
('2082', 'tcp', 'cpanel', 'cPanel (HTTP)', 'web', '{}', 'false'),
('2083', 'tcp', 'radsec', 'RADIUS over TLS / cPanel SSL', 'security', '{}', 'true'),
('2086', 'tcp', 'whm', 'WebHost Manager (HTTP)', 'web', '{}', 'false'),
('2087', 'tcp', 'whm-ssl', 'WebHost Manager (HTTPS)', 'web', '{}', 'false'),
('209', 'tcp', 'qmtp', 'The Quick Mail Transfer Protocol', 'email', '{}', 'true'),
('209', 'udp', 'qmtp', 'The Quick Mail Transfer Protocol', 'email', '{}', 'true'),
('2095', 'tcp', 'webmail-cpanel', 'cPanel webmail (HTTP)', 'email', '{}', 'false'),
('2096', 'tcp', 'webmail-cpanel-ssl', 'cPanel webmail (HTTPS)', 'email', '{}', 'false'),
('21', 'tcp', 'ftp', 'File Transfer Protocol control', 'transfer', '{}', 'true'),
('21', 'udp', 'ftp', 'File Transfer Protocol [Control]', 'transfer', '{}', 'true'),
('210', 'tcp', 'z39-50', 'ANSI Z39.50 IANA assigned this well-formed service name as a replacement for "z39.50".', 'other', '{}', 'true'),
('210', 'udp', 'z39-50', 'ANSI Z39.50 IANA assigned this well-formed service name as a replacement for "z39.50".', 'other', '{}', 'true'),
('2100', 'udp', 'hue-entertainment-dtls', 'Philips Hue entertainment (DTLS)', 'smart-home', '{}', 'false'),
('21027', 'udp', 'syncthing-discovery', 'Syncthing local discovery', 'storage', '{}', 'false'),
('2103', 'tcp', 'msmq-rpc', 'MSMQ RPC', 'windows', '{windows}', 'true'),
('2105', 'tcp', 'msmq-mgmt', 'MSMQ management', 'windows', '{windows}', 'true'),
('211', 'tcp', '914c-g', 'Texas Instruments 914C/G Terminal IANA assigned this well-formed service name as a replacement for "914c/g".', 'other', '{}', 'true'),
('211', 'udp', '914c-g', 'Texas Instruments 914C/G Terminal IANA assigned this well-formed service name as a replacement for "914c/g".', 'other', '{}', 'true'),
('21116', 'tcp', 'rustdesk-hbbs', 'RustDesk ID / rendezvous server', 'remote', '{}', 'false'),
('21116', 'udp', 'rustdesk-hbbs', 'RustDesk ID / rendezvous server', 'remote', '{}', 'false'),
('21117', 'tcp', 'rustdesk-relay', 'RustDesk relay server', 'remote', '{}', 'false'),
('21118', 'tcp', 'rustdesk-ws', 'RustDesk web client (WebSocket)', 'remote', '{}', 'false'),
('212', 'tcp', 'anet', 'ATEXSSTR', 'other', '{}', 'true'),
('212', 'udp', 'anet', 'ATEXSSTR', 'other', '{}', 'true'),
('2121', 'tcp', 'ftp-alt', 'FTP alternate', 'transfer', '{}', 'false'),
('213', 'tcp', 'ipx', 'IPX', 'other', '{}', 'true'),
('213', 'udp', 'ipx', 'IPX', 'other', '{}', 'true'),
('21324', 'udp', 'wled-realtime', 'WLED realtime UDP sync', 'smart-home', '{}', 'false'),
('214', 'tcp', 'vmpwscs', 'VM PWSCS', 'other', '{}', 'true'),
('214', 'udp', 'vmpwscs', 'VM PWSCS', 'other', '{}', 'true'),
('215', 'tcp', 'softpc', 'Insignia Solutions', 'other', '{}', 'true'),
('215', 'udp', 'softpc', 'Insignia Solutions', 'other', '{}', 'true'),
('216', 'tcp', 'cailic', 'Computer Associates Int''l License Server', 'other', '{}', 'true'),
('216', 'udp', 'cailic', 'Computer Associates Int''l License Server', 'other', '{}', 'true'),
('217', 'tcp', 'dbase', 'dBASE Unix', 'other', '{}', 'true'),
('217', 'udp', 'dbase', 'dBASE Unix', 'other', '{}', 'true'),
('2179', 'tcp', 'vmrdp', 'Hyper-V VM connect (VMRDP)', 'virtualization', '{windows}', 'true'),
('218', 'tcp', 'mpp', 'Netix Message Posting Protocol', 'other', '{}', 'true'),
('218', 'udp', 'mpp', 'Netix Message Posting Protocol', 'other', '{}', 'true'),
('2181', 'tcp', 'zookeeper', 'Apache ZooKeeper client port', 'messaging', '{linux}', 'true'),
('219', 'tcp', 'uarps', 'Unisys ARPs', 'other', '{}', 'true'),
('219', 'udp', 'uarps', 'Unisys ARPs', 'other', '{}', 'true'),
('22', 'tcp', 'ssh', 'Secure Shell', 'remote', '{linux,macos,network}', 'true'),
('22', 'udp', 'ssh', 'The Secure Shell (SSH) Protocol', 'remote', '{}', 'true'),
('220', 'tcp', 'imap3', 'IMAP version 3', 'email', '{}', 'true'),
('220', 'udp', 'imap3', 'Interactive Mail Access Protocol v3', 'email', '{}', 'true'),
('22000', 'tcp', 'syncthing-sync', 'Syncthing sync protocol', 'storage', '{}', 'false'),
('22000', 'udp', 'syncthing-quic', 'Syncthing QUIC sync', 'storage', '{}', 'false'),
('221', 'tcp', 'fln-spx', 'Berkeley rlogind with SPX auth', 'other', '{}', 'true'),
('221', 'udp', 'fln-spx', 'Berkeley rlogind with SPX auth', 'other', '{}', 'true'),
('222', 'tcp', 'rsh-spx', 'Berkeley rshd with SPX auth', 'remote', '{}', 'true'),
('222', 'udp', 'rsh-spx', 'Berkeley rshd with SPX auth', 'remote', '{}', 'true'),
('2222', 'tcp', 'ssh-alt', 'SSH alternate port', 'remote', '{linux,macos}', 'false'),
('2222', 'udp', 'ethernet-ip-io', 'EtherNet/IP implicit I/O messaging', 'iot', '{}', 'true'),
('223', 'tcp', 'cdc', 'Certificate Distribution Center', 'other', '{}', 'true'),
('223', 'udp', 'cdc', 'Certificate Distribution Center', 'other', '{}', 'true'),
('224', 'tcp', 'masqdialer', 'masqdialer', 'other', '{}', 'true'),
('224', 'udp', 'masqdialer', 'masqdialer', 'other', '{}', 'true'),
('2283', 'tcp', 'immich', 'Immich photo server', 'media', '{}', 'false'),
('23', 'tcp', 'telnet', 'Telnet — unencrypted remote shell', 'remote', '{network,iot}', 'true'),
('23', 'udp', 'telnet', 'Telnet', 'remote', '{}', 'true'),
('2375', 'tcp', 'docker', 'Docker daemon (unauthenticated — dangerous)', 'container', '{linux}', 'false'),
('2376', 'tcp', 'docker-tls', 'Docker daemon over TLS', 'container', '{linux}', 'false'),
('2377', 'tcp', 'docker-swarm', 'Docker Swarm cluster management', 'container', '{}', 'false'),
('2379', 'tcp', 'etcd-client', 'etcd client port', 'container', '{linux}', 'false'),
('2380', 'tcp', 'etcd-peer', 'etcd peer port', 'container', '{linux}', 'false'),
('2383', 'tcp', 'ms-olap4', 'SQL Server Analysis Services', 'database', '{windows}', 'false'),
('24007', 'tcp', 'glusterfs', 'GlusterFS daemon port', 'storage', '{linux}', 'true'),
('2404', 'tcp', 'iec-104', 'IEC 60870-5-104 telecontrol', 'iot', '{}', 'true'),
('242', 'tcp', 'direct', 'Direct', 'other', '{}', 'true'),
('242', 'udp', 'direct', 'Direct', 'other', '{}', 'true'),
('24224', 'tcp', 'fluentd', 'Fluentd / Fluent Bit forward', 'monitoring', '{}', 'false'),
('24224', 'udp', 'fluentd', 'Fluentd heartbeat', 'monitoring', '{}', 'false'),
('2424', 'tcp', 'orientdb', 'OrientDB binary', 'database', '{}', 'false'),
('243', 'tcp', 'sur-meas', 'Survey Measurement', 'other', '{}', 'true'),
('243', 'udp', 'sur-meas', 'Survey Measurement', 'other', '{}', 'true'),
('244', 'tcp', 'inbusiness', 'inbusiness', 'other', '{}', 'true'),
('244', 'udp', 'inbusiness', 'inbusiness', 'other', '{}', 'true'),
('245', 'tcp', 'link', 'LINK', 'other', '{}', 'true'),
('245', 'udp', 'link', 'LINK', 'other', '{}', 'true'),
('2456', 'udp', 'valheim', 'Valheim server', 'gaming', '{}', 'false'),
('246', 'tcp', 'dsp3270', 'Display Systems Protocol', 'other', '{}', 'true'),
('246', 'udp', 'dsp3270', 'Display Systems Protocol', 'other', '{}', 'true'),
('247', 'tcp', 'subntbcst-tftp', 'SUBNTBCST_TFTP IANA assigned this well-formed service name as a replacement for "subntbcst_tftp".', 'transfer', '{}', 'true'),
('247', 'udp', 'subntbcst-tftp', 'SUBNTBCST_TFTP IANA assigned this well-formed service name as a replacement for "subntbcst_tftp".', 'transfer', '{}', 'true'),
('248', 'tcp', 'bhfhs', 'bhfhs', 'other', '{}', 'true'),
('248', 'udp', 'bhfhs', 'bhfhs', 'other', '{}', 'true'),
('24800', 'tcp', 'synergy', 'Synergy / Barrier keyboard-mouse sharing', 'remote', '{}', 'false'),
('2483', 'tcp', 'oracle-ttc', 'Oracle TTC', 'database', '{}', 'true'),
('2484', 'tcp', 'oracle-ttc-ssl', 'Oracle TTC over TLS', 'database', '{}', 'true'),
('25', 'tcp', 'smtp', 'Simple Mail Transfer Protocol', 'email', '{}', 'true'),
('25', 'udp', 'smtp', 'Simple Mail Transfer', 'email', '{}', 'true'),
('2525', 'tcp', 'smtp-alt', 'SMTP alternate port', 'email', '{}', 'false'),
('25565', 'tcp', 'minecraft', 'Minecraft Java Edition server', 'gaming', '{}', 'false'),
('25565', 'udp', 'minecraft-query', 'Minecraft query', 'gaming', '{}', 'false'),
('25575', 'tcp', 'minecraft-rcon', 'Minecraft RCON', 'gaming', '{}', 'false'),
('256', 'tcp', 'rap', 'RAP', 'network', '{}', 'true'),
('256', 'udp', 'rap', 'RAP', 'network', '{}', 'true'),
('25672', 'tcp', 'rabbitmq-dist', 'RabbitMQ inter-node (Erlang distribution)', 'messaging', '{}', 'false'),
('257', 'tcp', 'set', 'Secure Electronic Transaction', 'other', '{}', 'true'),
('257', 'udp', 'set', 'Secure Electronic Transaction', 'other', '{}', 'true'),
('259', 'tcp', 'esro-gen', 'Efficient Short Remote Operations', 'other', '{}', 'true'),
('259', 'udp', 'esro-gen', 'Efficient Short Remote Operations', 'other', '{}', 'true'),
('260', 'tcp', 'openport', 'Openport', 'other', '{}', 'true'),
('260', 'udp', 'openport', 'Openport', 'other', '{}', 'true'),
('2601', 'tcp', 'zebra', 'Quagga / FRR zebra vty', 'network', '{}', 'false'),
('2604', 'tcp', 'ospfd', 'Quagga / FRR OSPF vty', 'network', '{}', 'false'),
('2605', 'tcp', 'bgpd', 'Quagga / FRR BGP vty', 'network', '{}', 'false'),
('261', 'tcp', 'nsiiops', 'IIOP Name Service over TLS/SSL', 'other', '{}', 'true'),
('261', 'udp', 'nsiiops', 'IIOP Name Service over TLS/SSL', 'other', '{}', 'true'),
('262', 'tcp', 'arcisdms', 'Arcisdms', 'other', '{}', 'true'),
('262', 'udp', 'arcisdms', 'Arcisdms', 'other', '{}', 'true'),
('26257', 'tcp', 'cockroachdb', 'CockroachDB SQL wire + admin HTTP', 'database', '{linux}', 'true'),
('263', 'tcp', 'hdap', 'HDAP', 'other', '{}', 'true'),
('263', 'udp', 'hdap', 'HDAP', 'other', '{}', 'true'),
('26379', 'tcp', 'redis-sentinel', 'Redis Sentinel', 'database', '{}', 'false'),
('264', 'tcp', 'fw1-topology', 'Check Point FW-1 topology', 'security', '{}', 'false'),
('264', 'udp', 'bgmp', 'BGMP', 'other', '{}', 'true'),
('265', 'tcp', 'x-bone-ctl', 'X-Bone CTL', 'other', '{}', 'true'),
('265', 'udp', 'x-bone-ctl', 'X-Bone CTL', 'other', '{}', 'true'),
('266', 'tcp', 'sst', 'SCSI on ST', 'other', '{}', 'true'),
('266', 'udp', 'sst', 'SCSI on ST', 'other', '{}', 'true'),
('267', 'tcp', 'td-service', 'Tobit David Service Layer', 'other', '{}', 'true'),
('267', 'udp', 'td-service', 'Tobit David Service Layer', 'other', '{}', 'true'),
('268', 'tcp', 'td-replica', 'Tobit David Replica', 'other', '{}', 'true'),
('268', 'udp', 'td-replica', 'Tobit David Replica', 'other', '{}', 'true'),
('269', 'tcp', 'manet', 'MANET Protocols', 'other', '{}', 'true'),
('269', 'udp', 'manet', 'MANET Protocols', 'other', '{}', 'true'),
('27', 'tcp', 'nsw-fe', 'NSW User System FE', 'other', '{}', 'true'),
('27', 'udp', 'nsw-fe', 'NSW User System FE', 'other', '{}', 'true'),
('270', 'udp', 'gist', 'Q-mode encapsulation for GIST messages', 'other', '{}', 'true'),
('2701', 'tcp', 'sms-rcinfo', 'SCCM remote control', 'windows', '{windows}', 'false'),
('27015', 'tcp', 'srcds-rcon', 'Source engine RCON (Steam games)', 'gaming', '{}', 'false'),
('27015', 'udp', 'srcds', 'Source engine game server (Steam)', 'gaming', '{}', 'false'),
('27016', 'udp', 'steam-query', 'Steam server query', 'gaming', '{}', 'false'),
('27017', 'tcp', 'mongodb', 'MongoDB document database', 'database', '{linux,windows}', 'true'),
('27018', 'tcp', 'mongodb-shard', 'MongoDB shard server', 'database', '{linux}', 'false'),
('27036', 'tcp', 'steam-streaming', 'Steam in-home streaming', 'gaming', '{}', 'false'),
('27036', 'udp', 'steam-discovery', 'Steam in-home streaming discovery', 'gaming', '{}', 'false'),
('27037', 'tcp', 'steam-streaming-2', 'Steam in-home streaming', 'gaming', '{}', 'false'),
('271', 'tcp', 'pt-tls', 'IETF Network Endpoint Assessment (NEA) Posture Transport Protocol over TLS (PT-TLS)', 'other', '{}', 'true'),
('2746', 'tcp', 'argo-workflows', 'Argo Workflows server', 'devops', '{linux}', 'false'),
('280', 'tcp', 'http-mgmt', 'HTTP management (printer embedded servers)', 'printing', '{}', 'true'),
('280', 'udp', 'http-mgmt', 'http-mgmt', 'web', '{}', 'true'),
('28015', 'tcp', 'rethinkdb', 'RethinkDB client driver', 'database', '{}', 'false'),
('28015', 'udp', 'rust-game', 'Rust game server', 'gaming', '{}', 'false'),
('281', 'tcp', 'personal-link', 'Personal Link', 'other', '{}', 'true'),
('281', 'udp', 'personal-link', 'Personal Link', 'other', '{}', 'true'),
('282', 'tcp', 'cableport-ax', 'Cable Port A/X', 'other', '{}', 'true'),
('282', 'udp', 'cableport-ax', 'Cable Port A/X', 'other', '{}', 'true'),
('283', 'tcp', 'rescap', 'rescap', 'other', '{}', 'true'),
('283', 'udp', 'rescap', 'rescap', 'other', '{}', 'true'),
('284', 'tcp', 'corerjd', 'corerjd', 'other', '{}', 'true'),
('284', 'udp', 'corerjd', 'corerjd', 'other', '{}', 'true'),
('286', 'tcp', 'fxp', 'FXP Communication', 'other', '{}', 'true'),
('286', 'udp', 'fxp', 'FXP Communication', 'other', '{}', 'true'),
('2869', 'tcp', 'upnp-icslap', 'Windows UPnP / SSDP event notification', 'media', '{windows}', 'true'),
('287', 'tcp', 'k-block', 'K-BLOCK', 'other', '{}', 'true'),
('287', 'udp', 'k-block', 'K-BLOCK', 'other', '{}', 'true'),
('2888', 'tcp', 'zookeeper-peer', 'ZooKeeper peer', 'messaging', '{}', 'false'),
('29', 'tcp', 'msg-icp', 'MSG ICP', 'other', '{}', 'true'),
('29', 'udp', 'msg-icp', 'MSG ICP', 'other', '{}', 'true'),
('29015', 'tcp', 'rethinkdb-cluster', 'RethinkDB cluster', 'database', '{}', 'false'),
('29092', 'tcp', 'kafka-external', 'Kafka external listener (container convention)', 'messaging', '{}', 'false'),
('300', 'tcp', 'tacacss', 'TLS Secure Login Host Protocol (TACACSS)', 'security', '{}', 'true'),
('3000', 'tcp', 'http-dev', 'HTTP dev server (Node.js, Rails, etc.)', 'web', '{}', 'false'),
('30000', 'tcp', 'k8s-nodeport', 'Kubernetes NodePort range start (30000-32767)', 'container', '{}', 'false'),
('3001', 'tcp', 'grafana-alt', 'Grafana alternate port', 'monitoring', '{linux}', 'false'),
('30033', 'tcp', 'teamspeak-files', 'TeamSpeak 3 file transfer', 'voip', '{}', 'false'),
('3030', 'tcp', 'http-dev-3030', 'HTTP dev server (Dashing, Rails)', 'web', '{}', 'false'),
('3050', 'tcp', 'firebird', 'Firebird database', 'database', '{}', 'false'),
('3074', 'tcp', 'xbox-live', 'Xbox Live', 'gaming', '{}', 'true'),
('3074', 'udp', 'xbox-live', 'Xbox Live', 'gaming', '{}', 'true'),
('308', 'tcp', 'novastorbakcup', 'Novastor Backup', 'other', '{}', 'true'),
('308', 'udp', 'novastorbakcup', 'Novastor Backup', 'other', '{}', 'true'),
('3080', 'tcp', 'librechat', 'LibreChat / Open WebUI (alternate)', 'devops', '{}', 'false'),
('309', 'tcp', 'entrusttime', 'EntrustTime', 'other', '{}', 'true'),
('309', 'udp', 'entrusttime', 'EntrustTime', 'other', '{}', 'true'),
('31', 'tcp', 'msg-auth', 'MSG Authentication', 'other', '{}', 'true'),
('31', 'udp', 'msg-auth', 'MSG Authentication', 'other', '{}', 'true'),
('310', 'tcp', 'bhmds', 'bhmds', 'other', '{}', 'true'),
('310', 'udp', 'bhmds', 'bhmds', 'other', '{}', 'true'),
('3100', 'tcp', 'loki', 'Grafana Loki log aggregation', 'monitoring', '{linux}', 'false'),
('311', 'tcp', 'asip-webadmin', 'macOS Server admin', 'remote', '{macos}', 'true'),
('311', 'udp', 'asip-webadmin', 'AppleShare IP WebAdmin', 'other', '{}', 'true'),
('312', 'tcp', 'vslmp', 'VSLMP', 'other', '{}', 'true'),
('312', 'udp', 'vslmp', 'VSLMP', 'other', '{}', 'true'),
('3128', 'tcp', 'squid', 'Squid HTTP proxy', 'proxy', '{linux}', 'true'),
('3129', 'tcp', 'squid-intercept', 'Squid intercept', 'proxy', '{}', 'false'),
('313', 'tcp', 'magenta-logic', 'Magenta Logic', 'other', '{}', 'true'),
('313', 'udp', 'magenta-logic', 'Magenta Logic', 'other', '{}', 'true'),
('314', 'tcp', 'opalis-robot', 'Opalis Robot', 'other', '{}', 'true'),
('314', 'udp', 'opalis-robot', 'Opalis Robot', 'other', '{}', 'true'),
('315', 'tcp', 'dpsi', 'DPSI', 'other', '{}', 'true'),
('315', 'udp', 'dpsi', 'DPSI', 'other', '{}', 'true'),
('316', 'tcp', 'decauth', 'decAuth', 'other', '{}', 'true'),
('316', 'udp', 'decauth', 'decAuth', 'other', '{}', 'true'),
('317', 'tcp', 'zannet', 'Zannet', 'other', '{}', 'true'),
('317', 'udp', 'zannet', 'Zannet', 'other', '{}', 'true'),
('318', 'tcp', 'pkix-timestamp', 'PKIX TimeStamp', 'other', '{}', 'true'),
('318', 'udp', 'pkix-timestamp', 'PKIX TimeStamp', 'other', '{}', 'true'),
('319', 'tcp', 'ptp-event', 'PTP Event', 'other', '{}', 'true'),
('319', 'udp', 'ptp-event', 'PTP Event', 'other', '{}', 'true'),
('320', 'tcp', 'ptp-general', 'PTP General', 'other', '{}', 'true'),
('320', 'udp', 'ptp-general', 'PTP General', 'other', '{}', 'true'),
('3200', 'tcp', 'tempo', 'Grafana Tempo HTTP', 'monitoring', '{}', 'false'),
('3205', 'tcp', 'isns', 'iSNS storage name service', 'storage', '{}', 'true'),
('321', 'tcp', 'pip', 'PIP', 'other', '{}', 'true'),
('321', 'udp', 'pip', 'PIP', 'other', '{}', 'true'),
('32108', 'udp', 'cs2-p2p', 'CS2 P2P camera protocol', 'camera', '{}', 'false'),
('322', 'tcp', 'rtsps', 'RTSPS', 'other', '{}', 'true'),
('322', 'udp', 'rtsps', 'RTSPS', 'other', '{}', 'true'),
('323', 'tcp', 'rpki-rtr', 'Resource PKI to Router Protocol', 'other', '{}', 'true'),
('3232', 'tcp', 'esp-ota', 'ESP32 Arduino OTA update', 'smart-home', '{}', 'false'),
('324', 'tcp', 'rpki-rtr-tls', 'Resource PKI to Router Protocol over TLS', 'other', '{}', 'true'),
('32400', 'tcp', 'plex', 'Plex Media Server', 'media', '{}', 'false'),
('32410', 'udp', 'plex-gdm', 'Plex GDM network discovery', 'media', '{}', 'false'),
('32412', 'udp', 'plex-gdm-2', 'Plex GDM network discovery', 'media', '{}', 'false'),
('32413', 'udp', 'plex-gdm-3', 'Plex GDM network discovery', 'media', '{}', 'false'),
('32414', 'udp', 'plex-gdm-4', 'Plex GDM network discovery', 'media', '{}', 'false'),
('32469', 'tcp', 'plex-dlna', 'Plex DLNA server', 'media', '{}', 'false'),
('3260', 'tcp', 'iscsi', 'iSCSI target', 'linux', '{linux}', 'true'),
('3260', 'udp', 'iscsi', 'iSCSI target', 'storage', '{}', 'true'),
('3268', 'tcp', 'ldap-gc', 'Active Directory Global Catalog', 'windows', '{windows}', 'true'),
('3269', 'tcp', 'ldaps-gc', 'Active Directory Global Catalog over TLS', 'windows', '{windows}', 'true'),
('3283', 'tcp', 'net-assistant', 'Apple Remote Desktop', 'remote', '{macos}', 'true'),
('3283', 'udp', 'net-assistant', 'Apple Remote Desktop', 'remote', '{macos}', 'true'),
('3289', 'udp', 'enpc', 'Epson Network Common Devices', 'printing', '{}', 'true'),
('33', 'tcp', 'dsp', 'Display Support Protocol', 'other', '{}', 'true'),
('33', 'udp', 'dsp', 'Display Support Protocol', 'other', '{}', 'true'),
('3300', 'tcp', 'ceph-msgr2', 'Ceph monitor msgr2', 'storage', '{}', 'false'),
('3306', 'tcp', 'mysql', 'MySQL / MariaDB', 'database', '{linux,windows}', 'true'),
('33060', 'tcp', 'mysqlx', 'MySQL X Protocol', 'database', '{}', 'false'),
('3307', 'tcp', 'mysql-alt', 'MySQL / MariaDB (alternate)', 'database', '{}', 'false'),
('3310', 'tcp', 'clamav', 'ClamAV daemon', 'security', '{}', 'false'),
('333', 'tcp', 'texar', 'Texar Security Port', 'other', '{}', 'true'),
('333', 'udp', 'texar', 'Texar Security Port', 'other', '{}', 'true'),
('3343', 'udp', 'ms-cluster', 'Windows Failover Cluster heartbeat', 'windows', '{windows}', 'true'),
('3351', 'tcp', 'pervasive', 'Pervasive SQL', 'database', '{}', 'false'),
('3376', 'tcp', 'docker-swarm-classic', 'Docker Swarm classic manager', 'container', '{}', 'false'),
('3389', 'tcp', 'rdp', 'Remote Desktop Protocol', 'remote', '{windows}', 'true'),
('3389', 'udp', 'rdp-udp', 'Remote Desktop (UDP transport)', 'remote', '{windows}', 'true'),
('34197', 'udp', 'factorio', 'Factorio server', 'gaming', '{}', 'false'),
('344', 'tcp', 'pdap', 'Prospero Data Access Protocol', 'other', '{}', 'true'),
('344', 'udp', 'pdap', 'Prospero Data Access Protocol', 'other', '{}', 'true'),
('345', 'tcp', 'pawserv', 'Perf Analysis Workbench', 'other', '{}', 'true'),
('345', 'udp', 'pawserv', 'Perf Analysis Workbench', 'other', '{}', 'true'),
('34567', 'tcp', 'xmeye', 'XMEye / Xiongmai DVR control', 'camera', '{}', 'false'),
('346', 'tcp', 'zserv', 'Zebra server', 'other', '{}', 'true'),
('346', 'udp', 'zserv', 'Zebra server', 'other', '{}', 'true'),
('347', 'tcp', 'fatserv', 'Fatmen Server', 'other', '{}', 'true'),
('347', 'udp', 'fatserv', 'Fatmen Server', 'other', '{}', 'true'),
('3478', 'tcp', 'stun', 'STUN / TURN (WebRTC NAT traversal)', 'network', '{}', 'true'),
('3478', 'udp', 'stun', 'STUN / TURN (UniFi, WebRTC)', 'network', '{}', 'true'),
('348', 'tcp', 'csi-sgwp', 'Cabletron Management Protocol', 'other', '{}', 'true'),
('348', 'udp', 'csi-sgwp', 'Cabletron Management Protocol', 'other', '{}', 'true'),
('3483', 'tcp', 'slimproto', 'Logitech Media Server / Squeezebox SlimProto', 'media', '{}', 'false'),
('3483', 'udp', 'slimproto-discovery', 'Logitech Media Server / Squeezebox discovery', 'media', '{}', 'false'),
('349', 'tcp', 'mftp', 'mftp', 'transfer', '{}', 'true'),
('349', 'udp', 'mftp', 'mftp', 'transfer', '{}', 'true'),
('3493', 'tcp', 'nut', 'Network UPS Tools', 'monitoring', '{}', 'true'),
('350', 'tcp', 'matip-type-a', 'MATIP Type A', 'other', '{}', 'true'),
('350', 'udp', 'matip-type-a', 'MATIP Type A', 'other', '{}', 'true'),
('351', 'tcp', 'matip-type-b', 'MATIP Type B', 'other', '{}', 'true'),
('351', 'udp', 'matip-type-b', 'MATIP Type B', 'other', '{}', 'true'),
('352', 'tcp', 'dtag-ste-sb', 'DTAG', 'other', '{}', 'true'),
('352', 'udp', 'dtag-ste-sb', 'DTAG', 'other', '{}', 'true'),
('353', 'tcp', 'ndsauth', 'NDSAUTH', 'other', '{}', 'true'),
('353', 'udp', 'ndsauth', 'NDSAUTH', 'other', '{}', 'true'),
('354', 'tcp', 'bh611', 'bh611', 'other', '{}', 'true'),
('354', 'udp', 'bh611', 'bh611', 'other', '{}', 'true'),
('355', 'tcp', 'datex-asn', 'DATEX-ASN', 'other', '{}', 'true'),
('355', 'udp', 'datex-asn', 'DATEX-ASN', 'other', '{}', 'true'),
('356', 'tcp', 'cloanto-net-1', 'Cloanto Net 1', 'other', '{}', 'true'),
('356', 'udp', 'cloanto-net-1', 'Cloanto Net 1', 'other', '{}', 'true'),
('357', 'tcp', 'bhevent', 'bhevent', 'other', '{}', 'true'),
('357', 'udp', 'bhevent', 'bhevent', 'other', '{}', 'true'),
('358', 'tcp', 'shrinkwrap', 'Shrinkwrap', 'other', '{}', 'true'),
('358', 'udp', 'shrinkwrap', 'Shrinkwrap', 'other', '{}', 'true'),
('360', 'tcp', 'scoi2odialog', 'scoi2odialog', 'other', '{}', 'true'),
('360', 'udp', 'scoi2odialog', 'scoi2odialog', 'other', '{}', 'true'),
('361', 'tcp', 'semantix', 'Semantix', 'other', '{}', 'true'),
('361', 'udp', 'semantix', 'Semantix', 'other', '{}', 'true'),
('362', 'tcp', 'srssend', 'SRS Send', 'other', '{}', 'true'),
('362', 'udp', 'srssend', 'SRS Send', 'other', '{}', 'true'),
('363', 'tcp', 'rsvp-tunnel', 'RSVP Tunnel IANA assigned this well-formed service name as a replacement for "rsvp_tunnel".', 'other', '{}', 'true'),
('363', 'udp', 'rsvp-tunnel', 'RSVP Tunnel IANA assigned this well-formed service name as a replacement for "rsvp_tunnel".', 'other', '{}', 'true'),
('364', 'tcp', 'aurora-cmgr', 'Aurora CMGR', 'other', '{}', 'true'),
('364', 'udp', 'aurora-cmgr', 'Aurora CMGR', 'other', '{}', 'true'),
('365', 'tcp', 'dtk', 'DTK', 'other', '{}', 'true'),
('365', 'udp', 'dtk', 'DTK', 'other', '{}', 'true'),
('3659', 'udp', 'ea-games', 'EA online games', 'gaming', '{}', 'false'),
('366', 'tcp', 'odmr', 'ODMR', 'other', '{}', 'true'),
('366', 'udp', 'odmr', 'ODMR', 'other', '{}', 'true'),
('367', 'tcp', 'mortgageware', 'MortgageWare', 'other', '{}', 'true'),
('367', 'udp', 'mortgageware', 'MortgageWare', 'other', '{}', 'true'),
('3671', 'udp', 'knxnet-ip', 'KNXnet/IP building automation', 'smart-home', '{}', 'true'),
('368', 'tcp', 'qbikgdp', 'QbikGDP', 'other', '{}', 'true'),
('368', 'udp', 'qbikgdp', 'QbikGDP', 'other', '{}', 'true'),
('3689', 'tcp', 'daap', 'Digital Audio Access Protocol (iTunes / Music sharing)', 'media', '{}', 'true'),
('369', 'tcp', 'rpc2portmap', 'rpc2portmap', 'other', '{}', 'true'),
('369', 'udp', 'rpc2portmap', 'rpc2portmap', 'other', '{}', 'true'),
('3690', 'tcp', 'svn', 'Subversion', 'devops', '{}', 'true'),
('37', 'tcp', 'time', 'Time', 'monitoring', '{}', 'true'),
('37', 'udp', 'time', 'Time', 'monitoring', '{}', 'true'),
('370', 'tcp', 'codaauth2', 'codaauth2', 'other', '{}', 'true'),
('370', 'udp', 'codaauth2', 'codaauth2', 'other', '{}', 'true'),
('3702', 'tcp', 'ws-discovery', 'WS-Discovery over TCP', 'camera', '{}', 'true'),
('3702', 'udp', 'ws-discovery', 'WS-Discovery (ONVIF cameras, WSD printers)', 'camera', '{}', 'true'),
('371', 'tcp', 'clearcase', 'Clearcase', 'other', '{}', 'true'),
('371', 'udp', 'clearcase', 'Clearcase', 'other', '{}', 'true'),
('372', 'tcp', 'ulistproc', 'ListProcessor', 'other', '{}', 'true'),
('372', 'udp', 'ulistproc', 'ListProcessor', 'other', '{}', 'true'),
('37215', 'tcp', 'huawei-hg', 'Huawei home gateway UPnP', 'network', '{}', 'false'),
('373', 'tcp', 'legent-1', 'Legent Corporation', 'other', '{}', 'true'),
('373', 'udp', 'legent-1', 'Legent Corporation', 'other', '{}', 'true'),
('374', 'tcp', 'legent-2', 'Legent Corporation', 'other', '{}', 'true'),
('374', 'udp', 'legent-2', 'Legent Corporation', 'other', '{}', 'true'),
('375', 'tcp', 'hassle', 'Hassle', 'other', '{}', 'true'),
('375', 'udp', 'hassle', 'Hassle', 'other', '{}', 'true'),
('376', 'tcp', 'nip', 'Amiga Envoy Network Inquiry Protocol', 'other', '{}', 'true'),
('376', 'udp', 'nip', 'Amiga Envoy Network Inquiry Protocol', 'other', '{}', 'true'),
('377', 'tcp', 'tnetos', 'NEC Corporation', 'other', '{}', 'true'),
('377', 'udp', 'tnetos', 'NEC Corporation', 'other', '{}', 'true'),
('37777', 'tcp', 'dahua', 'Dahua DVR/NVR/camera service', 'camera', '{}', 'false'),
('378', 'tcp', 'dsetos', 'NEC Corporation', 'other', '{}', 'true'),
('378', 'udp', 'dsetos', 'NEC Corporation', 'other', '{}', 'true'),
('37810', 'udp', 'dahua-discovery', 'Dahua device discovery', 'camera', '{}', 'false'),
('3784', 'udp', 'bfd-control', 'Bidirectional Forwarding Detection control', 'network', '{}', 'true'),
('379', 'tcp', 'is99c', 'TIA/EIA/IS-99 modem client', 'other', '{}', 'true'),
('379', 'udp', 'is99c', 'TIA/EIA/IS-99 modem client', 'other', '{}', 'true'),
('3799', 'udp', 'radius-dynauth', 'RADIUS Dynamic Authorization (CoA)', 'security', '{}', 'true'),
('38', 'tcp', 'rap', 'Route Access Protocol', 'network', '{}', 'true'),
('38', 'udp', 'rap', 'Route Access Protocol', 'network', '{}', 'true'),
('380', 'tcp', 'is99s', 'TIA/EIA/IS-99 modem server', 'other', '{}', 'true'),
('380', 'udp', 'is99s', 'TIA/EIA/IS-99 modem server', 'other', '{}', 'true'),
('381', 'tcp', 'hp-collector', 'hp performance data collector', 'other', '{}', 'true'),
('381', 'udp', 'hp-collector', 'hp performance data collector', 'other', '{}', 'true'),
('382', 'tcp', 'hp-managed-node', 'hp performance data managed node', 'other', '{}', 'true'),
('382', 'udp', 'hp-managed-node', 'hp performance data managed node', 'other', '{}', 'true'),
('383', 'tcp', 'hp-alarm-mgr', 'hp performance data alarm manager', 'other', '{}', 'true'),
('383', 'udp', 'hp-alarm-mgr', 'hp performance data alarm manager', 'other', '{}', 'true'),
('384', 'tcp', 'arns', 'A Remote Network Server System', 'other', '{}', 'true'),
('384', 'udp', 'arns', 'A Remote Network Server System', 'other', '{}', 'true'),
('385', 'tcp', 'ibm-app', 'IBM Application', 'other', '{}', 'true'),
('385', 'udp', 'ibm-app', 'IBM Application', 'other', '{}', 'true'),
('386', 'tcp', 'asa', 'ASA Message Router Object Def.', 'other', '{}', 'true'),
('386', 'udp', 'asa', 'ASA Message Router Object Def.', 'other', '{}', 'true'),
('387', 'tcp', 'aurp', 'Appletalk Update-Based Routing Pro.', 'other', '{}', 'true'),
('387', 'udp', 'aurp', 'Appletalk Update-Based Routing Pro.', 'other', '{}', 'true'),
('388', 'tcp', 'unidata-ldm', 'Unidata LDM', 'other', '{}', 'true'),
('388', 'udp', 'unidata-ldm', 'Unidata LDM', 'other', '{}', 'true'),
('3888', 'tcp', 'zookeeper-election', 'ZooKeeper leader election', 'messaging', '{}', 'false'),
('38899', 'udp', 'wiz-light', 'WiZ connected lighting', 'smart-home', '{}', 'false'),
('389', 'tcp', 'ldap', 'Lightweight Directory Access Protocol', 'windows', '{windows,linux}', 'true'),
('389', 'udp', 'ldap', 'LDAP (CLDAP, AD DC locator)', 'windows', '{windows}', 'true'),
('39', 'tcp', 'rlp', 'Resource Location Protocol', 'other', '{}', 'true'),
('39', 'udp', 'rlp', 'Resource Location Protocol', 'other', '{}', 'true'),
('390', 'tcp', 'uis', 'UIS', 'other', '{}', 'true'),
('390', 'udp', 'uis', 'UIS', 'other', '{}', 'true'),
('391', 'tcp', 'synotics-relay', 'SynOptics SNMP Relay Port', 'other', '{}', 'true'),
('391', 'udp', 'synotics-relay', 'SynOptics SNMP Relay Port', 'other', '{}', 'true'),
('3910', 'tcp', 'prnrequest', 'Printer request (HP)', 'printing', '{}', 'true'),
('3911', 'tcp', 'prnstatus', 'Printer status (HP)', 'printing', '{}', 'true'),
('392', 'tcp', 'synotics-broker', 'SynOptics Port Broker Port', 'other', '{}', 'true'),
('392', 'udp', 'synotics-broker', 'SynOptics Port Broker Port', 'other', '{}', 'true'),
('393', 'tcp', 'meta5', 'Meta5', 'other', '{}', 'true'),
('393', 'udp', 'meta5', 'Meta5', 'other', '{}', 'true'),
('394', 'tcp', 'embl-ndt', 'EMBL Nucleic Data Transfer', 'other', '{}', 'true'),
('394', 'udp', 'embl-ndt', 'EMBL Nucleic Data Transfer', 'other', '{}', 'true'),
('395', 'tcp', 'netcp', 'NetScout Control Protocol', 'other', '{}', 'true'),
('395', 'udp', 'netcp', 'NetScout Control Protocol', 'other', '{}', 'true'),
('396', 'tcp', 'netware-ip', 'Novell Netware over IP', 'other', '{}', 'true'),
('396', 'udp', 'netware-ip', 'Novell Netware over IP', 'other', '{}', 'true'),
('397', 'tcp', 'mptn', 'Multi Protocol Trans. Net.', 'other', '{}', 'true'),
('397', 'udp', 'mptn', 'Multi Protocol Trans. Net.', 'other', '{}', 'true'),
('398', 'tcp', 'kryptolan', 'Kryptolan', 'other', '{}', 'true'),
('398', 'udp', 'kryptolan', 'Kryptolan', 'other', '{}', 'true'),
('399', 'tcp', 'iso-tsap-c2', 'ISO Transport Class 2 Non-Control over TCP', 'other', '{}', 'true'),
('399', 'udp', 'iso-tsap-c2', 'ISO Transport Class 2 Non-Control over UDP', 'other', '{}', 'true'),
('400', 'tcp', 'osb-sd', 'Oracle Secure Backup', 'other', '{}', 'true'),
('400', 'udp', 'osb-sd', 'Oracle Secure Backup', 'other', '{}', 'true'),
('4000', 'tcp', 'http-dev', 'HTTP dev server (Phoenix, etc.)', 'web', '{}', 'false'),
('401', 'tcp', 'ups', 'Uninterruptible Power Supply', 'other', '{}', 'true'),
('401', 'udp', 'ups', 'Uninterruptible Power Supply', 'other', '{}', 'true'),
('4011', 'udp', 'pxe', 'PXE boot server (proxy DHCP)', 'network', '{}', 'true'),
('402', 'tcp', 'genie', 'Genie Protocol', 'other', '{}', 'true'),
('402', 'udp', 'genie', 'Genie Protocol', 'other', '{}', 'true'),
('4022', 'tcp', 'sql-broker', 'SQL Server Service Broker', 'database', '{windows}', 'false'),
('403', 'tcp', 'decap', 'decap', 'other', '{}', 'true'),
('403', 'udp', 'decap', 'decap', 'other', '{}', 'true'),
('404', 'tcp', 'nced', 'nced', 'other', '{}', 'true'),
('404', 'udp', 'nced', 'nced', 'other', '{}', 'true'),
('4040', 'tcp', 'pyroscope', 'Grafana Pyroscope / Spark UI', 'monitoring', '{}', 'false'),
('4045', 'tcp', 'nlockmgr', 'NFS lock manager', 'storage', '{}', 'false'),
('4048', 'udp', 'wled-ddp', 'WLED Distributed Display Protocol', 'smart-home', '{}', 'false'),
('405', 'tcp', 'ncld', 'ncld', 'other', '{}', 'true'),
('405', 'udp', 'ncld', 'ncld', 'other', '{}', 'true'),
('406', 'tcp', 'imsp', 'Interactive Mail Support Protocol', 'other', '{}', 'true'),
('406', 'udp', 'imsp', 'Interactive Mail Support Protocol', 'other', '{}', 'true'),
('407', 'tcp', 'timbuktu', 'Timbuktu', 'other', '{}', 'true'),
('407', 'udp', 'timbuktu', 'Timbuktu', 'other', '{}', 'true'),
('4070', 'tcp', 'spotify-connect', 'Spotify Connect', 'media', '{}', 'false'),
('408', 'tcp', 'prm-sm', 'Prospero Resource Manager Sys. Man.', 'other', '{}', 'true'),
('408', 'udp', 'prm-sm', 'Prospero Resource Manager Sys. Man.', 'other', '{}', 'true'),
('409', 'tcp', 'prm-nm', 'Prospero Resource Manager Node Man.', 'other', '{}', 'true'),
('409', 'udp', 'prm-nm', 'Prospero Resource Manager Node Man.', 'other', '{}', 'true'),
('41', 'tcp', 'graphics', 'Graphics', 'other', '{}', 'true'),
('41', 'udp', 'graphics', 'Graphics', 'other', '{}', 'true'),
('410', 'tcp', 'decladebug', 'DECLadebug Remote Debug Protocol', 'other', '{}', 'true'),
('410', 'udp', 'decladebug', 'DECLadebug Remote Debug Protocol', 'other', '{}', 'true'),
('411', 'tcp', 'rmt', 'Remote MT Protocol', 'other', '{}', 'true'),
('411', 'udp', 'rmt', 'Remote MT Protocol', 'other', '{}', 'true'),
('412', 'tcp', 'synoptics-trap', 'Trap Convention Port', 'other', '{}', 'true'),
('412', 'udp', 'synoptics-trap', 'Trap Convention Port', 'other', '{}', 'true'),
('413', 'tcp', 'smsp', 'Storage Management Services Protocol', 'other', '{}', 'true'),
('413', 'udp', 'smsp', 'Storage Management Services Protocol', 'other', '{}', 'true'),
('414', 'tcp', 'infoseek', 'InfoSeek', 'other', '{}', 'true'),
('414', 'udp', 'infoseek', 'InfoSeek', 'other', '{}', 'true'),
('4140', 'tcp', 'linkerd-proxy', 'Linkerd proxy inbound port', 'network', '{linux}', 'false'),
('415', 'tcp', 'bnet', 'BNet', 'other', '{}', 'true'),
('415', 'udp', 'bnet', 'BNet', 'other', '{}', 'true'),
('4150', 'tcp', 'nsqd', 'NSQ daemon', 'messaging', '{}', 'false'),
('416', 'tcp', 'silverplatter', 'Silverplatter', 'other', '{}', 'true'),
('416', 'udp', 'silverplatter', 'Silverplatter', 'other', '{}', 'true'),
('4161', 'tcp', 'nsqlookupd', 'NSQ lookup daemon', 'messaging', '{}', 'false'),
('41641', 'udp', 'tailscale', 'Tailscale WireGuard (default)', 'remote', '{}', 'false'),
('417', 'tcp', 'onmux', 'Onmux', 'other', '{}', 'true'),
('417', 'udp', 'onmux', 'Onmux', 'other', '{}', 'true'),
('418', 'tcp', 'hyper-g', 'Hyper-G', 'other', '{}', 'true'),
('418', 'udp', 'hyper-g', 'Hyper-G', 'other', '{}', 'true'),
('419', 'tcp', 'ariel1', 'Ariel 1', 'other', '{}', 'true'),
('419', 'udp', 'ariel1', 'Ariel 1', 'other', '{}', 'true'),
('4190', 'tcp', 'sieve', 'ManageSieve', 'email', '{}', 'true'),
('4191', 'tcp', 'linkerd-admin', 'Linkerd admin interface', 'network', '{linux}', 'false'),
('4194', 'tcp', 'cadvisor-legacy', 'cAdvisor (legacy kubelet port)', 'monitoring', '{}', 'false'),
('42', 'tcp', 'name', 'Host Name Server', 'other', '{}', 'true'),
('42', 'udp', 'name', 'Host Name Server', 'other', '{}', 'true'),
('420', 'tcp', 'smpte', 'SMPTE', 'other', '{}', 'true'),
('420', 'udp', 'smpte', 'SMPTE', 'other', '{}', 'true'),
('4200', 'tcp', 'angular-dev', 'Angular dev server', 'web', '{}', 'false'),
('421', 'tcp', 'ariel2', 'Ariel 2', 'other', '{}', 'true'),
('421', 'udp', 'ariel2', 'Ariel 2', 'other', '{}', 'true'),
('422', 'tcp', 'ariel3', 'Ariel 3', 'other', '{}', 'true'),
('422', 'udp', 'ariel3', 'Ariel 3', 'other', '{}', 'true'),
('4222', 'tcp', 'nats', 'NATS messaging client port', 'messaging', '{linux}', 'true'),
('423', 'tcp', 'opc-job-start', 'IBM Operations Planning and Control Start', 'other', '{}', 'true'),
('423', 'udp', 'opc-job-start', 'IBM Operations Planning and Control Start', 'other', '{}', 'true'),
('424', 'tcp', 'opc-job-track', 'IBM Operations Planning and Control Track', 'other', '{}', 'true'),
('424', 'udp', 'opc-job-track', 'IBM Operations Planning and Control Track', 'other', '{}', 'true'),
('4240', 'tcp', 'cilium-health', 'Cilium health checks', 'container', '{}', 'false'),
('4243', 'tcp', 'docker-alt', 'Docker daemon (legacy alternate)', 'container', '{}', 'false'),
('4244', 'tcp', 'hubble', 'Cilium Hubble server', 'container', '{}', 'false'),
('4245', 'tcp', 'hubble-relay', 'Cilium Hubble relay', 'container', '{}', 'false'),
('425', 'tcp', 'icad-el', 'ICAD', 'other', '{}', 'true'),
('425', 'udp', 'icad-el', 'ICAD', 'other', '{}', 'true'),
('426', 'tcp', 'smartsdp', 'smartsdp', 'other', '{}', 'true'),
('426', 'udp', 'smartsdp', 'smartsdp', 'other', '{}', 'true'),
('427', 'tcp', 'svrloc', 'Service Location Protocol (printers, ESXi)', 'network', '{}', 'true'),
('427', 'udp', 'svrloc', 'Service Location Protocol', 'network', '{}', 'true'),
('428', 'tcp', 'ocs-cmu', 'OCS_CMU IANA assigned this well-formed service name as a replacement for "ocs_cmu".', 'other', '{}', 'true'),
('428', 'udp', 'ocs-cmu', 'OCS_CMU IANA assigned this well-formed service name as a replacement for "ocs_cmu".', 'other', '{}', 'true'),
('429', 'tcp', 'ocs-amu', 'OCS_AMU IANA assigned this well-formed service name as a replacement for "ocs_amu".', 'other', '{}', 'true'),
('429', 'udp', 'ocs-amu', 'OCS_AMU IANA assigned this well-formed service name as a replacement for "ocs_amu".', 'other', '{}', 'true'),
('43', 'tcp', 'nicname', 'Who Is', 'other', '{}', 'true'),
('43', 'udp', 'nicname', 'Who Is', 'other', '{}', 'true'),
('430', 'tcp', 'utmpsd', 'UTMPSD', 'other', '{}', 'true'),
('430', 'udp', 'utmpsd', 'UTMPSD', 'other', '{}', 'true'),
('431', 'tcp', 'utmpcd', 'UTMPCD', 'other', '{}', 'true'),
('431', 'udp', 'utmpcd', 'UTMPCD', 'other', '{}', 'true'),
('4317', 'tcp', 'otlp-grpc', 'OpenTelemetry gRPC collector', 'monitoring', '{linux}', 'false'),
('4318', 'tcp', 'otlp-http', 'OpenTelemetry HTTP collector', 'monitoring', '{linux}', 'false'),
('432', 'tcp', 'iasd', 'IASD', 'other', '{}', 'true'),
('432', 'udp', 'iasd', 'IASD', 'other', '{}', 'true'),
('433', 'tcp', 'nnsp', 'NNTP for transit servers (NNSP)', 'other', '{}', 'true'),
('433', 'udp', 'nnsp', 'NNTP for transit servers (NNSP)', 'other', '{}', 'true'),
('434', 'tcp', 'mobileip-agent', 'MobileIP-Agent', 'other', '{}', 'true'),
('434', 'udp', 'mobileip-agent', 'MobileIP-Agent', 'other', '{}', 'true'),
('435', 'tcp', 'mobilip-mn', 'MobilIP-MN', 'other', '{}', 'true'),
('435', 'udp', 'mobilip-mn', 'MobilIP-MN', 'other', '{}', 'true'),
('436', 'tcp', 'dna-cml', 'DNA-CML', 'other', '{}', 'true'),
('436', 'udp', 'dna-cml', 'DNA-CML', 'other', '{}', 'true'),
('4369', 'tcp', 'epmd', 'Erlang Port Mapper Daemon', 'messaging', '{linux}', 'true'),
('437', 'tcp', 'comscm', 'comscm', 'other', '{}', 'true'),
('437', 'udp', 'comscm', 'comscm', 'other', '{}', 'true'),
('438', 'tcp', 'dsfgw', 'dsfgw', 'other', '{}', 'true'),
('438', 'udp', 'dsfgw', 'dsfgw', 'other', '{}', 'true'),
('439', 'tcp', 'dasp', 'dasp', 'other', '{}', 'true'),
('439', 'udp', 'dasp', 'dasp', 'other', '{}', 'true'),
('44', 'tcp', 'mpm-flags', 'MPM FLAGS Protocol', 'other', '{}', 'true'),
('44', 'udp', 'mpm-flags', 'MPM FLAGS Protocol', 'other', '{}', 'true'),
('440', 'tcp', 'sgcp', 'sgcp', 'other', '{}', 'true'),
('440', 'udp', 'sgcp', 'sgcp', 'other', '{}', 'true'),
('441', 'tcp', 'decvms-sysmgt', 'decvms-sysmgt', 'other', '{}', 'true'),
('441', 'udp', 'decvms-sysmgt', 'decvms-sysmgt', 'other', '{}', 'true'),
('442', 'tcp', 'cvc-hostd', 'cvc_hostd IANA assigned this well-formed service name as a replacement for "cvc_hostd".', 'other', '{}', 'true'),
('442', 'udp', 'cvc-hostd', 'cvc_hostd IANA assigned this well-formed service name as a replacement for "cvc_hostd".', 'other', '{}', 'true'),
('443', 'tcp', 'https', 'HTTP over TLS/SSL', 'web', '{}', 'true'),
('443', 'udp', 'quic', 'HTTP/3 over QUIC', 'web', '{}', 'false'),
('4433', 'tcp', 'alt-https', 'HTTPS alternate (strongSwan, etc.)', 'security', '{}', 'false'),
('444', 'tcp', 'snpp', 'Simple Network Paging Protocol', 'other', '{}', 'true'),
('444', 'udp', 'snpp', 'Simple Network Paging Protocol', 'other', '{}', 'true'),
('4443', 'tcp', 'https-mgmt', 'HTTPS management (Pi-hole v6, Fortinet, firewalls)', 'network', '{}', 'false'),
('4444', 'tcp', 'krb524', 'Kerberos 5-to-4 / Galera SST / Metasploit default listener', 'security', '{}', 'true'),
('445', 'tcp', 'smb', 'Server Message Block (SMB/CIFS)', 'windows', '{windows}', 'true'),
('445', 'udp', 'microsoft-ds', 'SMB over UDP (legacy)', 'storage', '{windows}', 'true'),
('446', 'tcp', 'ddm-rdb', 'DDM-Remote Relational Database Access', 'other', '{}', 'true'),
('446', 'udp', 'ddm-rdb', 'DDM-Remote Relational Database Access', 'other', '{}', 'true'),
('447', 'tcp', 'ddm-dfm', 'DDM-Distributed File Management', 'other', '{}', 'true'),
('447', 'udp', 'ddm-dfm', 'DDM-Distributed File Management', 'other', '{}', 'true'),
('448', 'tcp', 'ddm-ssl', 'DDM-Remote DB Access Using Secure Sockets', 'other', '{}', 'true'),
('448', 'udp', 'ddm-ssl', 'DDM-Remote DB Access Using Secure Sockets', 'other', '{}', 'true'),
('44818', 'tcp', 'ethernet-ip', 'EtherNet/IP (CIP) industrial control', 'iot', '{}', 'true'),
('4488', 'tcp', 'awacs-ice', 'Apple Wide Area Connectivity Service ICE', 'remote', '{macos}', 'true'),
('449', 'tcp', 'as-servermap', 'AS Server Mapper', 'other', '{}', 'true'),
('449', 'udp', 'as-servermap', 'AS Server Mapper', 'other', '{}', 'true'),
('45', 'tcp', 'mpm', 'Message Processing Module [recv]', 'other', '{}', 'true'),
('45', 'udp', 'mpm', 'Message Processing Module [recv]', 'other', '{}', 'true'),
('450', 'tcp', 'tserver', 'Computer Supported Telecomunication Applications', 'other', '{}', 'true'),
('450', 'udp', 'tserver', 'Computer Supported Telecomunication Applications', 'other', '{}', 'true'),
('4500', 'udp', 'ipsec-nat-t', 'IPsec NAT traversal', 'security', '{}', 'true'),
('451', 'tcp', 'sfs-smp-net', 'Cray Network Semaphore server', 'other', '{}', 'true'),
('451', 'udp', 'sfs-smp-net', 'Cray Network Semaphore server', 'other', '{}', 'true'),
('452', 'tcp', 'sfs-config', 'Cray SFS config server', 'other', '{}', 'true'),
('452', 'udp', 'sfs-config', 'Cray SFS config server', 'other', '{}', 'true'),
('453', 'tcp', 'creativeserver', 'CreativeServer', 'other', '{}', 'true'),
('453', 'udp', 'creativeserver', 'CreativeServer', 'other', '{}', 'true'),
('454', 'tcp', 'contentserver', 'ContentServer', 'other', '{}', 'true'),
('454', 'udp', 'contentserver', 'ContentServer', 'other', '{}', 'true'),
('455', 'tcp', 'creativepartnr', 'CreativePartnr', 'other', '{}', 'true'),
('455', 'udp', 'creativepartnr', 'CreativePartnr', 'other', '{}', 'true'),
('456', 'tcp', 'macon-tcp', 'macon-tcp', 'other', '{}', 'true'),
('456', 'udp', 'macon-udp', 'macon-udp', 'other', '{}', 'true'),
('4567', 'tcp', 'galera', 'Galera cluster replication', 'database', '{}', 'false'),
('4567', 'udp', 'galera', 'Galera cluster replication (multicast)', 'database', '{}', 'false'),
('4568', 'tcp', 'galera-ist', 'Galera incremental state transfer', 'database', '{}', 'false'),
('4569', 'udp', 'iax2', 'Inter-Asterisk eXchange v2', 'voip', '{}', 'true'),
('457', 'tcp', 'scohelp', 'scohelp', 'other', '{}', 'true'),
('457', 'udp', 'scohelp', 'scohelp', 'other', '{}', 'true'),
('458', 'tcp', 'appleqtc', 'apple quick time', 'other', '{}', 'true'),
('458', 'udp', 'appleqtc', 'apple quick time', 'other', '{}', 'true'),
('459', 'tcp', 'ampr-rcmd', 'ampr-rcmd', 'other', '{}', 'true'),
('459', 'udp', 'ampr-rcmd', 'ampr-rcmd', 'other', '{}', 'true'),
('46', 'tcp', 'mpm-snd', 'MPM [default send]', 'other', '{}', 'true'),
('46', 'udp', 'mpm-snd', 'MPM [default send]', 'other', '{}', 'true'),
('460', 'tcp', 'skronk', 'skronk', 'other', '{}', 'true'),
('460', 'udp', 'skronk', 'skronk', 'other', '{}', 'true'),
('461', 'tcp', 'datasurfsrv', 'DataRampSrv', 'other', '{}', 'true'),
('461', 'udp', 'datasurfsrv', 'DataRampSrv', 'other', '{}', 'true'),
('462', 'tcp', 'datasurfsrvsec', 'DataRampSrvSec', 'other', '{}', 'true'),
('462', 'udp', 'datasurfsrvsec', 'DataRampSrvSec', 'other', '{}', 'true'),
('463', 'tcp', 'alpes', 'alpes', 'other', '{}', 'true'),
('463', 'udp', 'alpes', 'alpes', 'other', '{}', 'true'),
('464', 'tcp', 'kpasswd', 'Kerberos password change', 'windows', '{windows}', 'true'),
('464', 'udp', 'kpasswd', 'Kerberos password change', 'windows', '{windows}', 'true'),
('4646', 'tcp', 'nomad-http', 'HashiCorp Nomad HTTP API', 'devops', '{linux}', 'false'),
('4647', 'tcp', 'nomad-rpc', 'HashiCorp Nomad RPC', 'devops', '{linux}', 'false'),
('4648', 'tcp', 'nomad-serf', 'HashiCorp Nomad Serf', 'devops', '{linux}', 'false'),
('4648', 'udp', 'nomad-serf', 'Nomad serf gossip', 'devops', '{}', 'false'),
('465', 'tcp', 'smtps', 'SMTP over TLS', 'email', '{}', 'true'),
('465', 'udp', 'igmpv3lite', 'IGMP over UDP for SSM', 'network', '{}', 'true'),
('466', 'tcp', 'digital-vrc', 'digital-vrc', 'other', '{}', 'true'),
('466', 'udp', 'digital-vrc', 'digital-vrc', 'other', '{}', 'true'),
('467', 'tcp', 'mylex-mapd', 'mylex-mapd', 'other', '{}', 'true'),
('467', 'udp', 'mylex-mapd', 'mylex-mapd', 'other', '{}', 'true'),
('468', 'tcp', 'photuris', 'proturis', 'other', '{}', 'true'),
('468', 'udp', 'photuris', 'proturis', 'other', '{}', 'true'),
('469', 'tcp', 'rcp', 'Radio Control Protocol', 'other', '{}', 'true'),
('469', 'udp', 'rcp', 'Radio Control Protocol', 'other', '{}', 'true'),
('470', 'tcp', 'scx-proxy', 'scx-proxy', 'other', '{}', 'true'),
('470', 'udp', 'scx-proxy', 'scx-proxy', 'other', '{}', 'true'),
('47001', 'tcp', 'winrm-listener', 'WinRM local listener', 'windows', '{windows}', 'false'),
('471', 'tcp', 'mondex', 'Mondex', 'other', '{}', 'true'),
('471', 'udp', 'mondex', 'Mondex', 'other', '{}', 'true'),
('4713', 'tcp', 'pulseaudio', 'PulseAudio native network protocol', 'media', '{}', 'true'),
('472', 'tcp', 'ljk-login', 'ljk-login', 'other', '{}', 'true'),
('472', 'udp', 'ljk-login', 'ljk-login', 'other', '{}', 'true'),
('473', 'tcp', 'hybrid-pop', 'hybrid-pop', 'email', '{}', 'true'),
('473', 'udp', 'hybrid-pop', 'hybrid-pop', 'email', '{}', 'true'),
('4739', 'udp', 'ipfix', 'IP Flow Information Export', 'network', '{}', 'true'),
('474', 'tcp', 'tn-tl-w1', 'tn-tl-w1', 'other', '{}', 'true'),
('474', 'udp', 'tn-tl-w2', 'tn-tl-w2', 'other', '{}', 'true'),
('475', 'tcp', 'tcpnethaspsrv', 'tcpnethaspsrv', 'other', '{}', 'true'),
('475', 'udp', 'tcpnethaspsrv', 'tcpnethaspsrv', 'other', '{}', 'true'),
('476', 'tcp', 'tn-tl-fd1', 'tn-tl-fd1', 'other', '{}', 'true'),
('476', 'udp', 'tn-tl-fd1', 'tn-tl-fd1', 'other', '{}', 'true'),
('477', 'tcp', 'ss7ns', 'ss7ns', 'other', '{}', 'true'),
('477', 'udp', 'ss7ns', 'ss7ns', 'other', '{}', 'true'),
('478', 'tcp', 'spsc', 'spsc', 'other', '{}', 'true'),
('478', 'udp', 'spsc', 'spsc', 'other', '{}', 'true'),
('47808', 'tcp', 'bacnet', 'BACnet building automation', 'iot', '{iot}', 'false'),
('47808', 'udp', 'bacnet', 'BACnet building automation', 'iot', '{}', 'true'),
('4784', 'udp', 'bfd-multihop', 'BFD multihop', 'network', '{}', 'true'),
('4789', 'udp', 'vxlan', 'VXLAN overlay', 'network', '{}', 'true'),
('479', 'tcp', 'iafserver', 'iafserver', 'other', '{}', 'true'),
('479', 'udp', 'iafserver', 'iafserver', 'other', '{}', 'true'),
('47984', 'tcp', 'sunshine', 'Sunshine / NVIDIA GameStream HTTPS', 'remote', '{}', 'false'),
('47989', 'tcp', 'sunshine-http', 'Sunshine / NVIDIA GameStream HTTP', 'remote', '{}', 'false'),
('47990', 'tcp', 'sunshine-ui', 'Sunshine web UI', 'remote', '{}', 'false'),
('48', 'tcp', 'auditd', 'Digital Audit Daemon', 'other', '{}', 'true'),
('48', 'udp', 'auditd', 'Digital Audit Daemon', 'other', '{}', 'true'),
('480', 'tcp', 'iafdbase', 'iafdbase', 'other', '{}', 'true'),
('480', 'udp', 'iafdbase', 'iafdbase', 'other', '{}', 'true'),
('48010', 'tcp', 'sunshine-rtsp', 'Sunshine RTSP', 'remote', '{}', 'false'),
('481', 'tcp', 'ph', 'Ph service', 'other', '{}', 'true'),
('481', 'udp', 'ph', 'Ph service', 'other', '{}', 'true'),
('482', 'tcp', 'bgs-nsi', 'bgs-nsi', 'other', '{}', 'true'),
('482', 'udp', 'bgs-nsi', 'bgs-nsi', 'other', '{}', 'true'),
('483', 'tcp', 'ulpnet', 'ulpnet', 'other', '{}', 'true'),
('483', 'udp', 'ulpnet', 'ulpnet', 'other', '{}', 'true'),
('484', 'tcp', 'integra-sme', 'Integra Software Management Environment', 'other', '{}', 'true'),
('484', 'udp', 'integra-sme', 'Integra Software Management Environment', 'other', '{}', 'true'),
('4840', 'tcp', 'opc-ua', 'OPC-UA (industrial automation)', 'iot', '{iot}', 'false'),
('4848', 'tcp', 'glassfish-admin', 'GlassFish / Payara admin', 'web', '{}', 'false'),
('485', 'tcp', 'powerburst', 'Air Soft Power Burst', 'other', '{}', 'true'),
('485', 'udp', 'powerburst', 'Air Soft Power Burst', 'other', '{}', 'true'),
('486', 'tcp', 'avian', 'avian', 'other', '{}', 'true'),
('486', 'udp', 'avian', 'avian', 'other', '{}', 'true'),
('487', 'tcp', 'saft', 'saft Simple Asynchronous File Transfer', 'other', '{}', 'true'),
('487', 'udp', 'saft', 'saft Simple Asynchronous File Transfer', 'other', '{}', 'true'),
('488', 'tcp', 'gss-http', 'gss-http', 'other', '{}', 'true'),
('488', 'udp', 'gss-http', 'gss-http', 'other', '{}', 'true'),
('489', 'tcp', 'nest-protocol', 'nest-protocol', 'other', '{}', 'true'),
('489', 'udp', 'nest-protocol', 'nest-protocol', 'other', '{}', 'true'),
('4899', 'tcp', 'radmin', 'Radmin remote control', 'remote', '{windows}', 'false'),
('49', 'tcp', 'tacacs', 'TACACS+ authentication', 'security', '{}', 'true'),
('49', 'udp', 'tacacs', 'Login Host Protocol (TACACS)', 'security', '{}', 'true'),
('490', 'tcp', 'micom-pfs', 'micom-pfs', 'other', '{}', 'true'),
('490', 'udp', 'micom-pfs', 'micom-pfs', 'other', '{}', 'true'),
('491', 'tcp', 'go-login', 'go-login', 'other', '{}', 'true'),
('491', 'udp', 'go-login', 'go-login', 'other', '{}', 'true'),
('4911', 'tcp', 'niagara-fox-tls', 'Tridium Niagara Fox over TLS', 'iot', '{}', 'false'),
('49152', 'tcp', 'upnp-media', 'UPnP media renderer (dynamic, common default)', 'media', '{}', 'false'),
('492', 'tcp', 'ticf-1', 'Transport Independent Convergence for FNA', 'other', '{}', 'true'),
('492', 'udp', 'ticf-1', 'Transport Independent Convergence for FNA', 'other', '{}', 'true'),
('493', 'tcp', 'ticf-2', 'Transport Independent Convergence for FNA', 'other', '{}', 'true'),
('493', 'udp', 'ticf-2', 'Transport Independent Convergence for FNA', 'other', '{}', 'true'),
('494', 'tcp', 'pov-ray', 'POV-Ray', 'other', '{}', 'true'),
('494', 'udp', 'pov-ray', 'POV-Ray', 'other', '{}', 'true'),
('4949', 'tcp', 'munin', 'Munin node', 'monitoring', '{}', 'true'),
('495', 'tcp', 'intecourier', 'intecourier', 'other', '{}', 'true'),
('495', 'udp', 'intecourier', 'intecourier', 'other', '{}', 'true'),
('496', 'tcp', 'pim-rp-disc', 'PIM-RP-DISC', 'other', '{}', 'true'),
('496', 'udp', 'pim-rp-disc', 'PIM-RP-DISC', 'other', '{}', 'true'),
('497', 'tcp', 'retrospect', 'Retrospect backup and restore service', 'other', '{}', 'true'),
('497', 'udp', 'retrospect', 'Retrospect backup and restore service', 'other', '{}', 'true'),
('498', 'tcp', 'siam', 'siam', 'other', '{}', 'true'),
('498', 'udp', 'siam', 'siam', 'other', '{}', 'true'),
('499', 'tcp', 'iso-ill', 'ISO ILL Protocol', 'other', '{}', 'true'),
('499', 'udp', 'iso-ill', 'ISO ILL Protocol', 'other', '{}', 'true'),
('5', 'tcp', 'rje', 'Remote Job Entry', 'other', '{}', 'true'),
('5', 'udp', 'rje', 'Remote Job Entry', 'other', '{}', 'true'),
('50', 'tcp', 're-mail-ck', 'Remote Mail Checking Protocol', 'other', '{}', 'true'),
('50', 'udp', 're-mail-ck', 'Remote Mail Checking Protocol', 'other', '{}', 'true'),
('500', 'tcp', 'isakmp', 'ISAKMP / IKE (IPsec key exchange)', 'security', '{}', 'true'),
('500', 'udp', 'ike', 'IKE / ISAKMP (IPsec key exchange)', 'security', '{}', 'true'),
('5000', 'tcp', 'http-dev', 'HTTP dev server (Flask, Docker Registry)', 'web', '{}', 'false'),
('50000', 'tcp', 'jenkins-agent', 'Jenkins inbound agent (JNLP) / IBM Db2', 'devops', '{}', 'false'),
('5001', 'tcp', 'synology-dsm', 'Synology DSM web UI (HTTPS)', 'storage', '{}', 'false'),
('5001', 'udp', 'iperf', 'iperf (UDP default)', 'network', '{}', 'false'),
('5004', 'udp', 'rtp', 'Real-time Transport Protocol media', 'media', '{}', 'true'),
('5005', 'tcp', 'synology-webdav', 'Synology WebDAV (HTTP)', 'storage', '{}', 'false'),
('5005', 'udp', 'rtcp', 'RTP Control Protocol', 'media', '{}', 'true'),
('5006', 'tcp', 'synology-webdav-s', 'Synology WebDAV (HTTPS)', 'storage', '{}', 'false'),
('5009', 'tcp', 'airport-admin', 'Apple AirPort admin utility', 'network', '{}', 'false'),
('501', 'tcp', 'stmf', 'STMF', 'other', '{}', 'true'),
('501', 'udp', 'stmf', 'STMF', 'other', '{}', 'true'),
('502', 'tcp', 'modbus', 'Modbus TCP (industrial control systems)', 'iot', '{iot}', 'true'),
('502', 'udp', 'modbus', 'Modbus/UDP industrial control', 'iot', '{}', 'true'),
('503', 'tcp', 'intrinsa', 'Intrinsa', 'other', '{}', 'true'),
('503', 'udp', 'intrinsa', 'Intrinsa', 'other', '{}', 'true'),
('5038', 'tcp', 'asterisk-ami', 'Asterisk Manager Interface', 'voip', '{}', 'false'),
('504', 'tcp', 'citadel', 'citadel', 'other', '{}', 'true'),
('504', 'udp', 'citadel', 'citadel', 'other', '{}', 'true'),
('5044', 'tcp', 'logstash-beats', 'Logstash Beats input', 'monitoring', '{linux}', 'false'),
('505', 'tcp', 'mailbox-lm', 'mailbox-lm', 'email', '{}', 'true'),
('505', 'udp', 'mailbox-lm', 'mailbox-lm', 'email', '{}', 'true'),
('5055', 'tcp', 'overseerr', 'Overseerr / Jellyseerr request manager', 'media', '{}', 'false'),
('506', 'tcp', 'ohimsrv', 'ohimsrv', 'other', '{}', 'true'),
('506', 'udp', 'ohimsrv', 'ohimsrv', 'other', '{}', 'true'),
('5060', 'tcp', 'sip', 'Session Initiation Protocol', 'network', '{}', 'true'),
('5060', 'udp', 'sip', 'Session Initiation Protocol', 'voip', '{}', 'true'),
('5061', 'tcp', 'sip-tls', 'SIP over TLS', 'network', '{}', 'true'),
('507', 'tcp', 'crs', 'crs', 'other', '{}', 'true'),
('507', 'udp', 'crs', 'crs', 'other', '{}', 'true'),
('508', 'tcp', 'xvttp', 'xvttp', 'other', '{}', 'true'),
('508', 'udp', 'xvttp', 'xvttp', 'other', '{}', 'true'),
('5080', 'tcp', 'freeswitch-sip', 'FreeSWITCH external SIP profile', 'voip', '{}', 'false'),
('509', 'tcp', 'snare', 'snare', 'other', '{}', 'true'),
('509', 'udp', 'snare', 'snare', 'other', '{}', 'true'),
('510', 'tcp', 'fcp', 'FirstClass Protocol', 'other', '{}', 'true'),
('510', 'udp', 'fcp', 'FirstClass Protocol', 'other', '{}', 'true'),
('511', 'tcp', 'passgo', 'PassGo', 'other', '{}', 'true'),
('511', 'udp', 'passgo', 'PassGo', 'other', '{}', 'true'),
('512', 'tcp', 'rexec', 'Remote process execution', 'remote', '{linux}', 'true'),
('512', 'udp', 'comsat', 'comsat', 'other', '{}', 'true'),
('5120', 'tcp', 'idrac-vm', 'Dell iDRAC virtual media / KVM', 'remote', '{}', 'false'),
('513', 'tcp', 'rlogin', 'Remote login', 'remote', '{linux}', 'true'),
('513', 'udp', 'who', 'maintains data bases showing who''s logged in to machines on a local net and the load average of the machine', 'other', '{}', 'true'),
('514', 'tcp', 'syslog', 'Unix syslog', 'network', '{linux,network}', 'true'),
('514', 'udp', 'syslog', 'Unix syslog', 'network', '{linux,network}', 'true'),
('5140', 'udp', 'syslog-alt', 'Syslog (alternate, Graylog / Logstash)', 'monitoring', '{}', 'false'),
('51413', 'tcp', 'transmission', 'Transmission peer port', 'transfer', '{}', 'false'),
('515', 'tcp', 'lpd', 'Line Printer Daemon', 'linux', '{linux}', 'true'),
('515', 'udp', 'printer', 'Line Printer Daemon', 'printing', '{}', 'true'),
('516', 'tcp', 'videotex', 'videotex', 'other', '{}', 'true'),
('516', 'udp', 'videotex', 'videotex', 'other', '{}', 'true'),
('517', 'tcp', 'talk', 'like tenex link, but across machine - unfortunately, doesn''t use link protocol (this is actually just a rendezvous port from which a tcp connection is established)', 'messaging', '{}', 'true'),
('517', 'udp', 'talk', 'like tenex link, but across machine - unfortunately, doesn''t use link protocol (this is actually just a rendezvous port from which a tcp connection is established)', 'messaging', '{}', 'true'),
('5173', 'tcp', 'vite-dev', 'Vite dev server', 'web', '{}', 'false'),
('5174', 'tcp', 'vite-dev-alt', 'Vite dev server (alternate)', 'web', '{}', 'false'),
('518', 'tcp', 'ntalk', 'ntalk', 'messaging', '{}', 'true'),
('518', 'udp', 'ntalk', 'ntalk', 'messaging', '{}', 'true'),
('51820', 'tcp', 'wireguard', 'WireGuard VPN', 'security', '{}', 'false'),
('51820', 'udp', 'wireguard', 'WireGuard VPN', 'security', '{}', 'false'),
('51826', 'tcp', 'hap', 'HomeKit Accessory Protocol (bridge default)', 'smart-home', '{}', 'false'),
('51871', 'udp', 'cilium-wireguard', 'Cilium WireGuard encryption', 'container', '{}', 'false'),
('519', 'tcp', 'utime', 'unixtime', 'other', '{}', 'true'),
('519', 'udp', 'utime', 'unixtime', 'other', '{}', 'true'),
('52', 'tcp', 'xns-time', 'XNS Time Protocol', 'other', '{}', 'true'),
('52', 'udp', 'xns-time', 'XNS Time Protocol', 'other', '{}', 'true'),
('520', 'tcp', 'efs', 'extended file name server', 'other', '{}', 'true'),
('520', 'udp', 'rip', 'Routing Information Protocol', 'network', '{}', 'true'),
('5201', 'tcp', 'iperf3', 'iperf3 network testing', 'network', '{}', 'false'),
('5201', 'udp', 'iperf3', 'iperf3 network testing', 'network', '{}', 'false'),
('521', 'tcp', 'ripng', 'ripng', 'network', '{}', 'true'),
('521', 'udp', 'ripng', 'RIPng (IPv6)', 'network', '{}', 'true'),
('522', 'tcp', 'ulp', 'ULP', 'other', '{}', 'true'),
('522', 'udp', 'ulp', 'ULP', 'other', '{}', 'true'),
('5222', 'tcp', 'xmpp-client', 'XMPP client connections', 'messaging', '{}', 'true'),
('5223', 'tcp', 'apns', 'Apple Push Notification service / XMPP over TLS', 'messaging', '{}', 'false'),
('523', 'tcp', 'ibm-db2', 'IBM-DB2', 'other', '{}', 'true'),
('523', 'udp', 'ibm-db2', 'IBM-DB2', 'other', '{}', 'true'),
('524', 'tcp', 'ncp', 'NCP', 'other', '{}', 'true'),
('524', 'udp', 'ncp', 'NCP', 'other', '{}', 'true'),
('525', 'tcp', 'timed', 'timeserver', 'monitoring', '{}', 'true'),
('525', 'udp', 'timed', 'timeserver', 'monitoring', '{}', 'true'),
('526', 'tcp', 'tempo', 'newdate', 'other', '{}', 'true'),
('526', 'udp', 'tempo', 'newdate', 'other', '{}', 'true'),
('5269', 'tcp', 'xmpp-server', 'XMPP server federation', 'messaging', '{}', 'true'),
('527', 'tcp', 'stx', 'Stock IXChange', 'other', '{}', 'true'),
('527', 'udp', 'stx', 'Stock IXChange', 'other', '{}', 'true'),
('528', 'tcp', 'custix', 'Customer IXChange', 'other', '{}', 'true'),
('528', 'udp', 'custix', 'Customer IXChange', 'other', '{}', 'true'),
('5280', 'tcp', 'xmpp-bosh', 'XMPP BOSH (HTTP tunnelling)', 'messaging', '{}', 'false'),
('5281', 'tcp', 'xmpp-bosh-tls', 'XMPP BOSH over TLS', 'messaging', '{}', 'false'),
('52869', 'tcp', 'realtek-upnp', 'Realtek SDK miniigd UPnP', 'network', '{}', 'false'),
('529', 'tcp', 'irc-serv', 'IRC-SERV', 'messaging', '{}', 'true'),
('529', 'udp', 'irc-serv', 'IRC-SERV', 'messaging', '{}', 'true'),
('53', 'tcp', 'dns', 'Domain Name System', 'network', '{}', 'true'),
('53', 'udp', 'dns', 'Domain Name System', 'network', '{}', 'true'),
('530', 'tcp', 'courier', 'rpc', 'other', '{}', 'true'),
('530', 'udp', 'courier', 'rpc', 'other', '{}', 'true'),
('531', 'tcp', 'conference', 'chat', 'other', '{}', 'true'),
('531', 'udp', 'conference', 'chat', 'other', '{}', 'true'),
('532', 'tcp', 'netnews', 'readnews', 'other', '{}', 'true'),
('532', 'udp', 'netnews', 'readnews', 'other', '{}', 'true'),
('533', 'tcp', 'netwall', 'for emergency broadcasts', 'other', '{}', 'true'),
('533', 'udp', 'netwall', 'for emergency broadcasts', 'other', '{}', 'true'),
('5335', 'tcp', 'unbound-alt', 'Unbound DNS (Pi-hole upstream convention)', 'network', '{}', 'false'),
('534', 'tcp', 'windream', 'windream Admin', 'other', '{}', 'true'),
('534', 'udp', 'windream', 'windream Admin', 'other', '{}', 'true'),
('5349', 'tcp', 'stuns', 'STUN / TURN over TLS', 'network', '{}', 'true'),
('535', 'tcp', 'iiop', 'iiop', 'other', '{}', 'true'),
('535', 'udp', 'iiop', 'iiop', 'other', '{}', 'true'),
('5350', 'udp', 'nat-pmp-status', 'NAT-PMP status announcements', 'network', '{}', 'true'),
('5351', 'udp', 'nat-pmp', 'NAT Port Mapping Protocol / PCP', 'network', '{}', 'true'),
('5353', 'udp', 'mdns', 'Multicast DNS', 'network', '{}', 'false'),
('5355', 'tcp', 'llmnr', 'Link-Local Multicast Name Resolution', 'windows', '{windows}', 'true'),
('5355', 'udp', 'llmnr', 'Link-Local Multicast Name Resolution', 'network', '{windows}', 'false'),
('5357', 'tcp', 'wsdapi', 'Web Services for Devices (WSD printers / scanners)', 'printing', '{windows}', 'true'),
('5358', 'tcp', 'wsdapi-s', 'Web Services for Devices over TLS', 'printing', '{windows}', 'true'),
('536', 'tcp', 'opalis-rdv', 'opalis-rdv', 'other', '{}', 'true'),
('536', 'udp', 'opalis-rdv', 'opalis-rdv', 'other', '{}', 'true'),
('537', 'tcp', 'nmsp', 'Networked Media Streaming Protocol', 'other', '{}', 'true'),
('537', 'udp', 'nmsp', 'Networked Media Streaming Protocol', 'other', '{}', 'true'),
('538', 'tcp', 'gdomap', 'gdomap', 'other', '{}', 'true'),
('538', 'udp', 'gdomap', 'gdomap', 'other', '{}', 'true'),
('5380', 'tcp', 'technitium-dns', 'Technitium DNS web UI', 'network', '{}', 'false'),
('539', 'tcp', 'apertus-ldp', 'Apertus Technologies Load Determination', 'other', '{}', 'true'),
('539', 'udp', 'apertus-ldp', 'Apertus Technologies Load Determination', 'other', '{}', 'true'),
('54', 'tcp', 'xns-ch', 'XNS Clearinghouse', 'other', '{}', 'true'),
('54', 'udp', 'xns-ch', 'XNS Clearinghouse', 'other', '{}', 'true'),
('540', 'tcp', 'uucp', 'uucpd', 'email', '{}', 'true'),
('540', 'udp', 'uucp', 'uucpd', 'email', '{}', 'true'),
('5404', 'udp', 'corosync-mcast', 'Corosync multicast', 'virtualization', '{}', 'false'),
('5405', 'udp', 'corosync', 'Proxmox cluster / Corosync heartbeat', 'virtualization', '{}', 'false'),
('5406', 'udp', 'corosync-alt', 'Corosync (alternate)', 'virtualization', '{}', 'false'),
('541', 'tcp', 'fortinet-fgfm', 'FortiManager / FortiGate management', 'security', '{}', 'false'),
('541', 'udp', 'uucp-rlogin', 'uucp-rlogin', 'email', '{}', 'true'),
('542', 'tcp', 'commerce', 'commerce', 'other', '{}', 'true'),
('542', 'udp', 'commerce', 'commerce', 'other', '{}', 'true'),
('543', 'tcp', 'klogin', 'klogin', 'other', '{}', 'true'),
('543', 'udp', 'klogin', 'klogin', 'other', '{}', 'true'),
('5431', 'tcp', 'park-agent', 'UPnP (Broadcom routers)', 'network', '{}', 'false'),
('5432', 'tcp', 'postgresql', 'PostgreSQL', 'database', '{linux,windows}', 'true'),
('5433', 'tcp', 'postgresql-alt', 'PostgreSQL (alternate / second cluster)', 'database', '{}', 'false'),
('5434', 'tcp', 'postgresql-alt2', 'PostgreSQL (alternate)', 'database', '{}', 'false'),
('544', 'tcp', 'kshell', 'krcmd', 'other', '{}', 'true'),
('544', 'udp', 'kshell', 'krcmd', 'other', '{}', 'true'),
('545', 'tcp', 'appleqtcsrvr', 'appleqtcsrvr', 'other', '{}', 'true'),
('545', 'udp', 'appleqtcsrvr', 'appleqtcsrvr', 'other', '{}', 'true'),
('546', 'tcp', 'dhcpv6-client', 'DHCPv6 Client', 'network', '{}', 'true'),
('546', 'udp', 'dhcpv6-client', 'DHCPv6 client', 'network', '{}', 'true'),
('547', 'tcp', 'dhcpv6-server', 'DHCPv6 Server', 'network', '{}', 'true'),
('547', 'udp', 'dhcpv6-server', 'DHCPv6 server', 'network', '{}', 'true'),
('5473', 'tcp', 'calico-typha', 'Calico Typha', 'container', '{}', 'false'),
('548', 'tcp', 'afp', 'Apple Filing Protocol', 'transfer', '{macos}', 'true'),
('548', 'udp', 'afpovertcp', 'Apple Filing Protocol', 'storage', '{macos}', 'true'),
('5480', 'tcp', 'vami', 'VMware appliance management (VAMI)', 'virtualization', '{}', 'false'),
('549', 'tcp', 'idfp', 'IDFP', 'other', '{}', 'true'),
('549', 'udp', 'idfp', 'IDFP', 'other', '{}', 'true'),
('54925', 'udp', 'brother-scankey', 'Brother scan-key notification', 'printing', '{}', 'false'),
('55', 'tcp', 'isi-gl', 'ISI Graphics Language', 'other', '{}', 'true'),
('55', 'udp', 'isi-gl', 'ISI Graphics Language', 'other', '{}', 'true'),
('550', 'tcp', 'new-rwho', 'new-who', 'other', '{}', 'true'),
('550', 'udp', 'new-rwho', 'new-who', 'other', '{}', 'true'),
('55000', 'tcp', 'wazuh-api', 'Wazuh API', 'security', '{}', 'false'),
('551', 'tcp', 'cybercash', 'cybercash', 'other', '{}', 'true'),
('551', 'udp', 'cybercash', 'cybercash', 'other', '{}', 'true'),
('5514', 'tcp', 'syslog-alt-tcp', 'Syslog (alternate, TCP)', 'monitoring', '{}', 'false'),
('5514', 'udp', 'unifi-syslog', 'UniFi remote syslog', 'network', '{}', 'false'),
('552', 'tcp', 'devshr-nts', 'DeviceShare', 'other', '{}', 'true'),
('552', 'udp', 'devshr-nts', 'DeviceShare', 'other', '{}', 'true'),
('553', 'tcp', 'pirp', 'pirp', 'other', '{}', 'true'),
('553', 'udp', 'pirp', 'pirp', 'other', '{}', 'true'),
('554', 'tcp', 'rtsp', 'Real Time Streaming Protocol', 'network', '{iot}', 'true'),
('554', 'udp', 'rtsp', 'Real Time Streaming Protocol', 'camera', '{}', 'true'),
('5540', 'udp', 'matter', 'Matter smart-home protocol (operational)', 'smart-home', '{}', 'false'),
('55443', 'tcp', 'yeelight', 'Yeelight LAN control', 'smart-home', '{}', 'false'),
('555', 'tcp', 'dsf', 'dsf', 'other', '{}', 'true'),
('555', 'udp', 'dsf', 'dsf', 'other', '{}', 'true'),
('5552', 'tcp', 'rabbitmq-stream', 'RabbitMQ streams', 'messaging', '{}', 'false'),
('5555', 'tcp', 'adb', 'Android Debug Bridge over TCP', 'media', '{}', 'false'),
('5556', 'tcp', 'dex', 'Dex OIDC identity provider', 'security', '{linux}', 'false'),
('556', 'tcp', 'remotefs', 'rfs server', 'other', '{}', 'true'),
('556', 'udp', 'remotefs', 'rfs server', 'other', '{}', 'true'),
('55679', 'tcp', 'otel-zpages', 'OpenTelemetry collector zPages', 'monitoring', '{}', 'false'),
('5568', 'udp', 'sacn', 'Streaming ACN (E1.31) lighting control', 'smart-home', '{}', 'true'),
('557', 'tcp', 'openvms-sysipc', 'openvms-sysipc', 'other', '{}', 'true'),
('557', 'udp', 'openvms-sysipc', 'openvms-sysipc', 'other', '{}', 'true'),
('5577', 'tcp', 'magichome', 'MagicHome LED controller', 'smart-home', '{}', 'false'),
('558', 'tcp', 'sdnskmp', 'SDNSKMP', 'other', '{}', 'true'),
('558', 'udp', 'sdnskmp', 'SDNSKMP', 'other', '{}', 'true'),
('5580', 'tcp', 'matter-server', 'Home Assistant Matter Server WebSocket', 'smart-home', '{}', 'false'),
('559', 'tcp', 'teedtap', 'TEEDTAP', 'other', '{}', 'true'),
('559', 'udp', 'teedtap', 'TEEDTAP', 'other', '{}', 'true'),
('56', 'tcp', 'xns-auth', 'XNS Authentication', 'other', '{}', 'true'),
('56', 'udp', 'xns-auth', 'XNS Authentication', 'other', '{}', 'true'),
('560', 'tcp', 'rmonitor', 'rmonitord', 'other', '{}', 'true'),
('560', 'udp', 'rmonitor', 'rmonitord', 'other', '{}', 'true'),
('5601', 'tcp', 'kibana', 'Kibana web UI', 'monitoring', '{linux}', 'false'),
('561', 'tcp', 'monitor', 'monitor', 'other', '{}', 'true'),
('561', 'udp', 'monitor', 'monitor', 'other', '{}', 'true'),
('562', 'tcp', 'chshell', 'chcmd', 'other', '{}', 'true'),
('562', 'udp', 'chshell', 'chcmd', 'other', '{}', 'true'),
('563', 'tcp', 'nntps', 'nntp protocol over TLS/SSL (was snntp)', 'messaging', '{}', 'true'),
('563', 'udp', 'nntps', 'nntp protocol over TLS/SSL (was snntp)', 'messaging', '{}', 'true'),
('564', 'tcp', '9pfs', 'plan 9 file service', 'other', '{}', 'true'),
('564', 'udp', '9pfs', 'plan 9 file service', 'other', '{}', 'true'),
('565', 'tcp', 'whoami', 'whoami', 'other', '{}', 'true'),
('565', 'udp', 'whoami', 'whoami', 'other', '{}', 'true'),
('566', 'tcp', 'streettalk', 'streettalk', 'other', '{}', 'true'),
('566', 'udp', 'streettalk', 'streettalk', 'other', '{}', 'true'),
('5665', 'tcp', 'icinga2', 'Icinga 2 API', 'monitoring', '{}', 'false'),
('5666', 'tcp', 'nrpe', 'Nagios NRPE agent', 'monitoring', '{}', 'true'),
('5667', 'tcp', 'nsca', 'Nagios NSCA', 'monitoring', '{}', 'false'),
('567', 'tcp', 'banyan-rpc', 'banyan-rpc', 'other', '{}', 'true'),
('567', 'udp', 'banyan-rpc', 'banyan-rpc', 'other', '{}', 'true'),
('56700', 'udp', 'lifx', 'LIFX LAN protocol', 'smart-home', '{}', 'false'),
('5671', 'tcp', 'amqps', 'AMQP over TLS (RabbitMQ)', 'messaging', '{linux}', 'true'),
('5672', 'tcp', 'amqp', 'RabbitMQ AMQP', 'messaging', '{linux}', 'true'),
('5678', 'tcp', 'n8n', 'n8n workflow automation', 'devops', '{}', 'false'),
('5678', 'udp', 'mikrotik-mndp', 'MikroTik Neighbor Discovery', 'network', '{}', 'false'),
('568', 'tcp', 'ms-shuttle', 'microsoft shuttle', 'windows', '{}', 'true'),
('568', 'udp', 'ms-shuttle', 'microsoft shuttle', 'windows', '{}', 'true'),
('5683', 'udp', 'coap', 'Constrained Application Protocol (CoAP)', 'iot', '{}', 'true'),
('5684', 'udp', 'coaps', 'CoAP over DTLS', 'iot', '{}', 'true'),
('569', 'tcp', 'ms-rome', 'microsoft rome', 'windows', '{}', 'true'),
('569', 'udp', 'ms-rome', 'microsoft rome', 'windows', '{}', 'true'),
('570', 'tcp', 'meter', 'demon', 'other', '{}', 'true'),
('570', 'udp', 'meter', 'demon', 'other', '{}', 'true'),
('571', 'tcp', 'meter', 'udemon', 'other', '{}', 'true'),
('571', 'udp', 'meter', 'udemon', 'other', '{}', 'true'),
('572', 'tcp', 'sonar', 'sonar', 'other', '{}', 'true'),
('572', 'udp', 'sonar', 'sonar', 'other', '{}', 'true'),
('5722', 'tcp', 'dfsr', 'DFS Replication RPC', 'windows', '{windows}', 'true'),
('573', 'tcp', 'banyan-vip', 'banyan-vip', 'other', '{}', 'true'),
('573', 'udp', 'banyan-vip', 'banyan-vip', 'other', '{}', 'true'),
('574', 'tcp', 'ftp-agent', 'FTP Software Agent System', 'transfer', '{}', 'true'),
('574', 'udp', 'ftp-agent', 'FTP Software Agent System', 'transfer', '{}', 'true'),
('575', 'tcp', 'vemmi', 'VEMMI', 'other', '{}', 'true'),
('575', 'udp', 'vemmi', 'VEMMI', 'other', '{}', 'true'),
('576', 'tcp', 'ipcd', 'ipcd', 'other', '{}', 'true'),
('576', 'udp', 'ipcd', 'ipcd', 'other', '{}', 'true'),
('57621', 'udp', 'spotify-lan', 'Spotify LAN peer discovery', 'media', '{}', 'false'),
('577', 'tcp', 'vnas', 'vnas', 'other', '{}', 'true'),
('577', 'udp', 'vnas', 'vnas', 'other', '{}', 'true'),
('578', 'tcp', 'ipdd', 'ipdd', 'other', '{}', 'true'),
('578', 'udp', 'ipdd', 'ipdd', 'other', '{}', 'true'),
('579', 'tcp', 'decbsrv', 'decbsrv', 'other', '{}', 'true'),
('579', 'udp', 'decbsrv', 'decbsrv', 'other', '{}', 'true'),
('58', 'tcp', 'xns-mail', 'XNS Mail', 'other', '{}', 'true'),
('58', 'udp', 'xns-mail', 'XNS Mail', 'other', '{}', 'true'),
('580', 'tcp', 'sntp-heartbeat', 'SNTP HEARTBEAT', 'other', '{}', 'true'),
('580', 'udp', 'sntp-heartbeat', 'SNTP HEARTBEAT', 'other', '{}', 'true'),
('5800', 'tcp', 'vnc-http', 'VNC over HTTP (Java viewer)', 'remote', '{}', 'false'),
('581', 'tcp', 'bdp', 'Bundle Discovery Protocol', 'other', '{}', 'true'),
('581', 'udp', 'bdp', 'Bundle Discovery Protocol', 'other', '{}', 'true'),
('582', 'tcp', 'scc-security', 'SCC Security', 'other', '{}', 'true'),
('582', 'udp', 'scc-security', 'SCC Security', 'other', '{}', 'true'),
('583', 'tcp', 'philips-vc', 'Philips Video-Conferencing', 'other', '{}', 'true'),
('583', 'udp', 'philips-vc', 'Philips Video-Conferencing', 'other', '{}', 'true'),
('584', 'tcp', 'keyserver', 'Key Server', 'other', '{}', 'true'),
('584', 'udp', 'keyserver', 'Key Server', 'other', '{}', 'true'),
('586', 'tcp', 'password-chg', 'Password Change', 'other', '{}', 'true'),
('586', 'udp', 'password-chg', 'Password Change', 'other', '{}', 'true'),
('587', 'tcp', 'submission', 'Email message submission (STARTTLS)', 'email', '{}', 'true'),
('587', 'udp', 'submission', 'Message Submission', 'email', '{}', 'true'),
('588', 'tcp', 'cal', 'CAL', 'other', '{}', 'true'),
('588', 'udp', 'cal', 'CAL', 'other', '{}', 'true'),
('589', 'tcp', 'eyelink', 'EyeLink', 'other', '{}', 'true'),
('589', 'udp', 'eyelink', 'EyeLink', 'other', '{}', 'true'),
('590', 'tcp', 'tns-cml', 'TNS CML', 'other', '{}', 'true'),
('590', 'udp', 'tns-cml', 'TNS CML', 'other', '{}', 'true'),
('5900', 'tcp', 'vnc', 'Virtual Network Computing', 'remote', '{}', 'true'),
('5901', 'tcp', 'vnc-1', 'VNC display :1', 'remote', '{}', 'true'),
('5902', 'tcp', 'vnc-2', 'VNC display :2', 'remote', '{}', 'false'),
('5903', 'tcp', 'vnc-3', 'VNC display :3', 'remote', '{}', 'false'),
('591', 'tcp', 'http-alt', 'FileMaker, Inc. - HTTP Alternate (see Port 80)', 'web', '{}', 'true'),
('591', 'udp', 'http-alt', 'FileMaker, Inc. - HTTP Alternate (see Port 80)', 'web', '{}', 'true'),
('592', 'tcp', 'eudora-set', 'Eudora Set', 'other', '{}', 'true'),
('592', 'udp', 'eudora-set', 'Eudora Set', 'other', '{}', 'true'),
('593', 'tcp', 'http-rpc-epmap', 'RPC over HTTP endpoint mapper', 'windows', '{windows}', 'true'),
('593', 'udp', 'http-rpc-epmap', 'HTTP RPC Ep Map', 'web', '{}', 'true'),
('5930', 'tcp', 'spice', 'SPICE remote display', 'virtualization', '{}', 'false'),
('5938', 'tcp', 'teamviewer', 'TeamViewer', 'remote', '{}', 'false'),
('5938', 'udp', 'teamviewer', 'TeamViewer', 'remote', '{}', 'false'),
('594', 'tcp', 'tpip', 'TPIP', 'other', '{}', 'true'),
('594', 'udp', 'tpip', 'TPIP', 'other', '{}', 'true'),
('595', 'tcp', 'cab-protocol', 'CAB Protocol', 'other', '{}', 'true'),
('595', 'udp', 'cab-protocol', 'CAB Protocol', 'other', '{}', 'true'),
('596', 'tcp', 'smsd', 'SMSD', 'other', '{}', 'true'),
('596', 'udp', 'smsd', 'SMSD', 'other', '{}', 'true'),
('597', 'tcp', 'ptcnameservice', 'PTC Name Service', 'other', '{}', 'true'),
('597', 'udp', 'ptcnameservice', 'PTC Name Service', 'other', '{}', 'true'),
('598', 'tcp', 'sco-websrvrmg3', 'SCO Web Server Manager 3', 'other', '{}', 'true'),
('598', 'udp', 'sco-websrvrmg3', 'SCO Web Server Manager 3', 'other', '{}', 'true'),
('5984', 'tcp', 'couchdb', 'Apache CouchDB', 'database', '{}', 'false'),
('5985', 'tcp', 'winrm-http', 'Windows Remote Management (HTTP)', 'windows', '{windows}', 'true'),
('5986', 'tcp', 'winrm-https', 'Windows Remote Management (HTTPS)', 'windows', '{windows}', 'true'),
('5988', 'tcp', 'wbem-http', 'WBEM CIM-XML over HTTP (ESXi, storage arrays)', 'remote', '{}', 'true'),
('5989', 'tcp', 'wbem-https', 'WBEM CIM-XML over HTTPS', 'remote', '{}', 'true'),
('599', 'tcp', 'acp', 'Aeolon Core Protocol', 'other', '{}', 'true'),
('599', 'udp', 'acp', 'Aeolon Core Protocol', 'other', '{}', 'true'),
('600', 'tcp', 'ipcserver', 'Sun IPC server', 'other', '{}', 'true'),
('600', 'udp', 'ipcserver', 'Sun IPC server', 'other', '{}', 'true'),
('6000', 'tcp', 'x11', 'X Window System', 'linux', '{linux}', 'true'),
('601', 'tcp', 'syslog-conn', 'Reliable Syslog Service', 'monitoring', '{}', 'true'),
('601', 'udp', 'syslog-conn', 'Reliable Syslog Service', 'monitoring', '{}', 'true'),
('602', 'tcp', 'xmlrpc-beep', 'XML-RPC over BEEP', 'other', '{}', 'true'),
('602', 'udp', 'xmlrpc-beep', 'XML-RPC over BEEP', 'other', '{}', 'true'),
('603', 'tcp', 'idxp', 'IDXP', 'other', '{}', 'true'),
('603', 'udp', 'idxp', 'IDXP', 'other', '{}', 'true'),
('604', 'tcp', 'tunnel', 'TUNNEL', 'other', '{}', 'true'),
('604', 'udp', 'tunnel', 'TUNNEL', 'other', '{}', 'true'),
('605', 'tcp', 'soap-beep', 'SOAP over BEEP', 'other', '{}', 'true'),
('605', 'udp', 'soap-beep', 'SOAP over BEEP', 'other', '{}', 'true'),
('6052', 'tcp', 'esphome-dashboard', 'ESPHome dashboard', 'smart-home', '{}', 'false'),
('6053', 'tcp', 'esphome-api', 'ESPHome native API', 'smart-home', '{}', 'false'),
('606', 'tcp', 'urm', 'Cray Unified Resource Manager', 'other', '{}', 'true'),
('606', 'udp', 'urm', 'Cray Unified Resource Manager', 'other', '{}', 'true'),
('607', 'tcp', 'nqs', 'nqs', 'other', '{}', 'true'),
('607', 'udp', 'nqs', 'nqs', 'other', '{}', 'true'),
('608', 'tcp', 'sift-uft', 'Sender-Initiated/Unsolicited File Transfer', 'other', '{}', 'true'),
('608', 'udp', 'sift-uft', 'Sender-Initiated/Unsolicited File Transfer', 'other', '{}', 'true'),
('6080', 'tcp', 'novnc', 'noVNC websockify', 'virtualization', '{}', 'false'),
('6081', 'udp', 'geneve', 'Generic Network Virtualization Encapsulation', 'network', '{}', 'true'),
('609', 'tcp', 'npmp-trap', 'npmp-trap', 'other', '{}', 'true'),
('609', 'udp', 'npmp-trap', 'npmp-trap', 'other', '{}', 'true'),
('610', 'tcp', 'npmp-local', 'npmp-local', 'other', '{}', 'true'),
('610', 'udp', 'npmp-local', 'npmp-local', 'other', '{}', 'true'),
('611', 'tcp', 'npmp-gui', 'npmp-gui', 'other', '{}', 'true'),
('611', 'udp', 'npmp-gui', 'npmp-gui', 'other', '{}', 'true'),
('6112', 'tcp', 'battlenet', 'Blizzard Battle.net', 'gaming', '{}', 'false'),
('612', 'tcp', 'hmmp-ind', 'HMMP Indication', 'other', '{}', 'true'),
('612', 'udp', 'hmmp-ind', 'HMMP Indication', 'other', '{}', 'true'),
('61208', 'tcp', 'glances', 'Glances web UI', 'monitoring', '{}', 'false'),
('6123', 'tcp', 'flink-rpc', 'Apache Flink JobManager RPC', 'devops', '{}', 'false'),
('613', 'tcp', 'hmmp-op', 'HMMP Operation', 'other', '{}', 'true'),
('613', 'udp', 'hmmp-op', 'HMMP Operation', 'other', '{}', 'true'),
('614', 'tcp', 'sshell', 'SSLshell', 'remote', '{}', 'true'),
('614', 'udp', 'sshell', 'SSLshell', 'remote', '{}', 'true'),
('615', 'tcp', 'sco-inetmgr', 'Internet Configuration Manager', 'other', '{}', 'true'),
('615', 'udp', 'sco-inetmgr', 'Internet Configuration Manager', 'other', '{}', 'true'),
('616', 'tcp', 'sco-sysmgr', 'SCO System Administration Server', 'other', '{}', 'true'),
('616', 'udp', 'sco-sysmgr', 'SCO System Administration Server', 'other', '{}', 'true'),
('61613', 'tcp', 'stomp', 'STOMP (ActiveMQ / Artemis)', 'messaging', '{}', 'false'),
('61614', 'tcp', 'stomp-ws', 'STOMP over WebSocket', 'messaging', '{}', 'false'),
('61616', 'tcp', 'activemq', 'Apache ActiveMQ broker', 'messaging', '{linux}', 'false'),
('617', 'tcp', 'sco-dtmgr', 'SCO Desktop Administration Server', 'other', '{}', 'true'),
('617', 'udp', 'sco-dtmgr', 'SCO Desktop Administration Server', 'other', '{}', 'true'),
('618', 'tcp', 'dei-icda', 'DEI-ICDA', 'other', '{}', 'true'),
('618', 'udp', 'dei-icda', 'DEI-ICDA', 'other', '{}', 'true'),
('619', 'tcp', 'compaq-evm', 'Compaq EVM', 'other', '{}', 'true'),
('619', 'udp', 'compaq-evm', 'Compaq EVM', 'other', '{}', 'true'),
('62', 'tcp', 'acas', 'ACA Services', 'other', '{}', 'true'),
('62', 'udp', 'acas', 'ACA Services', 'other', '{}', 'true'),
('620', 'tcp', 'sco-websrvrmgr', 'SCO WebServer Manager', 'other', '{}', 'true'),
('620', 'udp', 'sco-websrvrmgr', 'SCO WebServer Manager', 'other', '{}', 'true'),
('62078', 'tcp', 'iphone-sync', 'Apple lockdownd (iPhone / iPad Wi-Fi sync)', 'remote', '{}', 'false'),
('621', 'tcp', 'escp-ip', 'ESCP', 'other', '{}', 'true'),
('621', 'udp', 'escp-ip', 'ESCP', 'other', '{}', 'true'),
('622', 'tcp', 'collaborator', 'Collaborator', 'other', '{}', 'true'),
('622', 'udp', 'collaborator', 'Collaborator', 'other', '{}', 'true'),
('6222', 'tcp', 'nats-cluster', 'NATS cluster routing port', 'messaging', '{linux}', 'false'),
('623', 'tcp', 'ipmi-tcp', 'IPMI / BMC (TCP, Intel AMT / vendor)', 'remote', '{}', 'false'),
('623', 'udp', 'asf-rmcp', 'IPMI over LAN (BMC, iDRAC, iLO)', 'remote', '{}', 'true'),
('624', 'tcp', 'cryptoadmin', 'Crypto Admin', 'other', '{}', 'true'),
('624', 'udp', 'cryptoadmin', 'Crypto Admin', 'other', '{}', 'true'),
('625', 'tcp', 'dec-dlm', 'DEC DLM IANA assigned this well-formed service name as a replacement for "dec_dlm".', 'other', '{}', 'true'),
('625', 'udp', 'dec-dlm', 'DEC DLM IANA assigned this well-formed service name as a replacement for "dec_dlm".', 'other', '{}', 'true'),
('626', 'tcp', 'asia', 'ASIA', 'other', '{}', 'true'),
('626', 'udp', 'asia', 'ASIA', 'other', '{}', 'true'),
('627', 'tcp', 'passgo-tivoli', 'PassGo Tivoli', 'other', '{}', 'true'),
('627', 'udp', 'passgo-tivoli', 'PassGo Tivoli', 'other', '{}', 'true'),
('628', 'tcp', 'qmqp', 'QMQP', 'other', '{}', 'true'),
('628', 'udp', 'qmqp', 'QMQP', 'other', '{}', 'true'),
('629', 'tcp', '3com-amp3', '3Com AMP3', 'other', '{}', 'true'),
('629', 'udp', '3com-amp3', '3Com AMP3', 'other', '{}', 'true'),
('63', 'tcp', 'whoispp', 'whois++ IANA assigned this well-formed service name as a replacement for "whois++".', 'other', '{}', 'true'),
('63', 'udp', 'whoispp', 'whois++ IANA assigned this well-formed service name as a replacement for "whois++".', 'other', '{}', 'true'),
('630', 'tcp', 'rda', 'RDA', 'other', '{}', 'true'),
('630', 'udp', 'rda', 'RDA', 'other', '{}', 'true'),
('631', 'tcp', 'ipp', 'Internet Printing Protocol (CUPS)', 'linux', '{linux,macos}', 'true'),
('631', 'udp', 'ipp', 'Internet Printing Protocol browsing', 'printing', '{}', 'true'),
('632', 'tcp', 'bmpp', 'bmpp', 'other', '{}', 'true'),
('632', 'udp', 'bmpp', 'bmpp', 'other', '{}', 'true'),
('633', 'tcp', 'servstat', 'Service Status update (Sterling Software)', 'other', '{}', 'true'),
('633', 'udp', 'servstat', 'Service Status update (Sterling Software)', 'other', '{}', 'true'),
('6333', 'tcp', 'qdrant', 'Qdrant vector database HTTP API', 'database', '{linux}', 'false'),
('6334', 'tcp', 'qdrant-grpc', 'Qdrant gRPC', 'database', '{}', 'false'),
('634', 'tcp', 'ginad', 'ginad', 'other', '{}', 'true'),
('634', 'udp', 'ginad', 'ginad', 'other', '{}', 'true'),
('6343', 'udp', 'sflow', 'sFlow traffic sampling', 'network', '{}', 'true'),
('635', 'tcp', 'rlzdbase', 'RLZ DBase', 'other', '{}', 'true'),
('635', 'udp', 'rlzdbase', 'RLZ DBase', 'other', '{}', 'true'),
('636', 'tcp', 'ldaps', 'LDAP over TLS/SSL', 'windows', '{windows,linux}', 'true'),
('636', 'udp', 'ldaps', 'ldap protocol over TLS/SSL (was sldap)', 'security', '{}', 'true'),
('637', 'tcp', 'lanserver', 'lanserver', 'other', '{}', 'true'),
('637', 'udp', 'lanserver', 'lanserver', 'other', '{}', 'true'),
('6379', 'tcp', 'redis', 'Redis in-memory data store', 'database', '{linux}', 'true'),
('638', 'tcp', 'mcns-sec', 'mcns-sec', 'other', '{}', 'true'),
('638', 'udp', 'mcns-sec', 'mcns-sec', 'other', '{}', 'true'),
('6380', 'tcp', 'redis-tls', 'Redis over TLS', 'database', '{linux}', 'false'),
('639', 'tcp', 'msdp', 'MSDP', 'other', '{}', 'true'),
('639', 'udp', 'msdp', 'MSDP', 'other', '{}', 'true'),
('64', 'tcp', 'covia', 'Communications Integrator (CI)', 'other', '{}', 'true'),
('64', 'udp', 'covia', 'Communications Integrator (CI)', 'other', '{}', 'true'),
('640', 'tcp', 'entrust-sps', 'entrust-sps', 'other', '{}', 'true'),
('640', 'udp', 'entrust-sps', 'entrust-sps', 'other', '{}', 'true'),
('641', 'tcp', 'repcmd', 'repcmd', 'other', '{}', 'true'),
('641', 'udp', 'repcmd', 'repcmd', 'other', '{}', 'true'),
('642', 'tcp', 'esro-emsdp', 'ESRO-EMSDP V1.3', 'other', '{}', 'true'),
('642', 'udp', 'esro-emsdp', 'ESRO-EMSDP V1.3', 'other', '{}', 'true'),
('643', 'tcp', 'sanity', 'SANity', 'other', '{}', 'true'),
('643', 'udp', 'sanity', 'SANity', 'other', '{}', 'true'),
('6432', 'tcp', 'pgbouncer', 'PgBouncer', 'database', '{}', 'false'),
('644', 'tcp', 'dwr', 'dwr', 'other', '{}', 'true'),
('644', 'udp', 'dwr', 'dwr', 'other', '{}', 'true'),
('6443', 'tcp', 'k8s-api', 'Kubernetes API server', 'container', '{linux}', 'false'),
('645', 'tcp', 'pssc', 'PSSC', 'other', '{}', 'true'),
('645', 'udp', 'pssc', 'PSSC', 'other', '{}', 'true'),
('6454', 'udp', 'art-net', 'Art-Net lighting control', 'smart-home', '{}', 'false'),
('646', 'tcp', 'ldp', 'MPLS Label Distribution Protocol', 'network', '{}', 'true'),
('646', 'udp', 'ldp', 'MPLS Label Distribution Protocol discovery', 'network', '{}', 'true'),
('6466', 'tcp', 'android-tv-remote', 'Android TV remote control v2', 'media', '{}', 'false'),
('6467', 'tcp', 'android-tv-pairing', 'Android TV remote pairing', 'media', '{}', 'false'),
('647', 'tcp', 'dhcp-failover', 'DHCP Failover', 'network', '{}', 'true'),
('647', 'udp', 'dhcp-failover', 'DHCP Failover', 'network', '{}', 'true'),
('64738', 'tcp', 'mumble', 'Mumble voice chat', 'voip', '{}', 'false'),
('64738', 'udp', 'mumble', 'Mumble voice chat', 'voip', '{}', 'false'),
('648', 'tcp', 'rrp', 'Registry Registrar Protocol (RRP)', 'other', '{}', 'true'),
('648', 'udp', 'rrp', 'Registry Registrar Protocol (RRP)', 'other', '{}', 'true'),
('649', 'tcp', 'cadview-3d', 'Cadview-3d - streaming 3d models over the internet', 'other', '{}', 'true'),
('649', 'udp', 'cadview-3d', 'Cadview-3d - streaming 3d models over the internet', 'other', '{}', 'true'),
('65', 'tcp', 'tacacs-ds', 'TACACS-Database Service', 'security', '{}', 'true'),
('65', 'udp', 'tacacs-ds', 'TACACS-Database Service', 'security', '{}', 'true'),
('650', 'tcp', 'obex', 'OBEX', 'other', '{}', 'true'),
('650', 'udp', 'obex', 'OBEX', 'other', '{}', 'true'),
('651', 'tcp', 'ieee-mms', 'IEEE MMS', 'other', '{}', 'true'),
('651', 'udp', 'ieee-mms', 'IEEE MMS', 'other', '{}', 'true'),
('6514', 'tcp', 'syslog-tls', 'Syslog over TLS', 'network', '{linux,network}', 'true'),
('6514', 'udp', 'syslog-dtls', 'Syslog over DTLS', 'monitoring', '{}', 'true'),
('652', 'tcp', 'hello-port', 'HELLO_PORT', 'other', '{}', 'true'),
('652', 'udp', 'hello-port', 'HELLO_PORT', 'other', '{}', 'true'),
('653', 'tcp', 'repscmd', 'RepCmd', 'other', '{}', 'true'),
('653', 'udp', 'repscmd', 'RepCmd', 'other', '{}', 'true'),
('654', 'tcp', 'aodv', 'AODV', 'other', '{}', 'true'),
('654', 'udp', 'aodv', 'AODV', 'other', '{}', 'true'),
('655', 'tcp', 'tinc', 'tinc VPN', 'remote', '{}', 'false'),
('655', 'udp', 'tinc', 'tinc VPN', 'remote', '{}', 'false'),
('656', 'tcp', 'spmp', 'SPMP', 'other', '{}', 'true'),
('656', 'udp', 'spmp', 'SPMP', 'other', '{}', 'true'),
('6566', 'tcp', 'sane-port', 'SANE network scanner daemon', 'printing', '{}', 'true'),
('6568', 'tcp', 'anydesk-alt', 'AnyDesk (alternate)', 'remote', '{}', 'false'),
('657', 'tcp', 'rmc', 'RMC', 'other', '{}', 'true'),
('657', 'udp', 'rmc', 'RMC', 'other', '{}', 'true'),
('658', 'tcp', 'tenfold', 'TenFold', 'other', '{}', 'true'),
('658', 'udp', 'tenfold', 'TenFold', 'other', '{}', 'true'),
('66', 'tcp', 'sql-net', 'Oracle SQL*NET IANA assigned this well-formed service name as a replacement for "sql*net".', 'database', '{}', 'true'),
('66', 'udp', 'sql-net', 'Oracle SQL*NET IANA assigned this well-formed service name as a replacement for "sql*net".', 'database', '{}', 'true'),
('660', 'tcp', 'mac-srvr-admin', 'MacOS Server Admin', 'other', '{}', 'true'),
('660', 'udp', 'mac-srvr-admin', 'MacOS Server Admin', 'other', '{}', 'true'),
('6600', 'tcp', 'mpd', 'Music Player Daemon', 'media', '{}', 'false'),
('6602', 'tcp', 'ms-wsd', 'Windows Server Discovery (WSSD)', 'windows', '{windows}', 'false'),
('661', 'tcp', 'hap', 'HAP', 'other', '{}', 'true'),
('661', 'udp', 'hap', 'HAP', 'other', '{}', 'true'),
('662', 'tcp', 'pftp', 'PFTP', 'transfer', '{}', 'true'),
('662', 'udp', 'pftp', 'PFTP', 'transfer', '{}', 'true'),
('663', 'tcp', 'purenoise', 'PureNoise', 'other', '{}', 'true'),
('663', 'udp', 'purenoise', 'PureNoise', 'other', '{}', 'true'),
('6638', 'tcp', 'zigbee-coordinator', 'Zigbee network coordinator (serial over TCP)', 'smart-home', '{}', 'false'),
('664', 'tcp', 'asf-secure-rmcp', 'ASF secure RMCP / Intel AMT', 'remote', '{}', 'true'),
('664', 'udp', 'asf-secure-rmcp', 'ASF Secure Remote Management and Control Protocol', 'other', '{}', 'true'),
('665', 'tcp', 'sun-dr', 'Sun DR', 'other', '{}', 'true'),
('665', 'udp', 'sun-dr', 'Sun DR', 'other', '{}', 'true'),
('6650', 'tcp', 'pulsar', 'Apache Pulsar broker service', 'messaging', '{linux}', 'true'),
('666', 'tcp', 'mdqs', 'mdqs', 'other', '{}', 'true'),
('666', 'udp', 'mdqs', 'mdqs', 'other', '{}', 'true'),
('6666', 'udp', 'tuya-discovery', 'Tuya device discovery broadcast', 'smart-home', '{}', 'false'),
('6667', 'tcp', 'irc', 'Internet Relay Chat', 'messaging', '{}', 'true'),
('6667', 'udp', 'tuya-discovery-enc', 'Tuya encrypted discovery broadcast', 'smart-home', '{}', 'false'),
('6668', 'tcp', 'tuya-local', 'Tuya local device protocol', 'smart-home', '{}', 'false'),
('667', 'tcp', 'disclose', 'campaign contribution disclosures - SDR Technologies', 'other', '{}', 'true'),
('667', 'udp', 'disclose', 'campaign contribution disclosures - SDR Technologies', 'other', '{}', 'true'),
('668', 'tcp', 'mecomm', 'MeComm', 'other', '{}', 'true'),
('668', 'udp', 'mecomm', 'MeComm', 'other', '{}', 'true'),
('669', 'tcp', 'meregister', 'MeRegister', 'other', '{}', 'true'),
('669', 'udp', 'meregister', 'MeRegister', 'other', '{}', 'true'),
('6690', 'tcp', 'synology-drive', 'Synology Drive client sync', 'storage', '{}', 'false'),
('6697', 'tcp', 'ircs', 'IRC over TLS', 'messaging', '{}', 'true'),
('67', 'tcp', 'dhcp-server', 'DHCP server', 'network', '{network}', 'true'),
('67', 'udp', 'dhcp-server', 'DHCP server', 'network', '{network}', 'true'),
('670', 'tcp', 'vacdsm-sws', 'VACDSM-SWS', 'other', '{}', 'true'),
('670', 'udp', 'vacdsm-sws', 'VACDSM-SWS', 'other', '{}', 'true'),
('671', 'tcp', 'vacdsm-app', 'VACDSM-APP', 'other', '{}', 'true'),
('671', 'udp', 'vacdsm-app', 'VACDSM-APP', 'other', '{}', 'true'),
('672', 'tcp', 'vpps-qua', 'VPPS-QUA', 'other', '{}', 'true'),
('672', 'udp', 'vpps-qua', 'VPPS-QUA', 'other', '{}', 'true'),
('673', 'tcp', 'cimplex', 'CIMPLEX', 'other', '{}', 'true'),
('673', 'udp', 'cimplex', 'CIMPLEX', 'other', '{}', 'true'),
('674', 'tcp', 'acap', 'ACAP', 'other', '{}', 'true'),
('674', 'udp', 'acap', 'ACAP', 'other', '{}', 'true'),
('675', 'tcp', 'dctp', 'DCTP', 'other', '{}', 'true'),
('675', 'udp', 'dctp', 'DCTP', 'other', '{}', 'true'),
('676', 'tcp', 'vpps-via', 'VPPS Via', 'other', '{}', 'true'),
('676', 'udp', 'vpps-via', 'VPPS Via', 'other', '{}', 'true'),
('6767', 'tcp', 'bazarr', 'Bazarr web UI', 'media', '{}', 'false'),
('677', 'tcp', 'vpp', 'Virtual Presence Protocol', 'other', '{}', 'true'),
('677', 'udp', 'vpp', 'Virtual Presence Protocol', 'other', '{}', 'true'),
('678', 'tcp', 'ggf-ncp', 'GNU Generation Foundation NCP', 'other', '{}', 'true'),
('678', 'udp', 'ggf-ncp', 'GNU Generation Foundation NCP', 'other', '{}', 'true'),
('6783', 'tcp', 'weave', 'Weave Net control', 'container', '{}', 'false'),
('6784', 'udp', 'weave-fastdp', 'Weave Net fast datapath', 'container', '{}', 'false'),
('6789', 'tcp', 'ceph-mon', 'Ceph Monitor port', 'storage', '{linux}', 'true'),
('679', 'tcp', 'mrm', 'MRM', 'other', '{}', 'true'),
('679', 'udp', 'mrm', 'MRM', 'other', '{}', 'true'),
('68', 'tcp', 'bootpc', 'Bootstrap Protocol Client', 'network', '{}', 'true'),
('68', 'udp', 'dhcp-client', 'DHCP client', 'network', '{network}', 'true'),
('680', 'tcp', 'entrust-aaas', 'entrust-aaas', 'other', '{}', 'true'),
('680', 'udp', 'entrust-aaas', 'entrust-aaas', 'other', '{}', 'true'),
('6800', 'tcp', 'ceph-osd', 'Ceph OSD (range 6800-7300)', 'storage', '{}', 'false'),
('681', 'tcp', 'entrust-aams', 'entrust-aams', 'other', '{}', 'true'),
('681', 'udp', 'entrust-aams', 'entrust-aams', 'other', '{}', 'true'),
('682', 'tcp', 'xfr', 'XFR', 'other', '{}', 'true'),
('682', 'udp', 'xfr', 'XFR', 'other', '{}', 'true'),
('683', 'tcp', 'corba-iiop', 'CORBA IIOP', 'other', '{}', 'true'),
('683', 'udp', 'corba-iiop', 'CORBA IIOP', 'other', '{}', 'true'),
('6831', 'udp', 'jaeger-thrift-compact', 'Jaeger agent Thrift compact', 'monitoring', '{}', 'false'),
('6832', 'udp', 'jaeger-thrift-binary', 'Jaeger agent Thrift binary', 'monitoring', '{}', 'false'),
('684', 'tcp', 'corba-iiop-ssl', 'CORBA IIOP SSL', 'other', '{}', 'true'),
('684', 'udp', 'corba-iiop-ssl', 'CORBA IIOP SSL', 'other', '{}', 'true'),
('685', 'tcp', 'mdc-portmapper', 'MDC Port Mapper', 'other', '{}', 'true'),
('685', 'udp', 'mdc-portmapper', 'MDC Port Mapper', 'other', '{}', 'true'),
('686', 'tcp', 'hcp-wismar', 'Hardware Control Protocol Wismar', 'other', '{}', 'true'),
('686', 'udp', 'hcp-wismar', 'Hardware Control Protocol Wismar', 'other', '{}', 'true'),
('687', 'tcp', 'asipregistry', 'asipregistry', 'other', '{}', 'true'),
('687', 'udp', 'asipregistry', 'asipregistry', 'other', '{}', 'true'),
('688', 'tcp', 'realm-rusd', 'ApplianceWare managment protocol', 'other', '{}', 'true'),
('688', 'udp', 'realm-rusd', 'ApplianceWare managment protocol', 'other', '{}', 'true'),
('6881', 'tcp', 'bittorrent', 'BitTorrent peer listener (default)', 'transfer', '{}', 'false'),
('6881', 'udp', 'bittorrent-dht', 'BitTorrent DHT', 'transfer', '{}', 'false'),
('689', 'tcp', 'nmap', 'NMAP', 'other', '{}', 'true'),
('689', 'udp', 'nmap', 'NMAP', 'other', '{}', 'true'),
('69', 'tcp', 'tftp', 'Trivial File Transfer Protocol', 'transfer', '{network}', 'true'),
('69', 'udp', 'tftp', 'Trivial File Transfer Protocol', 'network', '{network}', 'true'),
('690', 'tcp', 'vatp', 'Velneo Application Transfer Protocol', 'other', '{}', 'true'),
('690', 'udp', 'vatp', 'Velneo Application Transfer Protocol', 'other', '{}', 'true'),
('691', 'tcp', 'msexch-routing', 'MS Exchange Routing', 'other', '{}', 'true'),
('691', 'udp', 'msexch-routing', 'MS Exchange Routing', 'other', '{}', 'true'),
('692', 'tcp', 'hyperwave-isp', 'Hyperwave-ISP', 'other', '{}', 'true'),
('692', 'udp', 'hyperwave-isp', 'Hyperwave-ISP', 'other', '{}', 'true'),
('693', 'tcp', 'connendp', 'almanid Connection Endpoint', 'other', '{}', 'true'),
('693', 'udp', 'connendp', 'almanid Connection Endpoint', 'other', '{}', 'true'),
('694', 'tcp', 'ha-cluster', 'ha-cluster', 'other', '{}', 'true'),
('694', 'udp', 'ha-cluster', 'ha-cluster', 'other', '{}', 'true'),
('695', 'tcp', 'ieee-mms-ssl', 'IEEE-MMS-SSL', 'other', '{}', 'true'),
('695', 'udp', 'ieee-mms-ssl', 'IEEE-MMS-SSL', 'other', '{}', 'true'),
('696', 'tcp', 'rushd', 'RUSHD', 'other', '{}', 'true'),
('696', 'udp', 'rushd', 'RUSHD', 'other', '{}', 'true'),
('697', 'tcp', 'uuidgen', 'UUIDGEN', 'other', '{}', 'true'),
('697', 'udp', 'uuidgen', 'UUIDGEN', 'other', '{}', 'true'),
('698', 'tcp', 'olsr', 'OLSR', 'other', '{}', 'true'),
('698', 'udp', 'olsr', 'OLSR', 'other', '{}', 'true'),
('699', 'tcp', 'accessnetwork', 'Access Network', 'other', '{}', 'true'),
('699', 'udp', 'accessnetwork', 'Access Network', 'other', '{}', 'true'),
('7', 'tcp', 'echo', 'Echo', 'other', '{}', 'true'),
('7', 'udp', 'echo', 'Echo', 'other', '{}', 'true'),
('70', 'tcp', 'gopher', 'Gopher', 'web', '{}', 'true'),
('70', 'udp', 'gopher', 'Gopher', 'web', '{}', 'true'),
('700', 'tcp', 'epp', 'Extensible Provisioning Protocol', 'other', '{}', 'true'),
('700', 'udp', 'epp', 'EPP running over QUIC', 'other', '{}', 'true'),
('7000', 'tcp', 'airplay', 'AirPlay (Apple TV, macOS receivers)', 'media', '{macos}', 'false'),
('7001', 'tcp', 'weblogic', 'Oracle WebLogic Server', 'web', '{}', 'false'),
('7002', 'tcp', 'weblogic-ssl', 'Oracle WebLogic Server SSL', 'web', '{}', 'false'),
('701', 'tcp', 'lmp', 'Link Management Protocol (LMP)', 'other', '{}', 'true'),
('701', 'udp', 'lmp', 'Link Management Protocol (LMP)', 'other', '{}', 'true'),
('702', 'tcp', 'iris-beep', 'IRIS over BEEP', 'other', '{}', 'true'),
('702', 'udp', 'iris-beep', 'IRIS over BEEP', 'other', '{}', 'true'),
('704', 'tcp', 'elcsd', 'errlog copy/server daemon', 'other', '{}', 'true'),
('704', 'udp', 'elcsd', 'errlog copy/server daemon', 'other', '{}', 'true'),
('705', 'tcp', 'agentx', 'AgentX', 'other', '{}', 'true'),
('705', 'udp', 'agentx', 'AgentX', 'other', '{}', 'true'),
('706', 'tcp', 'silc', 'SILC', 'other', '{}', 'true'),
('706', 'udp', 'silc', 'SILC', 'other', '{}', 'true'),
('707', 'tcp', 'borland-dsj', 'Borland DSJ', 'other', '{}', 'true'),
('707', 'udp', 'borland-dsj', 'Borland DSJ', 'other', '{}', 'true'),
('7070', 'tcp', 'anydesk', 'AnyDesk direct connection / RealServer', 'remote', '{}', 'false'),
('7077', 'tcp', 'spark-master', 'Apache Spark master', 'devops', '{}', 'false'),
('709', 'tcp', 'entrust-kmsh', 'Entrust Key Management Service Handler', 'other', '{}', 'true'),
('709', 'udp', 'entrust-kmsh', 'Entrust Key Management Service Handler', 'other', '{}', 'true'),
('71', 'tcp', 'netrjs-1', 'Remote Job Service', 'other', '{}', 'true'),
('71', 'udp', 'netrjs-1', 'Remote Job Service', 'other', '{}', 'true'),
('710', 'tcp', 'entrust-ash', 'Entrust Administration Service Handler', 'other', '{}', 'true'),
('710', 'udp', 'entrust-ash', 'Entrust Administration Service Handler', 'other', '{}', 'true'),
('711', 'tcp', 'cisco-tdp', 'Cisco TDP', 'other', '{}', 'true'),
('711', 'udp', 'cisco-tdp', 'Cisco TDP', 'other', '{}', 'true'),
('712', 'tcp', 'tbrpf', 'TBRPF', 'other', '{}', 'true'),
('712', 'udp', 'tbrpf', 'TBRPF', 'other', '{}', 'true'),
('713', 'tcp', 'iris-xpc', 'IRIS over XPC', 'other', '{}', 'true'),
('713', 'udp', 'iris-xpc', 'IRIS over XPC', 'other', '{}', 'true'),
('714', 'tcp', 'iris-xpcs', 'IRIS over XPCS', 'other', '{}', 'true'),
('714', 'udp', 'iris-xpcs', 'IRIS over XPCS', 'other', '{}', 'true'),
('715', 'tcp', 'iris-lwz', 'IRIS-LWZ', 'other', '{}', 'true'),
('715', 'udp', 'iris-lwz', 'IRIS-LWZ', 'other', '{}', 'true'),
('716', 'udp', 'pana', 'PANA Messages', 'other', '{}', 'true'),
('7199', 'tcp', 'cassandra-jmx', 'Cassandra JMX', 'database', '{}', 'false'),
('72', 'tcp', 'netrjs-2', 'Remote Job Service', 'other', '{}', 'true'),
('72', 'udp', 'netrjs-2', 'Remote Job Service', 'other', '{}', 'true'),
('729', 'tcp', 'netviewdm1', 'IBM NetView DM/6000 Server/Client', 'other', '{}', 'true'),
('729', 'udp', 'netviewdm1', 'IBM NetView DM/6000 Server/Client', 'other', '{}', 'true'),
('73', 'tcp', 'netrjs-3', 'Remote Job Service', 'other', '{}', 'true'),
('73', 'udp', 'netrjs-3', 'Remote Job Service', 'other', '{}', 'true'),
('730', 'tcp', 'netviewdm2', 'IBM NetView DM/6000 send/tcp', 'other', '{}', 'true'),
('730', 'udp', 'netviewdm2', 'IBM NetView DM/6000 send/tcp', 'other', '{}', 'true'),
('731', 'tcp', 'netviewdm3', 'IBM NetView DM/6000 receive/tcp', 'other', '{}', 'true'),
('731', 'udp', 'netviewdm3', 'IBM NetView DM/6000 receive/tcp', 'other', '{}', 'true'),
('7359', 'udp', 'jellyfin-discovery', 'Jellyfin client discovery', 'media', '{}', 'false'),
('74', 'tcp', 'netrjs-4', 'Remote Job Service', 'other', '{}', 'true'),
('74', 'udp', 'netrjs-4', 'Remote Job Service', 'other', '{}', 'true'),
('741', 'tcp', 'netgw', 'netGW', 'other', '{}', 'true'),
('741', 'udp', 'netgw', 'netGW', 'other', '{}', 'true'),
('742', 'tcp', 'netrcs', 'Network based Rev. Cont. Sys.', 'other', '{}', 'true'),
('742', 'udp', 'netrcs', 'Network based Rev. Cont. Sys.', 'other', '{}', 'true'),
('744', 'tcp', 'flexlm', 'Flexible License Manager', 'other', '{}', 'true'),
('744', 'udp', 'flexlm', 'Flexible License Manager', 'other', '{}', 'true'),
('7441', 'tcp', 'unifi-protect-rtsps', 'UniFi Protect RTSPS stream', 'camera', '{}', 'false'),
('7442', 'tcp', 'unifi-video', 'UniFi Video camera management', 'camera', '{}', 'false'),
('7447', 'tcp', 'unifi-protect-rtsp', 'UniFi Protect RTSP stream', 'camera', '{}', 'false'),
('747', 'tcp', 'fujitsu-dev', 'Fujitsu Device Control', 'other', '{}', 'true'),
('747', 'udp', 'fujitsu-dev', 'Fujitsu Device Control', 'other', '{}', 'true'),
('7474', 'tcp', 'neo4j-http', 'Neo4j HTTP connector', 'database', '{linux}', 'false'),
('748', 'tcp', 'ris-cm', 'Russell Info Sci Calendar Manager', 'other', '{}', 'true'),
('748', 'udp', 'ris-cm', 'Russell Info Sci Calendar Manager', 'other', '{}', 'true'),
('7480', 'tcp', 'ceph-rgw', 'Ceph RADOS Gateway (S3)', 'storage', '{}', 'false'),
('749', 'tcp', 'kerberos-adm', 'kerberos administration', 'security', '{}', 'true'),
('749', 'udp', 'kerberos-adm', 'kerberos administration', 'security', '{}', 'true'),
('750', 'tcp', 'rfile', 'rfile', 'other', '{}', 'true'),
('750', 'udp', 'loadav', 'loadav', 'other', '{}', 'true'),
('751', 'tcp', 'pump', 'pump', 'other', '{}', 'true'),
('751', 'udp', 'pump', 'pump', 'other', '{}', 'true'),
('752', 'tcp', 'qrh', 'qrh', 'other', '{}', 'true'),
('752', 'udp', 'qrh', 'qrh', 'other', '{}', 'true'),
('753', 'tcp', 'rrh', 'rrh', 'other', '{}', 'true'),
('753', 'udp', 'rrh', 'rrh', 'other', '{}', 'true'),
('754', 'tcp', 'tell', 'send', 'other', '{}', 'true'),
('754', 'udp', 'tell', 'send', 'other', '{}', 'true'),
('7547', 'tcp', 'cwmp', 'TR-069 CPE WAN Management (router remote management)', 'network', '{}', 'true'),
('758', 'tcp', 'nlogin', 'nlogin', 'other', '{}', 'true'),
('758', 'udp', 'nlogin', 'nlogin', 'other', '{}', 'true'),
('759', 'tcp', 'con', 'con', 'other', '{}', 'true'),
('759', 'udp', 'con', 'con', 'other', '{}', 'true'),
('76', 'tcp', 'deos', 'Distributed External Object Store', 'other', '{}', 'true'),
('76', 'udp', 'deos', 'Distributed External Object Store', 'other', '{}', 'true'),
('760', 'tcp', 'ns', 'ns', 'other', '{}', 'true'),
('760', 'udp', 'ns', 'ns', 'other', '{}', 'true'),
('761', 'tcp', 'rxe', 'rxe', 'other', '{}', 'true'),
('761', 'udp', 'rxe', 'rxe', 'other', '{}', 'true'),
('762', 'tcp', 'quotad', 'quotad', 'other', '{}', 'true'),
('762', 'udp', 'quotad', 'quotad', 'other', '{}', 'true'),
('763', 'tcp', 'cycleserv', 'cycleserv', 'other', '{}', 'true'),
('763', 'udp', 'cycleserv', 'cycleserv', 'other', '{}', 'true'),
('764', 'tcp', 'omserv', 'omserv', 'other', '{}', 'true'),
('764', 'udp', 'omserv', 'omserv', 'other', '{}', 'true'),
('765', 'tcp', 'webster', 'webster', 'web', '{}', 'true'),
('765', 'udp', 'webster', 'webster', 'web', '{}', 'true'),
('767', 'tcp', 'phonebook', 'phone', 'other', '{}', 'true'),
('767', 'udp', 'phonebook', 'phone', 'other', '{}', 'true'),
('7687', 'tcp', 'bolt', 'Neo4j Bolt protocol', 'database', '{linux}', 'false'),
('769', 'tcp', 'vid', 'vid', 'other', '{}', 'true'),
('769', 'udp', 'vid', 'vid', 'other', '{}', 'true'),
('770', 'tcp', 'cadlock', 'cadlock', 'other', '{}', 'true'),
('770', 'udp', 'cadlock', 'cadlock', 'other', '{}', 'true'),
('7700', 'tcp', 'meilisearch', 'Meilisearch', 'database', '{}', 'false'),
('771', 'tcp', 'rtip', 'rtip', 'other', '{}', 'true'),
('771', 'udp', 'rtip', 'rtip', 'other', '{}', 'true'),
('772', 'tcp', 'cycleserv2', 'cycleserv2', 'other', '{}', 'true'),
('772', 'udp', 'cycleserv2', 'cycleserv2', 'other', '{}', 'true'),
('773', 'tcp', 'submit', 'submit', 'other', '{}', 'true'),
('773', 'udp', 'notify', 'notify', 'other', '{}', 'true'),
('774', 'tcp', 'rpasswd', 'rpasswd', 'other', '{}', 'true'),
('774', 'udp', 'acmaint-dbd', 'IANA assigned this well-formed service name as a replacement for "acmaint_dbd".', 'other', '{}', 'true'),
('775', 'tcp', 'entomb', 'entomb', 'other', '{}', 'true'),
('775', 'udp', 'acmaint-transd', 'IANA assigned this well-formed service name as a replacement for "acmaint_transd".', 'other', '{}', 'true'),
('776', 'tcp', 'wpages', 'wpages', 'other', '{}', 'true'),
('776', 'udp', 'wpages', 'wpages', 'other', '{}', 'true'),
('777', 'tcp', 'multiling-http', 'Multiling HTTP', 'other', '{}', 'true'),
('777', 'udp', 'multiling-http', 'Multiling HTTP', 'other', '{}', 'true'),
('7777', 'tcp', 'terraria', 'Terraria / Unreal game server', 'gaming', '{}', 'false'),
('7777', 'udp', 'unreal', 'Unreal Engine / ARK / Terraria game server', 'gaming', '{}', 'false'),
('78', 'tcp', 'vettcp', 'vettcp', 'other', '{}', 'true'),
('78', 'udp', 'vettcp', 'vettcp', 'other', '{}', 'true'),
('780', 'tcp', 'wpgs', 'wpgs', 'other', '{}', 'true'),
('780', 'udp', 'wpgs', 'wpgs', 'other', '{}', 'true'),
('783', 'tcp', 'spamassassin', 'SpamAssassin spamd', 'email', '{}', 'true'),
('784', 'udp', 'adguard-doq', 'DNS over QUIC (AdGuard Home)', 'network', '{}', 'false'),
('7860', 'tcp', 'gradio', 'Gradio / Stable Diffusion web UI', 'devops', '{}', 'false'),
('7878', 'tcp', 'radarr', 'Radarr web UI', 'media', '{}', 'false'),
('79', 'tcp', 'finger', 'Finger user information protocol', 'network', '{linux}', 'true'),
('79', 'udp', 'finger', 'Finger', 'other', '{}', 'true'),
('7946', 'tcp', 'serf', 'Docker Swarm / Serf gossip', 'network', '{}', 'false'),
('7946', 'udp', 'serf', 'Docker Swarm / Serf gossip', 'network', '{}', 'false'),
('80', 'tcp', 'http', 'Hypertext Transfer Protocol', 'web', '{}', 'true'),
('80', 'udp', 'http', 'World Wide Web HTTP', 'web', '{}', 'true'),
('800', 'tcp', 'mdbs-daemon', 'IANA assigned this well-formed service name as a replacement for "mdbs_daemon".', 'other', '{}', 'true'),
('800', 'udp', 'mdbs-daemon', 'IANA assigned this well-formed service name as a replacement for "mdbs_daemon".', 'other', '{}', 'true'),
('8000', 'tcp', 'http-dev2', 'HTTP dev server (Django, etc.)', 'web', '{}', 'false'),
('8001', 'tcp', 'samsung-tv', 'Samsung Smart TV remote (WebSocket) / kubectl proxy', 'media', '{}', 'false'),
('8002', 'tcp', 'samsung-tv-tls', 'Samsung Smart TV remote control (secure WebSocket)', 'media', '{}', 'false'),
('8005', 'tcp', 'tomcat-shutdown', 'Apache Tomcat shutdown port', 'web', '{}', 'false'),
('8006', 'tcp', 'proxmox-web', 'Proxmox VE web UI (HTTPS)', 'virtualization', '{}', 'true'),
('8007', 'tcp', 'proxmox-backup', 'Proxmox Backup Server web UI', 'virtualization', '{}', 'false'),
('8008', 'tcp', 'chromecast', 'Google Cast HTTP (Chromecast, Nest) / HTTP alternate', 'media', '{}', 'false'),
('8009', 'tcp', 'ajp', 'Apache JServ Protocol (Tomcat)', 'web', '{linux}', 'false'),
('801', 'tcp', 'device', 'device', 'other', '{}', 'true'),
('801', 'udp', 'device', 'device', 'other', '{}', 'true'),
('8013', 'tcp', 'fortinet-ftm', 'FortiClient EMS telemetry', 'security', '{}', 'false'),
('802', 'tcp', 'mbap-s', 'Modbus Application Protocol Secure', 'other', '{}', 'true'),
('802', 'udp', 'mbap-s', 'Modbus Application Protocol Secure', 'other', '{}', 'true'),
('8021', 'tcp', 'freeswitch-esl', 'FreeSWITCH Event Socket', 'voip', '{}', 'false'),
('8060', 'tcp', 'roku-ecp', 'Roku External Control Protocol', 'media', '{}', 'false'),
('8065', 'tcp', 'mattermost', 'Mattermost', 'messaging', '{}', 'false'),
('8075', 'tcp', 'gitaly', 'GitLab Gitaly Git service', 'devops', '{linux}', 'false'),
('8080', 'tcp', 'http-alt', 'HTTP alternate (proxy, dev servers)', 'web', '{}', 'true'),
('8081', 'tcp', 'http-alt2', 'HTTP alternate', 'web', '{}', 'false'),
('8082', 'tcp', 'http-alt-8082', 'HTTP alternate', 'web', '{}', 'false'),
('8083', 'tcp', 'http-alt-8083', 'HTTP alternate', 'web', '{}', 'false'),
('8084', 'tcp', 'http-alt-8084', 'HTTP alternate', 'web', '{}', 'false'),
('8085', 'tcp', 'cadvisor', 'cAdvisor container metrics', 'monitoring', '{linux}', 'false'),
('8086', 'tcp', 'influxdb', 'InfluxDB HTTP API', 'monitoring', '{linux}', 'false'),
('8087', 'tcp', 'riak', 'Riak protocol buffers', 'database', '{}', 'false'),
('8088', 'tcp', 'asterisk-ari', 'Asterisk REST interface / HTTP alternate', 'voip', '{}', 'false'),
('8089', 'tcp', 'splunkd', 'Splunk management', 'monitoring', '{}', 'false'),
('8090', 'tcp', 'http-alt-8090', 'HTTP alternate (Confluence)', 'web', '{}', 'false'),
('8091', 'tcp', 'zwave-js-ui', 'Z-Wave JS UI web interface (also Couchbase console)', 'smart-home', '{}', 'false'),
('8094', 'tcp', 'telegraf-socket', 'Telegraf socket listener', 'monitoring', '{}', 'false'),
('8096', 'tcp', 'jellyfin', 'Jellyfin / Emby media server (HTTP)', 'media', '{}', 'false'),
('8098', 'tcp', 'riak-http', 'Riak HTTP', 'database', '{}', 'false'),
('81', 'tcp', 'http-camera', 'HTTP alternate (Blue Iris, IP cameras, DVRs)', 'camera', '{}', 'false'),
('810', 'tcp', 'fcp-udp', 'FCP', 'other', '{}', 'true'),
('810', 'udp', 'fcp-udp', 'FCP Datagram', 'other', '{}', 'true'),
('8108', 'tcp', 'typesense', 'Typesense', 'database', '{}', 'false'),
('8111', 'tcp', 'teamcity', 'JetBrains TeamCity', 'devops', '{}', 'false'),
('8112', 'tcp', 'deluge', 'Deluge web UI', 'transfer', '{}', 'false'),
('8118', 'tcp', 'privoxy', 'Privoxy web proxy', 'proxy', '{linux}', 'false'),
('8123', 'tcp', 'home-assistant', 'Home Assistant web UI and API (also ClickHouse HTTP)', 'smart-home', '{linux}', 'true'),
('8125', 'udp', 'statsd', 'StatsD metrics', 'monitoring', '{}', 'false'),
('8126', 'tcp', 'statsd-admin', 'StatsD admin / Datadog APM', 'monitoring', '{}', 'false'),
('8153', 'tcp', 'gocd', 'GoCD server', 'devops', '{}', 'false'),
('8161', 'tcp', 'activemq-web', 'ActiveMQ web console', 'messaging', '{}', 'false'),
('8180', 'tcp', 'http-alt-8180', 'HTTP alternate (Tomcat)', 'web', '{}', 'false'),
('8181', 'tcp', 'tautulli', 'Tautulli Plex monitoring (also HomeMatic ReGa)', 'media', '{}', 'false'),
('8188', 'tcp', 'comfyui', 'ComfyUI', 'devops', '{}', 'false'),
('82', 'tcp', 'xfer', 'XFER Utility', 'other', '{}', 'true'),
('82', 'udp', 'xfer', 'XFER Utility', 'other', '{}', 'true'),
('8200', 'tcp', 'vault', 'HashiCorp Vault HTTP API', 'security', '{linux}', 'false'),
('8201', 'tcp', 'vault-cluster', 'HashiCorp Vault cluster', 'security', '{}', 'false'),
('8222', 'tcp', 'nats-monitor', 'NATS HTTP monitoring interface', 'messaging', '{linux}', 'false'),
('8266', 'tcp', 'esp8266-ota', 'ESP8266 Arduino OTA update', 'smart-home', '{}', 'false'),
('828', 'tcp', 'itm-mcell-s', 'itm-mcell-s', 'other', '{}', 'true'),
('828', 'udp', 'itm-mcell-s', 'itm-mcell-s', 'other', '{}', 'true'),
('8280', 'tcp', 'http-alt-8280', 'HTTP alternate', 'web', '{}', 'false'),
('829', 'tcp', 'pkix-3-ca-ra', 'PKIX-3 CA/RA', 'other', '{}', 'true'),
('829', 'udp', 'pkix-3-ca-ra', 'PKIX-3 CA/RA', 'other', '{}', 'true'),
('8291', 'tcp', 'winbox', 'MikroTik Winbox', 'network', '{}', 'false'),
('83', 'tcp', 'mit-ml-dev', 'MIT ML Device', 'other', '{}', 'true'),
('83', 'udp', 'mit-ml-dev', 'MIT ML Device', 'other', '{}', 'true'),
('830', 'tcp', 'netconf-ssh', 'NETCONF over SSH (network device management)', 'network', '{network}', 'true'),
('830', 'udp', 'netconf-ssh', 'NETCONF over SSH', 'other', '{}', 'true'),
('8300', 'tcp', 'consul-server', 'Consul server RPC', 'devops', '{}', 'false'),
('8301', 'tcp', 'consul-lan', 'Consul Serf LAN', 'network', '{linux}', 'false'),
('8301', 'udp', 'consul-lan', 'Consul LAN gossip', 'devops', '{}', 'false'),
('8302', 'tcp', 'consul-wan', 'Consul Serf WAN', 'network', '{linux}', 'false'),
('8302', 'udp', 'consul-wan', 'Consul WAN gossip', 'devops', '{}', 'false'),
('8384', 'tcp', 'syncthing', 'Syncthing web GUI', 'storage', '{}', 'false'),
('84', 'tcp', 'ctf', 'Common Trace Facility', 'other', '{}', 'true'),
('84', 'udp', 'ctf', 'Common Trace Facility', 'other', '{}', 'true'),
('8404', 'tcp', 'haproxy-stats-alt', 'HAProxy stats (alternate)', 'proxy', '{}', 'false'),
('8428', 'tcp', 'victoriametrics', 'VictoriaMetrics HTTP API', 'monitoring', '{linux}', 'false'),
('8429', 'tcp', 'vmagent', 'VictoriaMetrics vmagent', 'monitoring', '{}', 'false'),
('8443', 'tcp', 'https-alt', 'HTTPS alternate', 'web', '{}', 'true'),
('8444', 'tcp', 'https-dev', 'HTTPS dev alternate', 'security', '{}', 'false'),
('8448', 'tcp', 'matrix-federation', 'Matrix federation', 'messaging', '{}', 'false'),
('847', 'tcp', 'dhcp-failover2', 'dhcp-failover 2', 'network', '{}', 'true'),
('847', 'udp', 'dhcp-failover2', 'dhcp-failover 2', 'network', '{}', 'true'),
('8472', 'udp', 'flannel-vxlan', 'Flannel / Cilium VXLAN overlay', 'container', '{}', 'false'),
('848', 'tcp', 'gdoi', 'GDOI', 'other', '{}', 'true'),
('848', 'udp', 'gdoi', 'GDOI', 'other', '{}', 'true'),
('85', 'tcp', 'mit-ml-dev', 'MIT ML Device', 'other', '{}', 'true'),
('85', 'udp', 'mit-ml-dev', 'MIT ML Device', 'other', '{}', 'true'),
('8500', 'tcp', 'consul-http', 'Consul HTTP API', 'network', '{linux}', 'false'),
('8529', 'tcp', 'arangodb', 'ArangoDB HTTP API', 'database', '{linux}', 'false'),
('853', 'tcp', 'dns-over-tls', 'DNS over TLS', 'network', '{}', 'true'),
('853', 'udp', 'dns-over-quic', 'DNS over QUIC / DTLS', 'network', '{}', 'true'),
('8530', 'tcp', 'wsus', 'Windows Server Update Services (HTTP)', 'windows', '{windows}', 'false'),
('8531', 'tcp', 'wsus-https', 'Windows Server Update Services (HTTPS)', 'windows', '{windows}', 'false'),
('854', 'tcp', 'dlep', 'Dynamic Link Exchange Protocol (DLEP)', 'other', '{}', 'true'),
('854', 'udp', 'dlep', 'Dynamic Link Exchange Protocol (DLEP)', 'other', '{}', 'true'),
('8554', 'tcp', 'rtsp-alt', 'RTSP alternate (go2rtc, MediaMTX, many cameras)', 'camera', '{}', 'false'),
('8555', 'tcp', 'webrtc', 'go2rtc WebRTC', 'camera', '{}', 'false'),
('8581', 'tcp', 'homebridge-ui', 'Homebridge config UI X', 'smart-home', '{}', 'false'),
('86', 'tcp', 'mfcobol', 'Micro Focus Cobol', 'other', '{}', 'true'),
('86', 'udp', 'mfcobol', 'Micro Focus Cobol', 'other', '{}', 'true'),
('860', 'tcp', 'iscsi-system', 'iSCSI system port', 'storage', '{}', 'true'),
('860', 'udp', 'iscsi', 'iSCSI', 'other', '{}', 'true'),
('8600', 'tcp', 'consul-dns', 'Consul DNS', 'devops', '{}', 'false'),
('8600', 'udp', 'consul-dns', 'Consul DNS', 'devops', '{}', 'false'),
('861', 'tcp', 'owamp-control', 'OWAMP-Control', 'other', '{}', 'true'),
('861', 'udp', 'owamp-test', 'OWAMP-Test', 'other', '{}', 'true'),
('8610', 'udp', 'canon-mfnp', 'Canon MFNP printer discovery', 'printing', '{}', 'true'),
('8611', 'udp', 'canon-bjnp-print', 'Canon BJNP printing (CUPS)', 'printing', '{}', 'false'),
('8612', 'udp', 'canon-bjnp-scan', 'Canon BJNP scanning (SANE pixma)', 'printing', '{}', 'false'),
('862', 'tcp', 'twamp-control', 'TWAMP-Control', 'other', '{}', 'true'),
('862', 'udp', 'twamp-test', 'TWAMP-Test Receiver Port', 'other', '{}', 'true'),
('8686', 'tcp', 'lidarr', 'Lidarr web UI', 'media', '{}', 'false'),
('8697', 'tcp', 'vmware-vmrc', 'VMware remote console', 'virtualization', '{}', 'false'),
('8728', 'tcp', 'mikrotik-api', 'MikroTik RouterOS API', 'network', '{}', 'false'),
('8729', 'tcp', 'mikrotik-api-ssl', 'MikroTik RouterOS API over TLS', 'network', '{}', 'false'),
('873', 'tcp', 'rsync', 'rsync file synchronisation', 'linux', '{linux}', 'true'),
('873', 'udp', 'rsync', 'rsync', 'transfer', '{}', 'true'),
('8770', 'tcp', 'apple-iphoto', 'iPhoto sharing', 'media', '{macos}', 'true'),
('88', 'tcp', 'kerberos', 'Kerberos authentication', 'windows', '{windows,linux}', 'true'),
('88', 'udp', 'kerberos', 'Kerberos authentication', 'windows', '{windows}', 'true'),
('8800', 'tcp', 'http-alt-8800', 'HTTP alternate', 'web', '{}', 'false'),
('8834', 'tcp', 'nessus', 'Tenable Nessus web UI', 'security', '{}', 'false'),
('8843', 'tcp', 'unifi-portal-https', 'UniFi guest portal HTTPS', 'network', '{}', 'false'),
('886', 'tcp', 'iclcnet-locate', 'ICL coNETion locate server', 'other', '{}', 'true'),
('886', 'udp', 'iclcnet-locate', 'ICL coNETion locate server', 'other', '{}', 'true'),
('887', 'tcp', 'iclcnet-svinfo', 'ICL coNETion server info IANA assigned this well-formed service name as a replacement for "iclcnet_svinfo".', 'other', '{}', 'true'),
('887', 'udp', 'iclcnet-svinfo', 'ICL coNETion server info IANA assigned this well-formed service name as a replacement for "iclcnet_svinfo".', 'other', '{}', 'true'),
('888', 'tcp', 'accessbuilder', 'AccessBuilder', 'other', '{}', 'true'),
('888', 'udp', 'accessbuilder', 'AccessBuilder', 'other', '{}', 'true'),
('8880', 'tcp', 'unifi-portal', 'UniFi guest portal HTTP / Plesk', 'network', '{}', 'false'),
('8883', 'tcp', 'mqtts', 'MQTT over TLS', 'iot', '{iot,linux}', 'true'),
('8884', 'tcp', 'mqtt-ws', 'MQTT over WebSocket (Mosquitto convention)', 'iot', '{}', 'false'),
('8888', 'tcp', 'http-dev', 'HTTP dev server (Jupyter, various)', 'web', '{}', 'false'),
('8889', 'tcp', 'http-alt-8889', 'HTTP alternate (Jupyter)', 'web', '{}', 'false'),
('8899', 'tcp', 'onvif-alt', 'ONVIF device service (common camera default)', 'camera', '{}', 'false'),
('89', 'tcp', 'su-mit-tg', 'SU/MIT Telnet Gateway', 'other', '{}', 'true'),
('89', 'udp', 'su-mit-tg', 'SU/MIT Telnet Gateway', 'other', '{}', 'true'),
('8920', 'tcp', 'jellyfin-https', 'Jellyfin / Emby media server (HTTPS)', 'media', '{}', 'false'),
('8971', 'tcp', 'frigate-auth', 'Frigate authenticated UI', 'camera', '{}', 'false'),
('8983', 'tcp', 'solr', 'Apache Solr', 'database', '{}', 'false'),
('8989', 'tcp', 'sonarr', 'Sonarr web UI', 'media', '{}', 'false'),
('9', 'tcp', 'discard', 'Discard', 'other', '{}', 'true'),
('9', 'udp', 'discard', 'Discard', 'other', '{}', 'true'),
('90', 'tcp', 'dnsix', 'DNSIX Securit Attribute Token Map', 'network', '{}', 'true'),
('90', 'udp', 'dnsix', 'DNSIX Securit Attribute Token Map', 'network', '{}', 'true'),
('900', 'tcp', 'omginitialrefs', 'OMG Initial Refs', 'other', '{}', 'true'),
('900', 'udp', 'omginitialrefs', 'OMG Initial Refs', 'other', '{}', 'true'),
('9000', 'tcp', 'php-fpm', 'PHP-FPM FastCGI process manager', 'web', '{linux}', 'false'),
('9001', 'tcp', 'minio-console', 'MinIO web console', 'storage', '{linux}', 'false'),
('9004', 'tcp', 'clickhouse-mysql', 'ClickHouse MySQL protocol', 'database', '{}', 'false'),
('9005', 'tcp', 'clickhouse-pg', 'ClickHouse PostgreSQL protocol', 'database', '{}', 'false'),
('9009', 'tcp', 'mimir', 'Grafana Mimir / Cortex HTTP', 'monitoring', '{}', 'false'),
('901', 'tcp', 'smpnameres', 'SMPNAMERES', 'other', '{}', 'true'),
('901', 'udp', 'smpnameres', 'SMPNAMERES', 'other', '{}', 'true'),
('902', 'tcp', 'vmware-authd', 'VMware ESXi authentication daemon', 'virtualization', '{}', 'false'),
('902', 'udp', 'vmware-authd', 'VMware ESXi heartbeat', 'virtualization', '{}', 'false'),
('903', 'tcp', 'vmware-console', 'VMware remote console (legacy)', 'virtualization', '{}', 'false'),
('903', 'udp', 'ideafarm-panic', 'self documenting Panic Door: send 0x00 for info', 'other', '{}', 'true'),
('9042', 'tcp', 'cassandra', 'Apache Cassandra native transport', 'database', '{linux}', 'true'),
('9050', 'tcp', 'tor-socks', 'Tor SOCKS proxy', 'proxy', '{}', 'false'),
('9051', 'tcp', 'tor-control', 'Tor control', 'proxy', '{}', 'false'),
('9080', 'tcp', 'websphere-http', 'IBM WebSphere / HTTP alternate', 'web', '{}', 'false'),
('9081', 'tcp', 'http-alt-9081', 'HTTP alternate', 'web', '{}', 'false'),
('9090', 'tcp', 'http-alt', 'HTTP alternate (Prometheus, Cockpit)', 'web', '{}', 'false'),
('9091', 'tcp', 'prometheus-pushgateway', 'Prometheus Pushgateway', 'monitoring', '{linux}', 'false'),
('9092', 'tcp', 'kafka', 'Apache Kafka broker', 'messaging', '{linux}', 'true'),
('9093', 'tcp', 'alertmanager', 'Prometheus Alertmanager', 'monitoring', '{linux}', 'false'),
('9094', 'tcp', 'alertmanager-cluster', 'Alertmanager cluster gossip', 'monitoring', '{}', 'false'),
('9095', 'tcp', 'loki-grpc', 'Loki / Tempo gRPC', 'monitoring', '{}', 'false'),
('9096', 'tcp', 'loki-gossip', 'Loki memberlist gossip', 'monitoring', '{}', 'false'),
('9099', 'tcp', 'calico-felix-health', 'Calico Felix health', 'container', '{}', 'false'),
('91', 'tcp', 'mit-dov', 'MIT Dover Spooler', 'other', '{}', 'true'),
('91', 'udp', 'mit-dov', 'MIT Dover Spooler', 'other', '{}', 'true'),
('910', 'tcp', 'kink', 'Kerberized Internet Negotiation of Keys (KINK)', 'other', '{}', 'true'),
('910', 'udp', 'kink', 'Kerberized Internet Negotiation of Keys (KINK)', 'other', '{}', 'true'),
('9100', 'tcp', 'node-exporter', 'Prometheus node_exporter (also HP JetDirect / raw printing)', 'monitoring', '{linux}', 'false'),
('9100', 'udp', 'pdl-datastream', 'Printer PDL data stream', 'printing', '{}', 'true'),
('9101', 'tcp', 'haproxy-exporter', 'HAProxy Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9102', 'tcp', 'statsd-exporter', 'StatsD Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9104', 'tcp', 'mysql-exporter', 'Prometheus MySQL Exporter', 'monitoring', '{linux}', 'false'),
('911', 'tcp', 'xact-backup', 'xact-backup', 'other', '{}', 'true'),
('911', 'udp', 'xact-backup', 'xact-backup', 'other', '{}', 'true'),
('9113', 'tcp', 'nginx-exporter', 'nginx Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9115', 'tcp', 'blackbox-exporter', 'Prometheus Blackbox exporter', 'monitoring', '{linux}', 'false'),
('9116', 'tcp', 'snmp-exporter', 'Prometheus SNMP exporter', 'monitoring', '{linux}', 'false'),
('9117', 'tcp', 'apache-exporter', 'Apache Prometheus exporter', 'monitoring', '{}', 'false'),
('9119', 'tcp', 'bind-exporter', 'BIND Prometheus exporter', 'monitoring', '{}', 'false'),
('912', 'tcp', 'apex-mesh', 'APEX relay-relay service', 'other', '{}', 'true'),
('912', 'udp', 'apex-mesh', 'APEX relay-relay service', 'other', '{}', 'true'),
('9121', 'tcp', 'redis-exporter', 'Redis Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9127', 'tcp', 'pgbouncer-exporter', 'PgBouncer Prometheus exporter', 'monitoring', '{}', 'false'),
('913', 'tcp', 'apex-edge', 'APEX endpoint-relay service', 'other', '{}', 'true'),
('913', 'udp', 'apex-edge', 'APEX endpoint-relay service', 'other', '{}', 'true'),
('9130', 'tcp', 'unifi-poller', 'UniFi Poller exporter', 'monitoring', '{}', 'false'),
('9134', 'tcp', 'zfs-exporter', 'ZFS Prometheus exporter', 'monitoring', '{}', 'false'),
('914', 'udp', 'rift-lies', 'Routing in Fat Trees Link Information Element', 'other', '{}', 'true'),
('915', 'udp', 'rift-ties', 'Routing in Fat Trees Topology Information Element', 'other', '{}', 'true'),
('9150', 'tcp', 'memcached-exporter', 'Memcached Prometheus exporter', 'monitoring', '{}', 'false'),
('9160', 'tcp', 'cassandra-thrift', 'Cassandra Thrift', 'database', '{}', 'false'),
('9182', 'tcp', 'windows-exporter', 'Prometheus windows_exporter', 'monitoring', '{windows}', 'false'),
('9187', 'tcp', 'postgres-exporter', 'Prometheus PostgreSQL Exporter', 'monitoring', '{linux}', 'false'),
('92', 'tcp', 'npp', 'Network Printing Protocol', 'other', '{}', 'true'),
('92', 'udp', 'npp', 'Network Printing Protocol', 'other', '{}', 'true'),
('9200', 'tcp', 'elasticsearch', 'Elasticsearch HTTP API', 'database', '{linux}', 'true'),
('9216', 'tcp', 'mongodb-exporter', 'MongoDB Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9221', 'tcp', 'pve-exporter', 'Proxmox VE Prometheus exporter', 'monitoring', '{}', 'false'),
('9256', 'tcp', 'process-exporter', 'Prometheus process exporter', 'monitoring', '{}', 'false'),
('9273', 'tcp', 'telegraf-prometheus', 'Telegraf Prometheus output', 'monitoring', '{}', 'false'),
('9290', 'tcp', 'ipmi-exporter-2', 'Prometheus IPMI exporter', 'monitoring', '{}', 'false'),
('9295', 'tcp', 'playstation-remote', 'PlayStation Remote Play', 'gaming', '{}', 'false'),
('9296', 'udp', 'playstation-remote-udp', 'PlayStation Remote Play', 'gaming', '{}', 'false'),
('93', 'tcp', 'dcp', 'Device Control Protocol', 'other', '{}', 'true'),
('93', 'udp', 'dcp', 'Device Control Protocol', 'other', '{}', 'true'),
('9300', 'tcp', 'elasticsearch-transport', 'Elasticsearch transport (cluster)', 'database', '{linux}', 'false'),
('9308', 'tcp', 'kafka-exporter', 'Kafka Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9345', 'tcp', 'rke2-supervisor', 'RKE2 supervisor API', 'container', '{}', 'false'),
('9389', 'tcp', 'adws', 'Active Directory Web Services', 'windows', '{windows}', 'false'),
('9390', 'tcp', 'openvas-omp', 'OpenVAS management (OMP)', 'security', '{}', 'false'),
('9392', 'tcp', 'gsad', 'Greenbone security assistant', 'security', '{}', 'false'),
('94', 'tcp', 'objcall', 'Tivoli Object Dispatcher', 'other', '{}', 'true'),
('94', 'udp', 'objcall', 'Tivoli Object Dispatcher', 'other', '{}', 'true'),
('9411', 'tcp', 'zipkin', 'Zipkin distributed tracing', 'monitoring', '{linux}', 'false'),
('9418', 'tcp', 'git', 'Git native protocol', 'devops', '{}', 'true'),
('9419', 'tcp', 'rabbitmq-exporter', 'RabbitMQ Prometheus exporter', 'monitoring', '{linux}', 'false'),
('9440', 'tcp', 'clickhouse-https', 'ClickHouse native TLS interface', 'database', '{linux}', 'false'),
('9443', 'tcp', 'vsphere-https', 'VMware vSphere / ESXi HTTPS', 'virtualization', '{}', 'true'),
('95', 'tcp', 'supdup', 'SUPDUP', 'other', '{}', 'true'),
('95', 'udp', 'supdup', 'SUPDUP', 'other', '{}', 'true'),
('953', 'tcp', 'rndc', 'BIND9 remote name daemon controller', 'other', '{}', 'true'),
('9558', 'tcp', 'systemd-exporter', 'Prometheus systemd exporter', 'monitoring', '{}', 'false'),
('96', 'tcp', 'dixie', 'DIXIE Protocol Specification', 'other', '{}', 'true'),
('96', 'udp', 'dixie', 'DIXIE Protocol Specification', 'other', '{}', 'true'),
('9600', 'tcp', 'omron-fins', 'Omron FINS industrial protocol', 'iot', '{}', 'false'),
('9617', 'tcp', 'pihole-exporter-2', 'Pi-hole Prometheus exporter', 'monitoring', '{}', 'false'),
('9633', 'tcp', 'smartctl-exporter', 'Prometheus smartctl exporter', 'monitoring', '{}', 'false'),
('9696', 'tcp', 'prowlarr', 'Prowlarr web UI', 'media', '{}', 'false'),
('97', 'tcp', 'swift-rvf', 'Swift Remote Virtural File Protocol', 'other', '{}', 'true'),
('97', 'udp', 'swift-rvf', 'Swift Remote Virtural File Protocol', 'other', '{}', 'true'),
('9777', 'udp', 'kodi-events', 'Kodi event server', 'media', '{}', 'false'),
('9798', 'tcp', 'speedtest-exporter', 'Speedtest exporter', 'monitoring', '{}', 'false'),
('98', 'tcp', 'tacnews', 'TAC News', 'other', '{}', 'true'),
('98', 'udp', 'tacnews', 'TAC News', 'other', '{}', 'true'),
('9835', 'tcp', 'nvidia-gpu-exporter', 'NVIDIA GPU exporter', 'monitoring', '{}', 'false'),
('987', 'udp', 'ps-discovery', 'PlayStation device discovery', 'gaming', '{}', 'false'),
('9880', 'tcp', 'fluentd-http', 'Fluentd HTTP input', 'monitoring', '{}', 'false'),
('989', 'tcp', 'ftps-data', 'FTP data over TLS', 'transfer', '{}', 'true'),
('989', 'udp', 'ftps-data', 'ftp protocol, data, over TLS/SSL', 'transfer', '{}', 'true'),
('99', 'tcp', 'metagram', 'Metagram Relay', 'other', '{}', 'true'),
('99', 'udp', 'metagram', 'Metagram Relay', 'other', '{}', 'true'),
('990', 'tcp', 'ftps', 'FTP control over TLS', 'transfer', '{}', 'true'),
('990', 'udp', 'ftps', 'ftp protocol, control, over TLS/SSL', 'transfer', '{}', 'true'),
('9901', 'tcp', 'envoy-admin', 'Envoy proxy admin interface', 'network', '{linux}', 'false'),
('991', 'tcp', 'nas', 'Netnews Administration System', 'other', '{}', 'true'),
('991', 'udp', 'nas', 'Netnews Administration System', 'other', '{}', 'true'),
('992', 'tcp', 'telnets', 'telnet protocol over TLS/SSL', 'remote', '{}', 'true'),
('992', 'udp', 'telnets', 'telnet protocol over TLS/SSL', 'remote', '{}', 'true'),
('993', 'tcp', 'imaps', 'IMAP over TLS', 'email', '{}', 'true'),
('995', 'tcp', 'pop3s', 'POP3 over TLS', 'email', '{}', 'true'),
('995', 'udp', 'pop3s', 'pop3 protocol over TLS/SSL (was spop3)', 'other', '{}', 'true'),
('996', 'tcp', 'vsinet', 'vsinet', 'other', '{}', 'true'),
('996', 'udp', 'vsinet', 'vsinet', 'other', '{}', 'true'),
('9962', 'tcp', 'cilium-agent-metrics', 'Cilium agent Prometheus metrics', 'container', '{}', 'false'),
('997', 'tcp', 'maitrd', 'maitrd', 'other', '{}', 'true'),
('997', 'udp', 'maitrd', 'maitrd', 'other', '{}', 'true'),
('998', 'tcp', 'busboy', 'busboy', 'other', '{}', 'true'),
('998', 'udp', 'puparp', 'puparp', 'other', '{}', 'true'),
('9987', 'udp', 'teamspeak', 'TeamSpeak 3 voice', 'voip', '{}', 'false'),
('999', 'tcp', 'garcon', 'garcon', 'other', '{}', 'true'),
('999', 'udp', 'applix', 'Applix ac', 'other', '{}', 'true'),
('9990', 'tcp', 'wildfly-admin', 'WildFly / JBoss admin console', 'web', '{}', 'false'),
('9993', 'udp', 'zerotier', 'ZeroTier One', 'remote', '{}', 'false'),
('9995', 'udp', 'netflow-alt', 'NetFlow export (common alternate)', 'network', '{}', 'false'),
('9997', 'tcp', 'splunk-forwarder', 'Splunk forwarder receiving', 'monitoring', '{}', 'false'),
('9999', 'tcp', 'jmx-exporter', 'Prometheus JMX exporter (default)', 'monitoring', '{linux}', 'false'),
('9999', 'udp', 'synology-assistant', 'Synology Assistant discovery', 'storage', '{}', 'false');
