-- Migration 056: built-in "Device identification" scan profile
--
-- The device type classifier has port rules for about 70 identifying ports
-- (AirPlay, Chromecast, Sonos, HomeKit, cameras, printers, MikroTik, ...),
-- but the Generic profile most scans use probes few of them (#1415). This
-- profile scans the classifier's whole port set, TCP and UDP
-- (devicetype.IdentificationPortSpec: every port rule plus the web UI ports
-- 80, 443, 8080 and 8443, whose page titles the classifier reads), with
-- service detection and the http-title script, at polite timing so fragile
-- embedded devices are not flooded, and without OS detection. Smart scan
-- runs it for hosts whose device type is unknown or low confidence.
--
-- The UDP ports need a SYN-capable scan (raw sockets on the nmap binary).

INSERT INTO scan_profiles
    (id, name, description, os_family, os_pattern, ports, scan_type, timing, scripts, options, priority, built_in)
VALUES (
    'device-identification',
    'Device identification',
    'Probes the ports the device type classifier has rules for (media, smart home, cameras, printers, '
        || 'network gear) with service detection and page titles. Used by smart scan for hosts whose '
        || 'device type is unknown or uncertain.',
    ARRAY[]::TEXT[],
    ARRAY[]::TEXT[],
    -- One line: a unit test compares it with devicetype.IdentificationPortSpec().
    'T:22,23,25,53,80,88,135,139,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,1883,2049,3074,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6466,6467,6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9100,9295,21064,27017,32400,34567,37777,49152,51826,62078,U:53,67,161,500,631,1194,1900,3074,4500,5060,5683,10001',
    'syn',
    'polite',
    ARRAY['http-title']::TEXT[],
    '{"os_detection": false, "service_detection": true}'::jsonb,
    0,
    TRUE
)
ON CONFLICT (id) DO NOTHING;

-- Generic, the default profile for hosts of unknown OS, gains the cheap TCP
-- ports with strong device type signals: RTSP cameras (554), IPP and
-- JetDirect printers (631, 9100), Sonos (1400), AirPlay (5000, 7000, 7100,
-- 49152), Chromecast (8008, 8009), Roku (8060), Home Assistant (8123) and
-- Apple lockdownd (62078). 37777 (Dahua) is left out: it is in the Linux
-- ephemeral port range, and alone it would read a random listener as a
-- camera. Only an unchanged Generic is updated.
UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,143,443,445,554,631,1400,3389,5000,7000,7100,8008,8009,8060,8080,8123,8443,9100,49152,62078,U:53,123,161,500',
       updated_at = NOW()
WHERE  id = 'generic'
  AND  ports = 'T:21,22,23,25,53,80,110,143,443,445,3389,8080,8443,U:53,123,161,500';

-- The classifier gained HTTP page titles as a signal and new port rules. As
-- in migrations 053 and 054, inferred types are cleared so the startup
-- device type backfill reclassifies every host with the new rules; manual
-- types are left alone.
UPDATE hosts
SET    device_type = NULL,
       device_type_source = NULL,
       device_type_confidence = NULL,
       device_type_evidence = NULL
WHERE  device_type_source = 'inferred';
