-- Migration 059: provenance for positive inventory observations (#1484).
--
-- A host is the current view of an address. Record who actually observed it,
-- independently of job triggers, current assignments and mutable device links.
-- The original jobs do not establish who observed existing hosts. Do not backfill.
CREATE TABLE IF NOT EXISTS host_observations (
    host_id                  UUID        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    observed_ip              INET        NOT NULL,
    device_id_at_observation UUID,
    observation_kind         TEXT        NOT NULL CHECK (observation_kind IN ('discovery', 'scan', 'enrichment')),
    run_id                   UUID        NOT NULL,
    observer_kind            TEXT        NOT NULL CHECK (observer_kind IN ('server', 'agent')),
    observer_id              UUID        NOT NULL,
    observer_name            TEXT        NOT NULL CHECK (observer_name ~ '[^[:space:]]'),
    observed_at              TIMESTAMPTZ NOT NULL,
    recorded_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (host_id, observation_kind, run_id),
    CONSTRAINT host_observations_single_address
        CHECK (masklen(observed_ip) = CASE family(observed_ip) WHEN 4 THEN 32 ELSE 128 END)
);

CREATE INDEX IF NOT EXISTS idx_host_observations_latest
    ON host_observations (host_id, observed_at DESC, run_id DESC, observation_kind);

COMMENT ON TABLE host_observations IS
    'One positive sighting per host and run. A failed attempt or a target list alone creates no sighting.';
COMMENT ON COLUMN host_observations.run_id IS
    'Historical reference scoped by observation_kind. Survives pruning of the original job.';
COMMENT ON COLUMN host_observations.device_id_at_observation IS
    'Identity at observation time when known. Relinking or removing a device leaves this snapshot intact.';
COMMENT ON COLUMN host_observations.observer_name IS
    'Display name at observation time, independent of subsequent renames or removal.';
