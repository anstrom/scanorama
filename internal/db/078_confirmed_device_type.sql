-- Migration 078: confirmed device type
--
-- As migration 077 does for the OS (#1733): confirming an inferred device type
-- used to store it as a manual one with the reason 'Confirmed by user'.
--
--   device_type_source — 'confirmed' when a user confirmed the inferred type.
--                        The classifier keeps it, as it keeps a manual one.

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_device_type_source_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_device_type_source_check
        CHECK (device_type_source IN ('inferred', 'manual', 'confirmed'));

-- The classifier's evidence was replaced by the reason, so there is none to keep.
UPDATE hosts
SET    device_type_source   = 'confirmed',
       device_type_evidence = NULL
WHERE  device_type_source = 'manual'
  AND  device_type_evidence @> '[{"source": "manual_reason", "detail": "Confirmed by user"}]'::jsonb;

COMMENT ON COLUMN hosts.device_type_source IS
    'Provenance of device_type: inferred (classifier), confirmed (inferred, and a user agreed) or manual (user override).';
