-- Migration 079: track alert evaluation per status event
--
-- Alerts were evaluated up to a time cursor, but an event's changed_at is the
-- start of the transaction that writes it. An event committed after the cursor
-- had passed that time was never evaluated (#1767).
--
--   alert_evaluated_at — when the alert rules were checked against the event;
--                        NULL until then.

-- The default marks the events that already exist as evaluated, so an upgrade
-- sends no alerts for old changes. Dropping it leaves new events NULL.
ALTER TABLE host_status_events
    ADD COLUMN IF NOT EXISTS alert_evaluated_at TIMESTAMPTZ DEFAULT NOW();

ALTER TABLE host_status_events
    ALTER COLUMN alert_evaluated_at DROP DEFAULT;

CREATE INDEX IF NOT EXISTS idx_host_status_events_alert_pending
    ON host_status_events (changed_at)
    WHERE alert_evaluated_at IS NULL;

COMMENT ON COLUMN host_status_events.alert_evaluated_at IS
    'When the alert rules were checked against this event; NULL until then';
