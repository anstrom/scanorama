-- Migration 051: record scheduled as the source of past per-host scheduled
-- scans (#1387).
--
-- The scheduler's per-host scans created their scan_jobs row after the run,
-- already completed and with started_at set before the insert, and stored no
-- source. Scans started through the API are inserted pending and start
-- later, so started_at is NULL or not before created_at. That tells the two
-- apart for rows from before the scheduler began recording its source.

UPDATE scan_jobs
SET    source = 'scheduled'
WHERE  source IS NULL
  AND  started_at < created_at;
