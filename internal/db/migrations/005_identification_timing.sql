-- Match the built-in row as 003 left it, including its five added TCP ports.
-- A direct edit can leave updated_at unchanged. Keep it unchanged here too.
UPDATE scan_profiles
SET timing = 'normal', options = options || '{"max_rate_pps": 10}'::jsonb
WHERE id = 'device-identification' AND built_in AND created_at = updated_at
  AND timing = 'polite' AND scan_type = 'syn' AND scripts = '{http-title}'
  AND options = '{"os_detection": false, "service_detection": true}'::jsonb
  AND priority = 0 AND os_family = '{}' AND os_pattern = '{}'
  AND name = 'Device identification'
  AND description = 'Probes the ports the device type classifier has rules for (media, smart home, cameras, '
      'printers, network gear) with service detection and page titles. Used by smart scan for hosts whose '
      'device type is unknown or uncertain.'
  AND ports = 'T:22,23,25,53,80,88,135,139,179,389,443,445,502,515,548,554,587,631,636,873,902,993,1400,1433,'
      '1883,2049,2379,3074,3260,3306,3389,3689,4070,5000,5060,5061,5432,5900,5985,6053,6379,6443,6466,6467,'
      '6668,7000,7100,8006,8008,8009,8060,8080,8123,8291,8443,8554,8728,8729,8883,9100,9295,10250,10256,'
      '21064,27017,32400,34567,37777,49152,50000,51826,62078,U:53,67,161,500,631,1194,1900,3074,4500,5060,5683,10001';
