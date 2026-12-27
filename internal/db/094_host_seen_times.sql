-- Migration 094: host inventory and sighting times (#2022, #2027).
-- Only the host upsert checks address ownership and knows when the host
-- answered. Port rows can arrive after another host took the address.
DROP TRIGGER IF EXISTS update_host_last_seen_trigger ON port_scans;
DROP FUNCTION IF EXISTS update_host_last_seen();

-- Migration 085 guarantees an observation or an unobserved sighting bound.
-- Use the earliest available evidence for a missing start and the latest
-- for a missing end. This spans the known sightings without inventing a
-- sighting at upgrade time. Keep known times even if an answer predates
-- the creation of the inventory record.
UPDATE hosts
SET first_seen = COALESCE(first_seen, LEAST(last_seen, last_observed_at, last_unobserved_seen_at)),
    last_seen = COALESCE(last_seen, GREATEST(last_observed_at, last_unobserved_seen_at))
WHERE first_seen IS NULL OR last_seen IS NULL;

ALTER TABLE hosts
    ALTER COLUMN first_seen SET NOT NULL,
    ALTER COLUMN last_seen SET NOT NULL;
