-- A positive discovery can move an existing host to up. Only the writer
-- that made that transition can attribute it to a run. Neither the latest
-- host row nor a time window over status events proves which run did it.
ALTER TABLE host_observations
    ADD COLUMN IF NOT EXISTS discovery_status_from TEXT;

-- Existing rows have no transition evidence. Enforce the constraint on
-- new writes without a second table scan alongside the index build.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'host_observations'::regclass
          AND conname = 'host_observations_discovery_status_from'
    ) THEN
        ALTER TABLE host_observations
            ADD CONSTRAINT host_observations_discovery_status_from CHECK (
                discovery_status_from IS NULL OR (
                    observation_kind = 'discovery' AND NOT created_host
                    AND discovery_status_from IN ('down', 'gone', 'unknown')
                )
            ) NOT VALID;
    END IF;
END;
$$;

COMMENT ON COLUMN host_observations.discovery_status_from IS
    'Previous status when this discovery changed an existing host to up. NULL means no transition was recorded.';

-- Single-run reports and recent activity look up the affected hosts by
-- run ID. Keep ordinary repeat sightings out of this index.
CREATE INDEX IF NOT EXISTS idx_host_observations_discovery_changes
    ON host_observations (run_id, host_id)
    WHERE observation_kind = 'discovery' AND (created_host OR discovery_status_from IS NOT NULL);
