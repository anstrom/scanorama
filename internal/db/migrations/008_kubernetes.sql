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

CREATE FUNCTION kubernetes_service(role_name text, transport text, listener integer)
RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE WHEN transport = 'tcp' AND role_name IN ('control_plane', 'worker', 'cluster_address') THEN
        CASE listener
            WHEN 6443 THEN 'kube-apiserver'
            WHEN 10250 THEN 'kubelet'
            WHEN 2379 THEN 'etcd'
            WHEN 2380 THEN 'etcd-peer'
            WHEN 9100 THEN 'node-exporter'
        END
    END
$$;
