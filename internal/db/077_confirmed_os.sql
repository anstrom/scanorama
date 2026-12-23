-- Migration 077: confirmed OS
--
-- Confirming a detected OS used to store it as a manual OS with the reason
-- 'Confirmed by user', so it was shown as set by hand (#1733). The two mean
-- different things: a manual OS corrects the scanner, a confirmed one says the
-- scanner was right.
--
--   os_source — 'confirmed' when a user confirmed the detected OS. Scans keep
--               it, as they keep a manual one.

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_os_source_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_os_source_check CHECK (os_source IN ('detected', 'manual', 'confirmed'));

UPDATE hosts
SET    os_source  = 'confirmed',
       os_details = os_details - 'manual_reason'
WHERE  os_source = 'manual'
  AND  os_details->>'manual_reason' = 'Confirmed by user';

COMMENT ON COLUMN hosts.os_source IS
    'manual when a user set the OS, confirmed when a user confirmed the detected one (scans keep both); detected or NULL when it comes from scans.';
