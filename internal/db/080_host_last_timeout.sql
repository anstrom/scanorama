-- Migration 080: when discovery last got no answer from a host
--
-- timeout_count is meant to count consecutive misses, but only discovery reset
-- it, so it kept counting for a host a scan had seen in between. A silent
-- network now marks its hosts gone after a number of consecutive misses
-- (#1768), which needs the exact count: a miss from before last_seen no longer
-- counts.
--
--   last_timeout_at — the last discovery run that probed the host and got no
--                     answer; NULL when there was none.

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS last_timeout_at TIMESTAMPTZ;

UPDATE hosts h
SET    last_timeout_at = te.recorded_at
FROM   (SELECT host_id, MAX(recorded_at) AS recorded_at
        FROM   host_timeout_events
        GROUP  BY host_id) te
WHERE  te.host_id = h.id
  AND  h.timeout_count > 0
  AND  h.last_timeout_at IS NULL;

-- A host that misses a run but stays up for now gets no event.
COMMENT ON TABLE host_timeout_events IS
    'One row per discovery run for each host that did not respond and is gone after the run';
COMMENT ON COLUMN hosts.last_timeout_at IS 'Last discovery run that probed the host and got no answer';
COMMENT ON COLUMN hosts.timeout_count IS
    'Consecutive discovery runs without an answer up to last_timeout_at; restarts once last_seen is later';
