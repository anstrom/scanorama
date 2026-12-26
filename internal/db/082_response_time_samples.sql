-- Migration 082: how many response times a host's average covers
--
-- The average was computed with discovery_count as the number of response
-- times. That counts every sighting, also those without a response time, so
-- they were averaged in as 0 ms, and each update rounded the average down
-- (#1906).
--
--   response_time_count  — the response times discovery measured
--   response_time_sum_ms — their sum; with the count it gives the average
--                          without adding up rounding errors

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS response_time_count  INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS response_time_sum_ms BIGINT  NOT NULL DEFAULT 0;

-- How many response times a stored average covers is unknown, so the count stays
-- 0 and the next measurement starts a new mean. Until then the average must at
-- least lie between the measured minimum and maximum.
UPDATE hosts
SET    response_time_avg_ms = LEAST(GREATEST(response_time_avg_ms, response_time_min_ms), response_time_max_ms)
WHERE  response_time_avg_ms NOT BETWEEN response_time_min_ms AND response_time_max_ms;

COMMENT ON COLUMN hosts.response_time_count IS
    'Response times measured since migration 082; sightings without one are not counted';
COMMENT ON COLUMN hosts.response_time_sum_ms IS 'Sum of the response times in response_time_count (ms)';
COMMENT ON COLUMN hosts.response_time_avg_ms IS
    'response_time_sum_ms / response_time_count, rounded; an older average while the count is 0 (ms)';
