-- Migration 054: appliance, climate and energy device types
--
-- Household devices get types of their own (#1409): appliance (washers,
-- dishwashers, ovens, fridges, robot vacuums), climate (panel heaters, heat
-- pumps, air conditioners, thermostats) and energy (EV chargers, solar
-- inverters, home batteries, energy meters). smart_home keeps hubs,
-- bridges, plugs and voice assistants.
--
-- The classifier also gained rules for these types, brand defaults for
-- appliance makers, and fixes for random high ports and double-counted port
-- categories (#1416). As in migration 053, the classifier runs in Go, so
-- this migration clears every inferred type and the device type backfill,
-- which runs at startup and picks up every host whose device_type_source is
-- NULL, reclassifies them with the new rules. Until it finishes the cleared
-- hosts read as unknown. Manual types are left alone.
--
-- SNMP enrichment now also stores sysObjectID (#1208), whose enterprise
-- prefix the classifier scores (Cisco, MikroTik, Synology, HP printers, ...).
-- Hosts get it at their next SNMP enrichment.

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_device_type_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_device_type_check CHECK (device_type IN (
        'router', 'switch', 'access_point', 'firewall',
        'server', 'workstation', 'laptop', 'hypervisor', 'nas',
        'printer', 'camera', 'phone', 'tablet', 'tv_media',
        'appliance', 'climate', 'energy',
        'iot', 'smart_home', 'game_console', 'voip',
        'unknown'
    ));

ALTER TABLE host_snmp_data ADD COLUMN IF NOT EXISTS sys_object_id TEXT;

COMMENT ON COLUMN host_snmp_data.sys_object_id IS
    'SNMP sysObjectID (1.3.6.1.2.1.1.2.0), e.g. .1.3.6.1.4.1.14988.1; NULL when not reported.';

UPDATE hosts
SET    device_type = NULL,
       device_type_source = NULL,
       device_type_confidence = NULL,
       device_type_evidence = NULL
WHERE  device_type_source = 'inferred';
