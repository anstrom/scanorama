-- OS and service detection take a fixed time per host, however few ports a scan
-- has. Such a scan says nothing about how fast the host answers, so it must not
-- set or clear the slow flag.
CREATE FUNCTION scan_has_fixed_cost(details jsonb) RETURNS boolean
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT scan_uses_service_detection(details)
        OR COALESCE(details->>'os_detection' = 'true', false)
$$;

CREATE OR REPLACE VIEW latest_host_scan_timing AS
SELECT DISTINCT ON (t.host_id) t.host_id, t.duration_ms, t.port_count,
    t.duration_ms::double precision / t.port_count::double precision AS ms_per_port,
    t.duration_ms >= 10000 AND t.duration_ms::bigint >= 100::bigint * t.port_count AS slow
FROM (
    SELECT s.host_id, s.duration_ms, s.port_count, j.completed_at, j.id AS job_id
    FROM host_scan_timings s
    JOIN scan_jobs j ON j.id = s.job_id
    WHERE j.status = 'completed' AND NOT scan_has_fixed_cost(j.execution_details)
    UNION ALL
    SELECT host_id, duration_ms, port_count, timing_completed_at, timing_job_id
    FROM retained_host_history
    WHERE duration_ms IS NOT NULL
) t
ORDER BY t.host_id, t.completed_at DESC NULLS LAST, t.job_id DESC;

-- Retention may already have kept the timing of such a scan.
UPDATE retained_host_history r
SET timing_job_id = NULL, timing_completed_at = NULL, duration_ms = NULL, port_count = NULL
FROM scan_jobs j
WHERE j.id = r.timing_job_id AND scan_has_fixed_cost(j.execution_details);
