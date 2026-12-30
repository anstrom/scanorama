-- Preserve the earliest open sighting after the latest closure in the
-- current address period so purging old port_scans does not hide a reopened
-- port from Smart Scan's openedSinceSQL check.
ALTER TABLE retained_port_states
    ADD COLUMN reopened_at timestamp with time zone;

COMMENT ON COLUMN retained_port_states.reopened_at IS
    'Earliest open sighting of this port after the latest closure in the current address period, preserved when older port_scans are purged';

CREATE OR REPLACE VIEW public.port_observations AS
SELECT port_scans.id,
    port_scans.job_id,
    port_scans.host_id,
    port_scans.port,
    port_scans.protocol,
    port_scans.state,
    port_scans.service_name,
    port_scans.service_version,
    port_scans.service_product,
    port_scans.banner,
    port_scans.scanned_at,
    CASE
        WHEN (port_scans.state)::text = 'open'::text THEN port_scans.scanned_at
        ELSE NULL::timestamp with time zone
    END AS first_open_at,
    CASE
        WHEN (port_scans.state)::text = 'open'::text THEN port_scans.job_id
        ELSE NULL::uuid
    END AS first_open_job_id,
    port_scans.origin,
    CASE
        WHEN (port_scans.state)::text = 'open'::text THEN port_scans.scanned_at
        ELSE NULL::timestamp with time zone
    END AS reopened_at
FROM public.port_scans
UNION ALL
SELECT retained_port_states.id,
    NULL::uuid AS job_id,
    retained_port_states.host_id,
    retained_port_states.port,
    retained_port_states.protocol,
    retained_port_states.state,
    retained_port_states.service_name,
    retained_port_states.service_version,
    retained_port_states.service_product,
    retained_port_states.banner,
    retained_port_states.scanned_at,
    retained_port_states.first_open_at,
    retained_port_states.first_open_job_id,
    retained_port_states.origin,
    retained_port_states.reopened_at
FROM public.retained_port_states;
