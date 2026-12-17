-- Migration 047: index for the latest state of each host, port and protocol
--
-- Open-port counts and filters read the latest port_scans row per host, port
-- and protocol (currentPortScans in port_state_sql.go). Its DISTINCT ON sorts
-- by this key; without a matching index every dashboard summary sorted the
-- whole table, which keeps a row for every scan ever run.

CREATE INDEX IF NOT EXISTS idx_port_scans_latest_state
    ON port_scans (host_id, port, (COALESCE(protocol, 'tcp')), scanned_at DESC NULLS LAST, id DESC);
