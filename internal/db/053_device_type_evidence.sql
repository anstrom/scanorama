-- Migration 053: device type evidence, and reclassification of inferred types
--
-- The classifier used to let one fuzzy nmap OS guess decide a host's type
-- (#1383): a common embedded TCP stack matched "Garmin Virb Elite action
-- camera", so several appliances became cameras. OS guesses are now weighted
-- by their accuracy and by whether nmap had an open and a closed port, and
-- the signals behind each inferred type are stored here so the host panel can
-- show them.
--
--   device_type_evidence — JSON array of {source, detail, points}, most points
--                          first; NULL for manual and unclassified hosts.
--
-- The classifier runs in Go, so this migration cannot re-run it. Instead it
-- clears every inferred type, and the device type backfill reclassifies
-- every host whose device_type_source is NULL. The backfill starts in the
-- background whenever the API server starts (scanorama server, or the
-- daemon with the API enabled) and, since this migration, when the daemon
-- runs with the API disabled; it takes seconds for a few hundred hosts.
-- Until it finishes the cleared hosts read as unknown. Manual types are left
-- alone.
--
-- Rows scanned before scans recorded os_details.open_and_closed_tcp are
-- classified from their stored ports: no open TCP port marks the OS guess
-- unreliable, an open and a closed one reliable, and an open port alone
-- (closed ones may have been folded into nmap's extraports) counts as a
-- guess. Only a scan with OS detection records the real value; the
-- built-in profiles run without it, so such a host keeps the stored-port
-- rule, and an exact OS match backed only by an open port stays a guess
-- (often unknown) until an OS-detection scan runs.

ALTER TABLE hosts ADD COLUMN IF NOT EXISTS device_type_evidence JSONB;

COMMENT ON COLUMN hosts.device_type_evidence IS
    'Signals behind an inferred device_type: JSON array of {source, detail, points}. NULL when manual or unclassified.';

UPDATE hosts
SET    device_type = NULL,
       device_type_source = NULL,
       device_type_confidence = NULL,
       device_type_evidence = NULL
WHERE  device_type_source = 'inferred';
