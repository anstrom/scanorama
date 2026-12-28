-- Where and when SNMP data was read (see migration 102). NULL means unknown: data
-- stored before this migration stays on display, but does not count until the host
-- answers again. The endpoint is UDP 161.
ALTER TABLE host_snmp_data ADD COLUMN IF NOT EXISTS origin evidence_origin;
