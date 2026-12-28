-- Where and when SNMP data was read (see migration 102). NULL means unknown: data
-- stored before this migration stays on display, but does not count until the host
-- answers again. The endpoint is UDP 161.
ALTER TABLE host_snmp_data ADD COLUMN IF NOT EXISTS origin evidence_origin;

-- A record of a port says what runs there only in the period it was read in, also
-- after its scan was deleted (migration 089).
ALTER TABLE retained_port_states ADD COLUMN IF NOT EXISTS origin evidence_origin;

CREATE OR REPLACE VIEW port_observations AS
SELECT id, job_id, host_id, port, protocol, state,
       service_name, service_version, service_product, banner, scanned_at,
       CASE WHEN state = 'open' THEN scanned_at END AS first_open_at,
       CASE WHEN state = 'open' THEN job_id END     AS first_open_job_id,
       origin
FROM port_scans
UNION ALL
SELECT id, NULL::uuid, host_id, port, protocol, state,
       service_name, service_version, service_product, banner, scanned_at,
       first_open_at, first_open_job_id, origin
FROM retained_port_states;

COMMENT ON COLUMN port_scans.scanned_at IS
    'When the scan found the port in this state; when the result was stored if that is unknown (origin is NULL)';

-- current_ports of migration 102, with what tells whether a record of the port is one
-- of the device that is there now: the address and its period, when the port was last
-- found closed in it, and the MAC, which is NULL for a floating address.
CREATE OR REPLACE VIEW current_ports AS
SELECT h.id AS host_id, p.port, p.transport, p.state, p.service, p.observed_at,
       p.ip_address, p.period, p.closed_at, CASE WHEN NOT h.is_vip THEN h.mac_address END AS mac
FROM hosts h
JOIN address_periods held ON held.ip_address = h.ip_address
JOIN address_ports p ON p.ip_address = h.ip_address AND p.period = held.period
WHERE NOT h.ip_vacated
  AND (h.is_vip OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id));
