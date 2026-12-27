-- Migration 091: when each host was last port-scanned (#1394)
--
-- No scan table says it reliably. A scan stores port rows only for the ports
-- nmap lists, and a timing only when nmap's start and end times differ, so a
-- quick scan that found every port closed can leave neither. The scan that
-- stores a host's results now records it on the host.

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS last_port_scan_at    TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_port_scan_ports INTEGER CHECK (last_port_scan_ports > 0);

COMMENT ON COLUMN hosts.last_port_scan_at IS
    'Latest time a scan stored port results for the host; NULL if none ever did';
COMMENT ON COLUMN hosts.last_port_scan_ports IS
    'Ports that scan probed; NULL when not recorded';

-- What the history still shows. Only a timing knows how many ports were probed.
WITH evidence AS (
    SELECT t.host_id, COALESCE(j.completed_at, j.started_at) AS scanned_at, t.port_count AS ports
    FROM host_scan_timings t JOIN scan_jobs j ON j.id = t.job_id
    UNION ALL
    SELECT host_id, MAX(scanned_at), NULL FROM port_scans GROUP BY host_id
    UNION ALL
    SELECT host_id, timing_completed_at, port_count FROM retained_host_history
    WHERE timing_job_id IS NOT NULL
    UNION ALL
    SELECT host_id, MAX(scanned_at), NULL FROM retained_port_states GROUP BY host_id
), latest AS (
    SELECT DISTINCT ON (host_id) host_id, scanned_at, ports
    FROM evidence
    WHERE scanned_at IS NOT NULL
    ORDER BY host_id, scanned_at DESC, ports NULLS LAST
)
UPDATE hosts h
SET last_port_scan_at = latest.scanned_at, last_port_scan_ports = latest.ports
FROM latest
WHERE h.id = latest.host_id AND h.last_port_scan_at IS NULL;
