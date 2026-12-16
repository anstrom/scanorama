-- Migration 045: discovery_jobs.error_message
--
-- A failed discovery job kept no reason: the error appeared only in the
-- server log and the discovery.completed webhook. Store it, as scan_jobs
-- does, so the API can return it. Jobs that failed before this migration
-- keep NULL: their reason was never recorded.

ALTER TABLE discovery_jobs
    ADD COLUMN IF NOT EXISTS error_message TEXT;

COMMENT ON COLUMN discovery_jobs.error_message IS
    'Why a failed job failed: the run''s error, "stopped by user" or "interrupted by server restart"; NULL otherwise';
