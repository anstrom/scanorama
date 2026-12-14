-- Migration 038: Host device type
--
-- What kind of device a host is (router, printer, camera, ...). Inferred by the
-- device type classifier (internal/devicetype) after scans and enrichment, or
-- set by hand from the host detail panel.
--
--   device_type            — one of the fixed types below. NULL means the host
--                            has not been classified yet (treated as unknown).
--   device_type_source     — 'inferred' (classifier) or 'manual' (user). The
--                            classifier never overwrites a 'manual' row.
--   device_type_confidence — 0-100 classifier score; NULL for manual values.

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS device_type            VARCHAR(20),
    ADD COLUMN IF NOT EXISTS device_type_source     VARCHAR(10),
    ADD COLUMN IF NOT EXISTS device_type_confidence SMALLINT;

-- Drop-then-add keeps the migration re-runnable (Postgres has no
-- ADD CONSTRAINT IF NOT EXISTS), e.g. on a dev database that applied it
-- under an earlier migration number.
ALTER TABLE hosts
    DROP CONSTRAINT IF EXISTS hosts_device_type_check,
    DROP CONSTRAINT IF EXISTS hosts_device_type_source_check,
    DROP CONSTRAINT IF EXISTS hosts_device_type_confidence_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_device_type_check CHECK (device_type IN (
        'router', 'switch', 'access_point', 'firewall',
        'server', 'workstation', 'laptop', 'hypervisor', 'nas',
        'printer', 'camera', 'phone', 'tablet', 'tv_media',
        'iot', 'smart_home', 'game_console', 'voip',
        'unknown'
    )),
    ADD CONSTRAINT hosts_device_type_source_check
        CHECK (device_type_source IN ('inferred', 'manual')),
    ADD CONSTRAINT hosts_device_type_confidence_check
        CHECK (device_type_confidence BETWEEN 0 AND 100);

CREATE INDEX IF NOT EXISTS idx_hosts_device_type ON hosts (device_type);

COMMENT ON COLUMN hosts.device_type IS
    'Kind of device (router, printer, camera, ...). NULL = not classified yet.';
COMMENT ON COLUMN hosts.device_type_source IS
    'Provenance of device_type: inferred (classifier) or manual (user override).';
COMMENT ON COLUMN hosts.device_type_confidence IS
    'Classifier confidence 0-100 for inferred device types; NULL for manual.';
