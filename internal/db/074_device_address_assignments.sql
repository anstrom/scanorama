-- A host can be identified long after discovery, detached, and linked again.
-- Keep the intervals separately from both the mutable link and the original
-- sightings. IDs are snapshots: deleting a device or host must not erase them.
CREATE TABLE IF NOT EXISTS device_address_assignments (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    host_id     UUID NOT NULL,
    device_id   UUID NOT NULL,
    ip_address  INET NOT NULL,
    networks    JSONB NOT NULL CHECK (jsonb_typeof(networks) = 'array'),
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(recorded_at)),
    linked_at   TIMESTAMPTZ CHECK (isfinite(linked_at)),
    ended_at    TIMESTAMPTZ CHECK (isfinite(ended_at)),
    end_reason  TEXT CHECK (end_reason IN ('detached','reassigned','retired','address_changed','host_deleted')),
    CONSTRAINT assignment_end CHECK ((ended_at IS NULL) = (end_reason IS NULL)),
    CONSTRAINT assignment_order CHECK (ended_at >= linked_at)
);

COMMENT ON COLUMN device_address_assignments.linked_at IS
    'Start of the inventory link. NULL for links already present on upgrade, whose start is unknown.';
COMMENT ON COLUMN device_address_assignments.networks IS
    'All registered networks containing the address at recording time, most specific first. No observer is inferred.';

CREATE UNIQUE INDEX IF NOT EXISTS idx_device_assignments_open_host
    ON device_address_assignments (host_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_device_assignments_open_ip
    ON device_address_assignments (ip_address) WHERE ended_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_device_assignments_history
    ON device_address_assignments (device_id, recorded_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_address_assignments_history
    ON device_address_assignments (ip_address, recorded_at DESC, id);

CREATE OR REPLACE FUNCTION device_assignment_networks(address INET) RETURNS JSONB
LANGUAGE sql STABLE AS $$
    SELECT COALESCE(jsonb_agg(jsonb_build_object('id', id, 'cidr', cidr::text, 'name', name)
        ORDER BY masklen(cidr) DESC, id), '[]'::jsonb)
    FROM networks WHERE address <<= cidr
$$;

-- All writers, including the foreign key that clears links on device deletion,
-- update the same host row. Close and open at one instant in that transaction.
CREATE OR REPLACE FUNCTION track_device_address_assignment() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
DECLARE
    changed_at TIMESTAMPTZ;
    reason TEXT;
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.device_id IS NOT DISTINCT FROM NEW.device_id
        AND OLD.ip_address = NEW.ip_address AND OLD.retired_at IS NOT DISTINCT FROM NEW.retired_at THEN
        RETURN NULL;
    END IF;

    changed_at := clock_timestamp();
    IF TG_OP <> 'INSERT' AND OLD.device_id IS NOT NULL AND OLD.retired_at IS NULL THEN
        IF TG_OP = 'DELETE' THEN
            reason := 'host_deleted';
        ELSIF NEW.retired_at IS NOT NULL THEN
            -- Replacement uses this same boundary for the successor and audit.
            changed_at := NEW.retired_at;
            reason := 'retired';
        ELSIF NEW.device_id IS NULL THEN
            reason := 'detached';
        ELSIF NEW.device_id <> OLD.device_id THEN
            reason := 'reassigned';
        ELSE
            reason := 'address_changed';
        END IF;
        UPDATE device_address_assignments SET ended_at = changed_at, end_reason = reason
        WHERE host_id = OLD.id AND ended_at IS NULL;
    END IF;

    IF TG_OP <> 'DELETE' AND NEW.device_id IS NOT NULL AND NEW.retired_at IS NULL THEN
        INSERT INTO device_address_assignments (host_id, device_id, ip_address, networks, recorded_at, linked_at)
        VALUES (NEW.id, NEW.device_id, NEW.ip_address, device_assignment_networks(NEW.ip_address),
                changed_at, changed_at);
    END IF;
    RETURN NULL;
END;
$$;

-- CREATE TRIGGER holds the host write lock through the seed below. No link can
-- change between taking the snapshot and enabling tracking.
DROP TRIGGER IF EXISTS track_device_address_assignment ON hosts;
CREATE TRIGGER track_device_address_assignment
    AFTER INSERT OR DELETE OR UPDATE OF device_id, ip_address, retired_at ON hosts
    FOR EACH ROW EXECUTE FUNCTION track_device_address_assignment();

-- Only current links are known. first_seen is not evidence of when a device
-- was attached. Never reconstruct prior assignments from today's device ID.
INSERT INTO device_address_assignments (host_id, device_id, ip_address, networks)
SELECT id, device_id, ip_address, device_assignment_networks(ip_address)
FROM hosts WHERE device_id IS NOT NULL AND retired_at IS NULL
ON CONFLICT (host_id) WHERE ended_at IS NULL DO NOTHING;
