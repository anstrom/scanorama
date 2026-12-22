-- Migration 073: OS profiles cover everything Generic probes
--
-- OS family lookups were case-sensitive (#1405), so hosts with a known family
-- were scanned with Generic. With the lookup fixed they get their OS profile,
-- whose port list was shorter: a Linux host would have lost 445, 554, 5000,
-- 8123 and 9100, among others. Each OS profile is now Generic's ports plus its
-- own. Linux Server also gains the Kubernetes API and kubelet (6443, 10250),
-- Proxmox (8006) and 9000.

UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,111,143,443,445,465,554,587,631,1400,2049,3306,3389,5000,5432,6379,6443,7000,7100,8006,8008,8009,8060,8080,8123,8443,9000,9100,9200,9300,10250,27017,49152,62078,U:53,111,123,161,162,500,514,2049',
       updated_at = NOW()
WHERE  id = 'linux-server' AND built_in;

UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,143,443,445,554,631,1400,3389,5000,5900,7000,7100,8008,8009,8060,8080,8123,8443,9100,49152,62078,U:53,123,161,500,631,5353',
       updated_at = NOW()
WHERE  id = 'linux-workstation' AND built_in;

UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,143,443,445,548,554,631,1400,3283,3389,5000,5900,7000,7100,8008,8009,8060,8080,8123,8443,9100,49152,62078,U:53,123,161,500,631,5353',
       updated_at = NOW()
WHERE  id = 'macos' AND built_in;

UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,135,139,143,389,443,445,464,465,554,587,593,631,636,1400,1433,3268,3269,3389,5000,5985,5986,7000,7100,8008,8009,8060,8080,8123,8443,9100,49152,49153-49157,62078,U:53,88,123,137,138,161,162,389,445,500,4500',
       updated_at = NOW()
WHERE  id = 'windows-server' AND built_in;

UPDATE scan_profiles
SET    ports = 'T:21,22,23,25,53,80,110,135,139,143,443,445,554,631,1400,1433,3389,5000,5985,7000,7100,8008,8009,8060,8080,8123,8443,9100,49152,49153-49155,62078,U:53,123,137,138,161,500',
       updated_at = NOW()
WHERE  id = 'windows-workstation' AND built_in;
