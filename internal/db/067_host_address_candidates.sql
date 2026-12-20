-- A conflicting identity at a known address is evidence for review. It
-- must not create another owner or count as a sighting of the incumbent.
-- There is no reliable conflict history to backfill.
CREATE TABLE IF NOT EXISTS host_address_candidates (
    host_id              UUID NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    id                   UUID NOT NULL DEFAULT gen_random_uuid(),
    evidence_key         TEXT NOT NULL,
    incumbent_device_id  UUID,
    incumbent_evidence   JSONB NOT NULL,
    candidate_evidence   JSONB NOT NULL,
    recorded_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (host_id, id),
    UNIQUE (host_id, evidence_key),
    CONSTRAINT address_candidate_key CHECK (
        evidence_key ~ '[^[:space:]]' AND octet_length(evidence_key) <= 256
    ),
    CONSTRAINT address_candidate_evidence CHECK (
        jsonb_typeof(incumbent_evidence) = 'object'
        AND jsonb_typeof(candidate_evidence) = 'object'
        AND jsonb_strip_nulls(incumbent_evidence) <> '{}'::jsonb
        AND jsonb_strip_nulls(candidate_evidence) <> '{}'::jsonb
        AND jsonb_strip_nulls(incumbent_evidence) <> jsonb_strip_nulls(candidate_evidence)
    )
);

COMMENT ON TABLE host_address_candidates IS
    'Identity comparisons scoped to the original address owner. Retirement preserves them. Deleting the host removes them.';
COMMENT ON COLUMN host_address_candidates.host_id IS
    'The incumbent host identifies the address. Writers must match the reported IP to the current host before insertion.';
COMMENT ON COLUMN host_address_candidates.evidence_key IS
    'Stable key for the pair of normalized identities. Excludes run IDs, observer names and timestamps.';
COMMENT ON COLUMN host_address_candidates.incumbent_device_id IS
    'Device linked when the conflict was recorded. Relinking or deleting the device leaves this snapshot intact.';

-- Keep distinct sightings of identical evidence together. As in migration
-- 059, a run ID is scoped by kind and survives deletion of its job. A retry
-- cannot attach the same report to a second candidate for this host.
CREATE TABLE IF NOT EXISTS host_address_candidate_observations (
    host_id           UUID NOT NULL,
    candidate_id      UUID NOT NULL,
    observation_kind  TEXT NOT NULL CHECK (observation_kind IN ('discovery', 'scan', 'enrichment')),
    run_id            UUID NOT NULL,
    observer_kind     TEXT NOT NULL CHECK (observer_kind IN ('server', 'agent')),
    observer_id       UUID NOT NULL,
    observer_name     TEXT NOT NULL CHECK (observer_name ~ '[^[:space:]]'),
    observed_at       TIMESTAMPTZ NOT NULL,
    recorded_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (host_id, observation_kind, run_id),
    FOREIGN KEY (host_id, candidate_id)
        REFERENCES host_address_candidates (host_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_host_address_candidate_observations_latest
    ON host_address_candidate_observations (host_id, candidate_id, observed_at DESC, run_id, observation_kind);

COMMENT ON TABLE host_address_candidate_observations IS
    'Observer and time for each report of a candidate identity. Separate from accepted host observations.';
