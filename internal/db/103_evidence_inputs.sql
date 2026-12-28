-- Where and when SNMP data was read (see migration 102). NULL means unknown: data
-- stored before this migration stays on display, but does not count until the host
-- answers again. The endpoint is UDP 161.
ALTER TABLE host_snmp_data ADD COLUMN IF NOT EXISTS origin evidence_origin;

COMMENT ON COLUMN port_scans.scanned_at IS
    'When the scan found the port in this state; when the result was stored if that is unknown (origin is NULL)';
