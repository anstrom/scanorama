-- A host can opt out of scheduled port scans and scheduled Smart scans
-- while remaining eligible for discovery, manual scans and other triggers.
ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS exclude_scheduled_scans BOOLEAN NOT NULL DEFAULT FALSE;
