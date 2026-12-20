-- The first recorded sighting can be a rediscovery of a legacy host.
-- Only a writer that created the host may claim its origin.
ALTER TABLE host_observations
    ADD COLUMN IF NOT EXISTS created_host BOOLEAN NOT NULL DEFAULT FALSE
        CHECK (NOT created_host OR observation_kind <> 'enrichment');

CREATE UNIQUE INDEX IF NOT EXISTS idx_host_observations_creation
    ON host_observations (host_id) WHERE created_host;

COMMENT ON COLUMN host_observations.created_host IS
    'True only if this observation created the host. Existing rows make no claim about origin.';
