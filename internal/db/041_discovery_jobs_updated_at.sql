-- Migration 041: discovery_jobs.updated_at
--
-- The API reported a discovery job's updated_at but the table had no such
-- column, so it echoed created_at. Add the column, backfill it from the
-- job's latest known timestamp, and keep it current with the shared
-- update_updated_at_column() trigger function, so every UPDATE (repository,
-- discovery engine upsert, startup recovery) stamps it.

ALTER TABLE discovery_jobs
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ;

UPDATE discovery_jobs
SET    updated_at = COALESCE(completed_at, started_at, created_at, NOW())
WHERE  updated_at IS NULL;

ALTER TABLE discovery_jobs
    ALTER COLUMN updated_at SET DEFAULT NOW(),
    ALTER COLUMN updated_at SET NOT NULL;

DROP TRIGGER IF EXISTS trigger_discovery_jobs_updated_at ON discovery_jobs;
CREATE TRIGGER trigger_discovery_jobs_updated_at
    BEFORE UPDATE ON discovery_jobs
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

COMMENT ON COLUMN discovery_jobs.updated_at IS
    'When the job row last changed; maintained by trigger_discovery_jobs_updated_at';
