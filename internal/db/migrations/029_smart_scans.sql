-- One row per Smart Scan of one host. Its scan jobs point here, so they stay together
-- after smart_scan_runs, which keeps only the last few runs of a host, drops the run.
-- state is the result of a run as the scan list shows it: a run that ended before its
-- checks were through is failed, with the end_reason. NULL when the scan jobs alone decide.
CREATE TABLE smart_scans (
    id uuid PRIMARY KEY,
    host_id uuid REFERENCES hosts(id) ON DELETE SET NULL,
    address inet NOT NULL,
    address_period bigint NOT NULL,
    source text,
    started_by jsonb,
    state text CHECK (state IN ('running', 'done', 'failed', 'stopped', 'interrupted')),
    end_reason text,
    no_answer boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz
);
CREATE INDEX smart_scans_host ON smart_scans (host_id);

-- New nullable columns without a default leave the existing rows as they are.
ALTER TABLE scan_jobs
    ADD COLUMN smart_scan_id uuid REFERENCES smart_scans(id) ON DELETE SET NULL,
    ADD COLUMN started_by jsonb;

-- Only recorded links are taken over. Older steps without one stay on their own.
INSERT INTO smart_scans (id, host_id, address, address_period, source, state, end_reason, created_at, finished_at)
SELECT id, host_id, address, address_period, 'api',
    CASE WHEN state = 'done' AND report->>'end_reason' <> '' THEN 'failed' ELSE state END,
    NULLIF(report->>'end_reason', ''), started_at, finished_at
FROM smart_scan_runs;

UPDATE scan_jobs j SET smart_scan_id = s.run_id
FROM smart_scan_run_steps s WHERE s.scan_id = j.id;

CREATE INDEX scan_jobs_smart_scan ON scan_jobs (smart_scan_id) WHERE smart_scan_id IS NOT NULL;
