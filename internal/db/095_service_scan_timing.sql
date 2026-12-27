-- Migration 095: service detection measures extra work, not just port speed (#2116).
-- Use the options saved with the job. A profile can change after a scan.
-- Aggressive and comprehensive scans include service detection implicitly.
CREATE OR REPLACE FUNCTION scan_uses_service_detection(details jsonb)
RETURNS boolean LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT COALESCE(details->>'scan_type' IN ('aggressive', 'comprehensive'), false)
        OR COALESCE(details->'run_options'->>'service_detection' = 'true', false)
$$;

-- A partially purged job can still identify a retained service timing.
-- Keep the first scan and leave older timings with no surviving job alone.
UPDATE retained_host_history h
SET timing_job_id = NULL, timing_completed_at = NULL, duration_ms = NULL, port_count = NULL
FROM scan_jobs j
WHERE h.timing_job_id = j.id AND scan_uses_service_detection(j.execution_details);

-- Filter before choosing the latest sample so a service scan can neither set
-- nor clear the slow flag. Per-scan history still reads host_scan_timings.
CREATE OR REPLACE VIEW latest_host_scan_timing AS
SELECT DISTINCT ON (t.host_id) t.host_id, t.duration_ms, t.port_count,
       t.duration_ms::double precision / t.port_count AS ms_per_port,
       t.duration_ms >= 10000 AND t.duration_ms::bigint >= 100::bigint * t.port_count AS slow
FROM (
    SELECT s.host_id, s.duration_ms, s.port_count, j.completed_at, j.id AS job_id
    FROM host_scan_timings s JOIN scan_jobs j ON j.id = s.job_id
    WHERE j.status = 'completed' AND NOT scan_uses_service_detection(j.execution_details)
    UNION ALL
    SELECT host_id, duration_ms, port_count, timing_completed_at, timing_job_id
    FROM retained_host_history
    WHERE duration_ms IS NOT NULL
) t
ORDER BY t.host_id, t.completed_at DESC NULLS LAST, t.job_id DESC;
