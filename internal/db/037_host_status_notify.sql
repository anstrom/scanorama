-- Migration 037: announce host status changes and index them by time
--
-- The track_host_status_change trigger (migration 004) records every status
-- transition in host_status_events. It now also sends a NOTIFY on the
-- host_status_change channel, so the API server can push the change to the
-- web UI the moment the transaction commits, whatever code path changed the
-- status (discovery, scans, the gone sweep, the API). A transaction that
-- rolls back sends nothing.
--
-- The index serves the recent-activity query, which reads the newest events
-- across all hosts.

CREATE OR REPLACE FUNCTION track_host_status_change()
RETURNS TRIGGER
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

CREATE INDEX IF NOT EXISTS idx_host_status_events_changed_at
    ON host_status_events (changed_at DESC);
