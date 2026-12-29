ALTER TABLE hosts
    DROP CONSTRAINT hosts_device_type_check,
    ADD CONSTRAINT hosts_device_type_check
        CHECK (device_type IN (
            'router', 'switch', 'access_point', 'firewall', 'server', 'workstation', 'laptop',
            'hypervisor', 'virtual_machine', 'nas', 'printer', 'camera', 'phone', 'tablet',
            'tv_media', 'appliance', 'climate', 'energy', 'iot', 'smart_home', 'game_console',
            'voip', 'unknown'
        ));
