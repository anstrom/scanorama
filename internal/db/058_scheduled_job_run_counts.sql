-- Migration 058: scheduled_jobs run counters and last error (#1461).
--
-- The API always returned run_count, success_count, error_count and
-- last_error for a schedule, but nothing recorded them, and the scheduler
-- never wrote last_run_status, last_run_duration_ms or consecutive_failures
-- either. Scan and discovery jobs do not record the schedule that started
-- them, so the counts cannot be derived; the scheduler now keeps them here
-- after every run. Existing schedules start at zero.

ALTER TABLE scheduled_jobs
    ADD COLUMN IF NOT EXISTS run_count     INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS success_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS error_count   INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error    TEXT;

COMMENT ON COLUMN scheduled_jobs.run_count     IS 'Runs the scheduler started, including skipped ones';
COMMENT ON COLUMN scheduled_jobs.success_count IS 'Runs that succeeded';
COMMENT ON COLUMN scheduled_jobs.error_count   IS 'Runs that failed';
COMMENT ON COLUMN scheduled_jobs.last_error    IS 'Why the last run failed; NULL when it did not';
