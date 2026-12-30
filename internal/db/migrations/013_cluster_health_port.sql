-- Add Cilium's health port to the profiles that cover cluster ports. Among
-- addresses with one API certificate, it shows which one is the node.
UPDATE scan_profiles SET ports = 'T:' || (
        SELECT string_agg(tcp.port, ',' ORDER BY split_part(tcp.port, '-', 1)::int)
        FROM (SELECT DISTINCT unnest(
            string_to_array(substring(ports FROM '^T:([0-9,-]+),U:'), ',') || ARRAY['4240']) AS port) tcp
    ) || substring(ports FROM ',U:.*$')
WHERE built_in AND ports ~ '^T:[0-9,-]+,U:' AND id IN ('device-identification', 'generic', 'linux-server',
    'linux-workstation', 'macos', 'windows-server', 'windows-workstation');
