-- Migration 049: scheduled_jobs.updated_at (#1369).
--
-- When a schedule's settings or enabled state last changed. The API always
-- returned updated_at, but the table had no such column, so every schedule
-- reported the zero time. Existing rows start at their creation time.

ALTER TABLE scheduled_jobs ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ;

UPDATE scheduled_jobs
SET    updated_at = COALESCE(created_at, NOW())
WHERE  updated_at IS NULL;

ALTER TABLE scheduled_jobs
    ALTER COLUMN updated_at SET DEFAULT NOW(),
    ALTER COLUMN updated_at SET NOT NULL;

COMMENT ON COLUMN scheduled_jobs.updated_at IS
    'When the schedule''s settings or enabled state last changed';
