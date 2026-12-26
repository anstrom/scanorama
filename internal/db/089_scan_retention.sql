-- Migration 089: keep the current inventory apart from expired scan history (#1769)
--
-- A host's current ports and its slow classification were only ever derived from
-- port_scans and host_scan_timings, which go when their scan job is deleted.
-- The retention task first copies the latest values here, so deleting expired
-- history does not change them. This migration deletes and copies nothing: the
-- tables stay empty until a cleanup removes something.

-- The latest purged observation of each host, port and protocol. The column
-- types match port_scans, so that both can be read through port_observations. A
-- scan that is gone has no scan_jobs row, so the job IDs are no foreign keys.
CREATE TABLE IF NOT EXISTS retained_port_states (
    host_id           UUID         NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    port              INTEGER      NOT NULL,
    protocol          VARCHAR(10)  NOT NULL,
    id                UUID         NOT NULL,
    state             VARCHAR(20)  NOT NULL,
    service_name      VARCHAR(100),
    service_version   VARCHAR(255),
    service_product   VARCHAR(255),
    banner            TEXT,
    scanned_at        TIMESTAMPTZ,
    first_open_at     TIMESTAMPTZ,
    first_open_job_id UUID,
    PRIMARY KEY (host_id, port, protocol)
);

COMMENT ON TABLE retained_port_states IS
    'Latest port state from scan history the retention task deleted; newer port_scans rows supersede it';
COMMENT ON COLUMN retained_port_states.first_open_at IS
    'When a deleted scan first saw the port open';

-- What else a host's deleted scans still say about it: which scan was its first
-- (a port open in that scan is not a new service) and its latest completed timing.
CREATE TABLE IF NOT EXISTS retained_host_history (
    host_id             UUID PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    first_job_id        UUID,
    first_scanned_at    TIMESTAMPTZ,
    timing_job_id       UUID,
    timing_completed_at TIMESTAMPTZ,
    duration_ms         INTEGER,
    port_count          INTEGER
);

COMMENT ON TABLE retained_host_history IS
    'First scan and latest completed timing from scan history the retention task deleted';

-- Set once the retention task has deleted the results of at least one host. A
-- scan other hosts still need keeps its row; it goes when no results are left.
ALTER TABLE scan_jobs ADD COLUMN IF NOT EXISTS results_purged_at TIMESTAMPTZ;

COMMENT ON COLUMN scan_jobs.results_purged_at IS
    'When the retention task last deleted results of this scan; NULL if it never did';

CREATE INDEX IF NOT EXISTS idx_scan_jobs_results_purged
    ON scan_jobs (results_purged_at) WHERE results_purged_at IS NOT NULL;

-- Everything known about ports. For a retained row job_id is NULL.
CREATE OR REPLACE VIEW port_observations AS
SELECT id, job_id, host_id, port, protocol, state,
       service_name, service_version, service_product, banner, scanned_at,
       CASE WHEN state = 'open' THEN scanned_at END AS first_open_at,
       CASE WHEN state = 'open' THEN job_id END     AS first_open_job_id
FROM port_scans
UNION ALL
SELECT id, NULL::uuid, host_id, port, protocol, state,
       service_name, service_version, service_product, banner, scanned_at,
       first_open_at, first_open_job_id
FROM retained_port_states;

-- As in migration 059, but the latest timing may be a retained one.
CREATE OR REPLACE VIEW latest_host_scan_timing AS
SELECT DISTINCT ON (t.host_id) t.host_id, t.duration_ms, t.port_count,
       t.duration_ms::double precision / t.port_count AS ms_per_port,
       t.duration_ms >= 10000 AND t.duration_ms::bigint >= 100::bigint * t.port_count AS slow
FROM (
    SELECT s.host_id, s.duration_ms, s.port_count, j.completed_at, j.id AS job_id
    FROM host_scan_timings s JOIN scan_jobs j ON j.id = s.job_id
    WHERE j.status = 'completed'
    UNION ALL
    SELECT host_id, duration_ms, port_count, timing_completed_at, timing_job_id
    FROM retained_host_history
    WHERE duration_ms IS NOT NULL
) t
ORDER BY t.host_id, t.completed_at DESC NULLS LAST, t.job_id DESC;
