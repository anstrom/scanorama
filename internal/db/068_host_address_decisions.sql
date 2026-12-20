-- A candidate from 067 represents one comparison at one address. Keep a
-- single decision for that comparison. A material change gets a new key.
-- These are snapshots, without cascading references to mutable inventory,
-- jobs or credentials. There are no earlier decisions to backfill.
CREATE TABLE IF NOT EXISTS host_address_decisions (
    host_id                UUID NOT NULL,
    candidate_id           UUID NOT NULL,
    observed_ip            INET NOT NULL,
    incumbent_device_id    UUID,
    action                 TEXT NOT NULL CHECK (action IN ('merge', 'keep_separate', 'replace')),
    replacement_host_id    UUID,
    replacement_device_id  UUID,
    evidence_key           TEXT NOT NULL,
    basis_version          TEXT NOT NULL,
    incumbent_evidence     JSONB NOT NULL,
    candidate_evidence     JSONB NOT NULL,
    observation_kind       TEXT NOT NULL CHECK (observation_kind IN ('discovery', 'scan', 'enrichment')),
    run_id                 UUID NOT NULL,
    observer_kind          TEXT NOT NULL CHECK (observer_kind IN ('server', 'agent')),
    observer_id            UUID NOT NULL,
    observer_name          TEXT NOT NULL CHECK (observer_name ~ '[^[:space:]]'),
    observed_at            TIMESTAMPTZ NOT NULL CHECK (isfinite(observed_at)),
    actor_kind             TEXT NOT NULL,
    api_key_id             UUID,
    oidc_issuer            TEXT,
    oidc_subject           TEXT,
    decided_at             TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(decided_at)),

    PRIMARY KEY (host_id, candidate_id),
    UNIQUE (host_id, evidence_key),
    CONSTRAINT address_decision_ip CHECK (
        masklen(observed_ip) = CASE family(observed_ip) WHEN 4 THEN 32 ELSE 128 END
    ),
    -- Only replacement changes ownership. A new host can remain unlinked,
    -- but cannot inherit the device that previously held the address.
    CONSTRAINT address_decision_result CHECK (
        (action IN ('merge', 'keep_separate')
            AND replacement_host_id IS NULL AND replacement_device_id IS NULL)
        OR (action = 'replace' AND replacement_host_id IS NOT NULL AND replacement_host_id <> host_id
            AND (replacement_device_id IS NULL OR replacement_device_id IS DISTINCT FROM incumbent_device_id))
    ),
    CONSTRAINT address_decision_evidence CHECK (
        evidence_key ~ '[^[:space:]]' AND octet_length(evidence_key) <= 256
        AND basis_version ~ '[^[:space:]]'
        AND jsonb_typeof(incumbent_evidence) = 'object'
        AND jsonb_typeof(candidate_evidence) = 'object'
        AND jsonb_strip_nulls(incumbent_evidence) <> '{}'::jsonb
        AND jsonb_strip_nulls(candidate_evidence) <> '{}'::jsonb
        AND jsonb_strip_nulls(incumbent_evidence) <> jsonb_strip_nulls(candidate_evidence)
    ),
    CONSTRAINT address_decision_actor CHECK (
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    )
);

-- Each occupancy can end once and each successor can start once. A later
-- handover can still use that successor as the next incumbent.
CREATE UNIQUE INDEX IF NOT EXISTS idx_host_address_decisions_predecessor
    ON host_address_decisions (host_id) WHERE action = 'replace';
CREATE UNIQUE INDEX IF NOT EXISTS idx_host_address_decisions_successor
    ON host_address_decisions (replacement_host_id) WHERE replacement_host_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_host_address_decisions_history
    ON host_address_decisions (host_id, decided_at DESC, candidate_id);

COMMENT ON TABLE host_address_decisions IS
    'One resolution of a same-address identity comparison. Deleting a candidate or host preserves the audit.';
COMMENT ON COLUMN host_address_decisions.basis_version IS
    'Version of the evidence and ownership shown to the reviewer, used to recognize exact retries.';
COMMENT ON COLUMN host_address_decisions.observed_at IS
    'Time of the candidate report used for review. The observer clock can differ from the database clock.';
COMMENT ON COLUMN host_address_decisions.decided_at IS
    'Decision time. For replacement the writer uses this instant to end the old occupancy and begin the new one.';
COMMENT ON COLUMN host_address_decisions.actor_kind IS
    'Reviewer authentication type. Only the type is public. The observer identifies the source of evidence.';
