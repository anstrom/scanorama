-- Only change rows that still match their shipped values after migrations 003,
-- 005 and 013. Timestamps alone cannot detect a direct SQL edit.
WITH shipped(id, name, description, os_family, os_pattern, ports, scan_type, timing, scripts, options, priority) AS (
    VALUES
    ('device-identification', 'Device identification',
     'Probes the ports the device type classifier has rules for (media, smart home, cameras, printers, network gear) with service detection and page titles. Used by smart scan for hosts whose device type is unknown or uncertain.',
     '{}'::text[], '{}'::text[],
        'T:22,23,25,53,80,88,135,139,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,' ||
         '2379,3074,3260,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,6053,6379,6443,6466,6467,6668,' ||
         '7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9100,9295,10250,10256,21064,27017,' ||
         '32400,34567,37777,49152,50000,51826,62078,U:53,67,161,500,631,1194,1900,3074,4500,5060,5683,10001',
     'syn', 'normal', '{http-title}'::text[], '{"os_detection": false, "service_detection": true, "max_rate_pps": 10}'::jsonb, 0),
    ('generic', 'Generic',
     'Default scan for unknown OS',
     '{}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,' ||
         '1433,1883,2049,2379,3000,3074,3128,3260,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,6053,' ||
         '6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,' ||
         '9100,9295,10250,10256,21064,27017,32400,34567,37777,49152,50000,51826,62078,U:53,123,161,500,1900,5353,' ||
         '10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 10),
    ('linux-server', 'Linux Server',
     'Comprehensive scan for Linux servers',
     '{linux}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,465,502,515,548,554,587,631,636,873,902,993,' ||
         '1400,1433,1883,2049,2379,3000,3074,3128,3260,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,' ||
         '6053,6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,' ||
         '9000,9100,9200,9295,9300,10250,10256,21064,27017,32400,34567,37777,49152,50000,51826,62078,U:53,111,123,' ||
         '161,162,500,514,1900,2049,5353,10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 90),
    ('macos', 'macOS',
     'Scan for macOS systems',
     '{macos}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,' ||
         '1433,1883,2049,2379,3000,3074,3128,3260,3283,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,' ||
         '6053,6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,' ||
         '9000,9100,9295,10250,10256,21064,27017,32400,34567,37777,49152,50000,51826,62078,U:53,123,161,500,631,' ||
         '1900,5353,10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 85),
    ('windows-server', 'Windows Server',
     'Comprehensive scan for Windows servers',
     '{windows}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,464,465,502,515,548,554,587,593,631,636,873,' ||
         '902,993,1400,1433,1883,2049,2379,3000,3074,3128,3260,3268,3269,3306,3389,3689,4070,4240,5000,5060,5061,' ||
         '5432,5900,5985,5986,6053,6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,' ||
         '8554,8728,8729,8883,9000,9100,9295,10250,10256,21064,27017,32400,34567,37777,49152,49153-49157,50000,' ||
         '51826,62078,U:53,88,123,137,138,161,162,389,445,500,1900,4500,5353,10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 90),
    ('linux-workstation', 'Linux Workstation',
     'Scan for Linux workstations',
     '{linux}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,' ||
         '1433,1883,2049,2379,3000,3074,3128,3260,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,6053,' ||
         '6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,' ||
         '9100,9295,10250,10256,21064,27017,32400,34567,37777,49152,50000,51826,62078,U:53,123,161,500,631,1900,' ||
         '5353,10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 80),
    ('windows-workstation', 'Windows Workstation',
     'Scan for Windows workstations',
     '{windows}'::text[], '{}'::text[],
        'T:21,22,23,25,53,80,88,110,111,135,139,143,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,' ||
         '1433,1883,2049,2379,3000,3074,3128,3260,3306,3389,3689,4070,4240,5000,5060,5061,5432,5900,5985,6053,' ||
         '6379,6443,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9000,' ||
         '9100,9295,10250,10256,21064,27017,32400,34567,37777,49152,49153-49155,50000,51826,62078,U:53,123,137,' ||
         '138,161,500,1900,5353,10001',
     'syn', 'normal', '{}'::text[], '{"os_detection": false}'::jsonb, 80),
    ('template-iot-embedded', 'IoT / Embedded',
     'Port scan for IoT devices, embedded systems, and industrial equipment. Covers Telnet, Modbus, MQTT.',
     NULL::text[], NULL::text[],
        '22,23,80,443,502,1883,8883',
     'connect', 'polite', NULL::text[], NULL::jsonb, 0),
    ('template-linux-standard', 'Linux Standard',
     'Standard port scan for Linux/Unix hosts. Covers common services: SSH, web, NFS, databases.',
     NULL::text[], NULL::text[],
        '22,80,443,111,2049,3306,5432,8080,8443',
     'connect', 'normal', NULL::text[], NULL::jsonb, 0),
    ('template-network-device', 'Network Device',
     'Port scan tuned for switches, routers, and managed appliances. Includes SNMP and Netconf.',
     NULL::text[], NULL::text[],
        '22,23,80,161,443,830',
     'connect', 'polite', NULL::text[], NULL::jsonb, 0)
), untouched AS MATERIALIZED (
    SELECT p.id
    FROM scan_profiles p
    JOIN shipped s ON s.id = p.id
    WHERE p.built_in AND p.created_at = p.updated_at
      AND (p.name, p.description, p.os_family, p.os_pattern, p.ports, p.scan_type,
           p.timing, p.scripts, p.options, p.priority)
          IS NOT DISTINCT FROM
          (s.name, s.description, s.os_family, s.os_pattern, s.ports, s.scan_type,
           s.timing, s.scripts, s.options, s.priority)
    FOR UPDATE OF p
), replacements(old_id, new_id) AS (
    VALUES
        ('linux-workstation', 'linux-server'),
        ('windows-workstation', 'windows-server'),
        ('template-iot-embedded', 'device-identification'),
        ('template-linux-standard', 'linux-server')
), removed AS (
    DELETE FROM scan_profiles p
    USING untouched u, replacements r
    WHERE p.id = u.id AND p.id = r.old_id
    RETURNING p.id, r.new_id
), revised AS (
    UPDATE scan_profiles p
    SET name = CASE p.id
            WHEN 'linux-server' THEN 'Linux'
            WHEN 'windows-server' THEN 'Windows'
            ELSE p.name
        END,
        description = CASE p.id
            WHEN 'linux-server' THEN 'Scan for Linux computers, including servers and workstations.'
            WHEN 'windows-server' THEN 'Scan for Windows computers, including servers and workstations.'
            WHEN 'template-network-device' THEN 'Scan for switches, routers, and managed appliances. Includes NETCONF over SSH.'
            ELSE p.description
        END,
        ports = CASE p.id
            WHEN 'template-network-device' THEN '22,23,80,443,830'
            ELSE 'T:' || (
                SELECT string_agg(tcp.port, ',' ORDER BY split_part(tcp.port, '-', 1)::int)
                FROM (
                    SELECT DISTINCT unnest(
                        string_to_array(substring(p.ports FROM '^T:([0-9,-]+),U:'), ',')
                        || ARRAY['2380', '4244', '50001']) AS port
                ) tcp
            ) || substring(p.ports FROM ',U:.*$')
        END
    FROM untouched u
    WHERE p.id = u.id AND p.id NOT IN (SELECT old_id FROM replacements)
)
-- Only remap schedules for profiles actually removed. Use automatic selection
-- if the replacement is missing in this installation. The scan_jobs FK clears
-- the old profile ID but keeps the job and its saved configuration and results.
UPDATE scheduled_jobs j
SET config = jsonb_set(j.config, '{profile_id}', to_jsonb(
        CASE WHEN p.id IS NULL THEN 'auto' ELSE r.new_id END)),
    updated_at = now()
FROM removed r
LEFT JOIN scan_profiles p ON p.id = r.new_id
WHERE j.type = 'scan' AND j.config->>'profile_id' = r.id;
