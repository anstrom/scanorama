-- New installations receive 365 days in the baseline transaction.
-- Upgrades keep both values, including zero.
UPDATE settings
SET description = 'Delete finished scan results, discovery runs, evaluated host status events, host timeout events, and webhook delivery logs older than this many days. Zero turns off the age limit. Set both this and max_scan_history to 0 to keep everything.'
WHERE key = 'retention.auto_purge_days';

UPDATE settings
SET description = 'Keep results from this many recent finished scans per host. This limit leaves discovery runs and event logs alone. Zero turns off the per-host limit. Set both this and auto_purge_days to 0 to keep everything.'
WHERE key = 'retention.max_scan_history';

-- Add time-ordered indexes for batched retention deletes on the two event
-- tables that lack one. host_status_events already has
-- idx_host_status_events_changed_at (changed_at DESC) and discovery_jobs
-- already has idx_discovery_jobs_created_at (created_at).
CREATE INDEX idx_host_timeout_events_recorded_at
    ON host_timeout_events (recorded_at);

CREATE INDEX idx_webhook_delivery_log_created_at
    ON webhook_delivery_log (created_at);
