-- One measurement per host and run, including hosts whose ports were all
-- summarized by the scanner and therefore have no individual port rows.
CREATE TABLE IF NOT EXISTS host_scan_timings (
    job_id UUID NOT NULL REFERENCES scan_jobs(id) ON DELETE CASCADE,
    host_id UUID NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    duration_ms INTEGER NOT NULL CHECK (duration_ms > 0),
    port_count INTEGER CHECK (port_count > 0),
    PRIMARY KEY (job_id, host_id)
);
CREATE INDEX IF NOT EXISTS host_scan_timings_host ON host_scan_timings(host_id);

-- Older reports repeated the duration per port. Recover the denominator
-- for explicit single-protocol port lists, merging overlapping ranges.
-- Leave it unknown for defaults, mixed protocols and unrecognized specs.
WITH specs AS (
    SELECT id, replace(execution_details->>'ports', ' ', '') AS ports
    FROM scan_jobs
    WHERE execution_details->'run_options'->>'udp_scan' IS DISTINCT FROM 'true'
), ranges AS (
    SELECT id, range_agg(CASE WHEN lo <= hi THEN int4range(lo, hi, '[]') END) AS ports
    FROM specs CROSS JOIN LATERAL regexp_split_to_table(ports, ',') part
    CROSS JOIN LATERAL (
        SELECT CASE WHEN part ~ '^[0-9]{1,5}(-[0-9]{1,5})?$' THEN split_part(part,'-',1)::int END lo,
               CASE WHEN part ~ '^[0-9]{1,5}(-[0-9]{1,5})?$' THEN split_part(part,'-',-1)::int END hi
    ) bounds
    GROUP BY id
    HAVING bool_and(coalesce(lo BETWEEN 1 AND hi AND hi <= 65535, false))
), counts AS (
    SELECT id, sum(upper(r) - lower(r)) AS n FROM ranges, unnest(ports) r GROUP BY id
)
INSERT INTO host_scan_timings(job_id, host_id, duration_ms, port_count)
SELECT p.job_id, p.host_id, max(p.scan_duration_ms), c.n
FROM port_scans p LEFT JOIN counts c ON c.id = p.job_id
WHERE p.scan_duration_ms > 0
GROUP BY p.job_id, p.host_id, c.n
ON CONFLICT DO NOTHING;

-- The minimum duration avoids classifying a tiny scan by second-resolution timestamps.
CREATE OR REPLACE VIEW latest_host_scan_timing AS
SELECT DISTINCT ON (t.host_id) t.host_id, t.duration_ms, t.port_count,
       t.duration_ms::double precision / t.port_count AS ms_per_port,
       t.duration_ms >= 10000 AND t.duration_ms::bigint >= 100::bigint * t.port_count AS slow
FROM host_scan_timings t JOIN scan_jobs j ON j.id = t.job_id
WHERE j.status = 'completed'
ORDER BY t.host_id, j.completed_at DESC NULLS LAST, j.id DESC;
