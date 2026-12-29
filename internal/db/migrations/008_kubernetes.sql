ALTER TABLE certificates
    ADD COLUMN ip_sans inet[],
    ADD COLUMN authority_key_id text;

ALTER TABLE hosts
    ADD COLUMN vip_origin text NOT NULL DEFAULT '' CHECK (vip_origin IN ('', 'user', 'detected')),
    ADD COLUMN kubernetes_role text NOT NULL DEFAULT ''
        CHECK (kubernetes_role IN ('', 'control_plane', 'worker', 'cluster_address', 'service_address')),
    ADD COLUMN kubernetes_group text NOT NULL DEFAULT '',
    ADD COLUMN kubernetes_seen_at timestamptz,
    DROP CONSTRAINT hosts_device_type_check,
    ADD CONSTRAINT hosts_device_type_check
        CHECK (device_type IN (
            'router', 'switch', 'access_point', 'firewall', 'server', 'workstation', 'laptop',
            'hypervisor', 'virtual_machine', 'nas', 'printer', 'camera', 'phone', 'tablet',
            'tv_media', 'appliance', 'climate', 'energy', 'iot', 'smart_home', 'game_console',
            'voip', 'cluster_address', 'service_address', 'unknown'
        ));

UPDATE hosts SET vip_origin = 'user' WHERE is_vip;
CREATE INDEX hosts_kubernetes_group ON hosts (kubernetes_group) WHERE kubernetes_group <> '';
CREATE INDEX certificates_kubernetes ON certificates (host_id) WHERE port IN (6443, 10250);
