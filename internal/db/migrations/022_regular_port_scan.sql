ALTER TABLE hosts
    ADD COLUMN regular_port_scan evidence_origin,
    ADD COLUMN regular_port_scan_no_open boolean NOT NULL DEFAULT false;

-- RegularPortScanMinPorts in scans.go defines the threshold for an ordinary
-- scan. Timing samples count summarized ports that produced no result rows.
WITH coverage_sources AS (
    SELECT h.id, h.ip_address, h.mac_address, p.period, j.id AS job_id,
        max((ps.origin).observed_at) AS port_observed_at,
        COALESCE(j.completed_at, j.started_at) AS job_observed_at,
        NOT bool_or(ps.state = 'open') AS no_open,
        count(*) >= 100 OR j.smart_stage IN ('port_expansion', 'full_tcp') AS qualifies
    FROM port_scans ps
    JOIN scan_jobs j ON j.id = ps.job_id
    JOIN hosts h ON h.id = ps.host_id AND h.ip_address = (ps.origin).address
    JOIN address_periods p ON p.ip_address = h.ip_address AND p.period = (ps.origin).period
    WHERE j.status = 'completed' AND NOT h.ip_vacated
      AND COALESCE(j.smart_stage, '') NOT IN
          ('os_detection', 'identity_enrichment', 'device_identification', 'service_scan')
    GROUP BY h.id, p.period, j.id
    UNION ALL
    SELECT h.id, h.ip_address, h.mac_address, p.period, j.id,
        NULL::timestamptz, COALESCE(j.completed_at, j.started_at), NULL::boolean, true
    FROM host_scan_timings timing
    JOIN scan_jobs j ON j.id = timing.job_id
    JOIN hosts h ON h.id = timing.host_id
    JOIN address_periods p ON p.ip_address = h.ip_address
    WHERE j.status = 'completed' AND j.started_at > p.changed_at AND NOT h.ip_vacated
      AND COALESCE(j.smart_stage, '') NOT IN
          ('os_detection', 'identity_enrichment', 'device_identification', 'service_scan')
      AND (timing.port_count >= 100
          OR (timing.port_count > 0 AND j.smart_stage IN ('port_expansion', 'full_tcp')))
      AND ((j.stage_address = h.ip_address AND j.address_period = p.period)
        OR (j.stage_address IS NULL AND jsonb_typeof(j.execution_details->'scan_targets') = 'array'
            AND (j.execution_details->'scan_targets') ? host(h.ip_address)))
), per_job AS (
    -- A timing sample can qualify the job even if nmap emitted few port
    -- rows. Only those rows can establish that none of its ports were open.
    SELECT id, ip_address, mac_address, period,
        COALESCE(max(port_observed_at), max(job_observed_at)) AS observed_at,
        COALESCE(bool_and(no_open), false) AS no_open
    FROM coverage_sources
    GROUP BY id, ip_address, mac_address, period, job_id
    HAVING bool_or(qualifies)
), latest AS (
    SELECT DISTINCT ON (id) * FROM per_job
    WHERE observed_at IS NOT NULL
    ORDER BY id, observed_at DESC, no_open DESC
)
UPDATE hosts h
SET regular_port_scan = ROW(l.ip_address, l.mac_address, l.observed_at, l.period)::evidence_origin,
    regular_port_scan_no_open = l.no_open
FROM latest l WHERE h.id = l.id;
