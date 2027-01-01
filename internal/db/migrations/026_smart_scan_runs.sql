CREATE TABLE smart_scan_runs (
    id uuid PRIMARY KEY,
    host_id uuid NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    address inet NOT NULL,
    address_period bigint NOT NULL,
    state text NOT NULL CHECK (state IN ('running', 'done', 'failed', 'stopped', 'interrupted')),
    started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    finished_at timestamptz,
    report jsonb NOT NULL
);

CREATE UNIQUE INDEX smart_scan_runs_active_host ON smart_scan_runs(host_id) WHERE state = 'running';
CREATE INDEX smart_scan_runs_latest ON smart_scan_runs(host_id, started_at DESC, id DESC);

CREATE TABLE smart_scan_run_steps (
    run_id uuid NOT NULL REFERENCES smart_scan_runs(id) ON DELETE CASCADE,
    stage text NOT NULL,
    variant text NOT NULL,
    scan_id uuid UNIQUE REFERENCES scan_jobs(id) ON DELETE SET NULL,
    outcome text NOT NULL CHECK (outcome IN ('running', 'done', 'failed')),
    check_outcomes jsonb NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (run_id, stage, variant)
);
