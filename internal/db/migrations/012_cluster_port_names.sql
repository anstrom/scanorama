-- The OS that a node's own certificate or the operator names, by product id.
ALTER TABLE hosts ADD COLUMN kubernetes_platform text NOT NULL DEFAULT '';

-- Certificates on port 50000 name Talos nodes. Follow the wider query.
DROP INDEX certificates_kubernetes;
CREATE INDEX certificates_kubernetes ON certificates (host_id) WHERE port IN (6443, 10250, 50000);

DROP FUNCTION kubernetes_service(text, text, integer);

-- Name a node's listeners. The Talos ports need a node known to run Talos.
-- Talos and Cilium names rest on the port number, so a service recognized on
-- the port itself wins, unless it only names the transport. Use detected once:
-- PostgreSQL then inlines the function and skips the lookup for other ports.
CREATE FUNCTION kubernetes_service(role_name text, platform text, transport text, listener integer, detected text)
RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT CASE WHEN transport = 'tcp' AND role_name IN ('control_plane', 'worker', 'cluster_address') THEN
        CASE
            WHEN listener = 6443 THEN 'kube-apiserver'
            WHEN listener = 10250 THEN 'kubelet'
            WHEN listener = 2379 THEN 'etcd'
            WHEN listener = 2380 THEN 'etcd-peer'
            WHEN listener = 9100 THEN 'node-exporter'
            WHEN (listener IN (4240, 4244) OR listener IN (50000, 50001) AND platform = 'talos-linux')
                AND LOWER(COALESCE(detected, '')) IN ('', 'unknown', 'http', 'https', 'ssl', 'tcpwrapped')
                THEN CASE listener
                    WHEN 4240 THEN 'cilium-health'
                    WHEN 4244 THEN 'hubble-peer'
                    WHEN 50000 THEN 'talos-apid'
                    ELSE 'talos-trustd'
                END
        END
    END
$$;
