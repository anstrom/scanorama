ALTER TABLE scan_jobs
    ADD COLUMN smart_stage text,
    ADD COLUMN stage_variant text,
    ADD COLUMN stage_address inet,
    ADD COLUMN address_period bigint,
    ADD COLUMN stage_ports text GENERATED ALWAYS AS
        (CASE WHEN smart_stage IS NOT NULL THEN execution_details->>'ports' END) STORED;

-- The old writer named a single address and stage. Match the target too
-- so a batch with a similar display name cannot supply stage history.
-- Periods are numbered per address. A timestamp at or before the last
-- handover cannot establish ownership, so keep that history undated.
WITH legacy AS (
    SELECT j.id, p.ip_address, CASE WHEN j.created_at > p.changed_at THEN p.period END AS period,
           substring(j.execution_details->>'name' FROM '\[([a-z_]+)\]$') AS stage
    FROM scan_jobs j
    JOIN address_periods p ON host(p.ip_address) = j.execution_details->'scan_targets'->>0
    WHERE j.execution_details->'scan_targets' = jsonb_build_array(host(p.ip_address))
      AND j.execution_details->>'name' = 'Smart Scan: ' || host(p.ip_address) || ' [' ||
          substring(j.execution_details->>'name' FROM '\[([a-z_]+)\]$') || ']'
)
UPDATE scan_jobs j SET
    smart_stage = CASE WHEN l.stage = 'unifi_model' THEN 'device_identification' ELSE l.stage END,
    stage_variant = CASE l.stage WHEN 'device_identification' THEN 'full' WHEN 'unifi_model' THEN l.stage END,
    stage_address = l.ip_address,
    address_period = l.period
FROM legacy l WHERE j.id = l.id AND l.stage IN (
    'os_detection', 'identity_enrichment', 'port_expansion', 'service_scan',
    'device_identification', 'unifi_model', 'refresh', 'full_tcp', 'timing_sample'
);

CREATE INDEX scan_jobs_smart_history ON scan_jobs (stage_address, address_period, smart_stage, created_at DESC)
    WHERE smart_stage IS NOT NULL;
