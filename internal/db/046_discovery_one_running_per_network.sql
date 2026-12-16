-- Migration 046: at most one running discovery job per network
--
-- Nothing stopped two discovery runs on the same registered network at once:
-- concurrent POST /networks/{id}/discover calls each started a job, and a
-- scheduled run could overlap a manual one. A partial unique index makes the
-- database refuse a second running job for a network_id, so the check is
-- atomic: of two concurrent starts, one commits and the other gets a unique
-- violation, which the API reports as 409. Ad-hoc jobs (network_id NULL) are
-- not limited.
--
-- Rows that already break the rule are resolved first: on each network every
-- running job except the newest is marked failed. The server is not running
-- while migrations apply, so startup recovery then fails the remaining one
-- too, as it does for every job a restart interrupted.

UPDATE discovery_jobs dj
SET    status        = 'failed',
       completed_at  = COALESCE(dj.completed_at, NOW()),
       error_message = 'superseded by a newer discovery job on the same network'
WHERE  dj.status = 'running'
  AND  dj.network_id IS NOT NULL
  AND  EXISTS (
         SELECT 1 FROM discovery_jobs newer
         WHERE  newer.network_id = dj.network_id
           AND  newer.status = 'running'
           AND  (COALESCE(newer.created_at, '-infinity'), newer.id)
                > (COALESCE(dj.created_at, '-infinity'), dj.id)
       );

CREATE UNIQUE INDEX IF NOT EXISTS idx_discovery_jobs_one_running_per_network
    ON discovery_jobs (network_id)
    WHERE status = 'running' AND network_id IS NOT NULL;

COMMENT ON INDEX idx_discovery_jobs_one_running_per_network IS
    'At most one running discovery job per registered network (#1307)';
