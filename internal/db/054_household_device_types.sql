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

UPDATE hosts
SET    device_type = NULL,
       device_type_source = NULL,
       device_type_confidence = NULL,
       device_type_evidence = NULL
WHERE  device_type_source = 'inferred';
