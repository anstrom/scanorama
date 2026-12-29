-- Add the ports of the Kubernetes and Talos rules of the device type classifier
-- to the identification profile, the generic one and the OS profiles covering it.
UPDATE scan_profiles SET ports = 'T:' || (
        SELECT string_agg(tcp.port, ',' ORDER BY split_part(tcp.port, '-', 1)::int)
        FROM (SELECT DISTINCT unnest(
            string_to_array(substring(ports FROM '^T:([0-9,-]+),U:'), ',')
            || ARRAY['2379', '6443', '10250', '10256', '50000']) AS port) tcp
    ) || substring(ports FROM ',U:.*$')
WHERE built_in AND ports ~ '^T:[0-9,-]+,U:' AND id IN ('device-identification', 'generic', 'linux-server',
    'linux-workstation', 'macos', 'windows-server', 'windows-workstation');
