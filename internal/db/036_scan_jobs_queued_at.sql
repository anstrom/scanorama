-- Migration 036: let scans wait for a free worker instead of failing
--
-- A scan submitted while the in-memory scan queue was full used to be marked
-- 'failed'. It now stays 'pending' with queued_at set, and a dispatcher hands
-- it to the queue once a slot frees up. Keeping the backlog in the database
-- means it survives a restart.
--
--   pending, queued_at IS NULL     — created, not started
--   pending, queued_at IS NOT NULL — waiting for a worker

ALTER TABLE scan_jobs ADD COLUMN IF NOT EXISTS queued_at TIMESTAMPTZ;

COMMENT ON COLUMN scan_jobs.queued_at IS
    'When the scan was submitted for execution; a pending scan with queued_at set is waiting for a worker';

CREATE INDEX IF NOT EXISTS idx_scan_jobs_queued
    ON scan_jobs (queued_at)
    WHERE status = 'pending' AND queued_at IS NOT NULL;
