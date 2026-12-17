-- Migration 055: manual OS override
--
-- nmap OS guesses on consumer devices are often wrong (an Apple TV as an
-- Xbox 360, heaters as action cameras), and a corrected OS used to be
-- overwritten by the next scan with OS detection (#1414).
--
--   os_source — 'manual' when a user set os_family/os_name/os_version;
--               'detected' or NULL when they come from scans. Scans keep a
--               manual OS and still record nmap's raw match in os_details,
--               and the device type classifier treats a manual OS as
--               reliable.
--
-- Existing rows stay NULL (detected): an OS saved through PUT /hosts/{id}
-- before this migration cannot be told apart from a detected one.

ALTER TABLE hosts ADD COLUMN IF NOT EXISTS os_source VARCHAR(10);

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_os_source_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_os_source_check CHECK (os_source IN ('detected', 'manual'));

COMMENT ON COLUMN hosts.os_source IS
    'manual when a user set the OS (scans keep it); detected or NULL when it comes from scans.';
