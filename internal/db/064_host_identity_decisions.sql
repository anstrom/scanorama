-- A pair of addresses can be reviewed before either belongs to a device.
-- Keep snapshots independent of the lifetimes of hosts, devices and reviewers.
-- A host-to-device decision from 063 does not identify a second host to backfill.
CREATE TABLE IF NOT EXISTS host_identity_decisions (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    host_low           UUID NOT NULL,
    host_high          UUID NOT NULL,
    ip_low             INET NOT NULL,
    ip_high            INET NOT NULL,
    device_low_before  UUID,
    device_high_before UUID,
    action             TEXT NOT NULL CHECK (action IN ('merge', 'keep_separate')),
    result_device_id   UUID,
    result_device_name TEXT,
    created_device     BOOLEAN NOT NULL DEFAULT false,
    basis_version      TEXT NOT NULL CHECK (basis_version ~ '[^[:space:]]'),
    evidence_keys      TEXT[] NOT NULL,
    evidence           JSONB NOT NULL,
    actor_kind         TEXT NOT NULL,
    api_key_id         UUID,
    oidc_issuer        TEXT,
    oidc_subject       TEXT,
    decided_at         TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    superseded_at      TIMESTAMPTZ,

    CONSTRAINT identity_pair_order CHECK (host_low < host_high),
    CONSTRAINT identity_pair_addresses CHECK (
        ip_low <> ip_high
        AND masklen(ip_low) = CASE family(ip_low) WHEN 4 THEN 32 ELSE 128 END
        AND masklen(ip_high) = CASE family(ip_high) WHEN 4 THEN 32 ELSE 128 END
    ),
    CONSTRAINT identity_pair_owners CHECK (
        device_low_before IS NULL OR device_high_before IS NULL OR device_low_before <> device_high_before
    ),
    -- A merge creates an owner for two unlinked hosts or uses the sole existing
    -- owner. Neither action may replace an existing link.
    CONSTRAINT identity_pair_result CHECK (
        (action = 'keep_separate' AND NOT created_device
            AND result_device_id IS NULL AND result_device_name IS NULL)
        OR (action = 'merge' AND result_device_id IS NOT NULL
            AND result_device_name IS NOT NULL AND result_device_name ~ '[^[:space:]]'
            AND (
                (created_device AND device_low_before IS NULL AND device_high_before IS NULL)
                OR (NOT created_device AND num_nonnulls(device_low_before, device_high_before) = 1
                    AND result_device_id = COALESCE(device_low_before, device_high_before))
            ))
    ),
    CONSTRAINT identity_pair_evidence CHECK (
        cardinality(evidence_keys) > 0 AND array_ndims(evidence_keys) = 1
        AND array_position(evidence_keys, NULL) IS NULL AND NOT ('' = ANY(evidence_keys))
        AND jsonb_typeof(evidence) = 'object' AND evidence <> '{}'::jsonb
    ),
    CONSTRAINT identity_pair_actor CHECK (
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    ),
    CONSTRAINT identity_pair_times CHECK (superseded_at IS NULL OR superseded_at >= decided_at)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_host_identity_decisions_active
    ON host_identity_decisions (host_low, host_high) WHERE superseded_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_host_identity_decisions_low
    ON host_identity_decisions (host_low, decided_at DESC, id);
CREATE INDEX IF NOT EXISTS idx_host_identity_decisions_high
    ON host_identity_decisions (host_high, decided_at DESC, id);

COMMENT ON TABLE host_identity_decisions IS
    'Decisions about two distinct inventory addresses. Low and high refer to host UUID order, independent of review direction.';
COMMENT ON COLUMN host_identity_decisions.basis_version IS
    'Version of the comparison the reviewer saw, including prior ownership and decision state.';
COMMENT ON COLUMN host_identity_decisions.evidence_keys IS
    'Shared evidence used to decide whether a dismissed pair needs review again.';
COMMENT ON COLUMN host_identity_decisions.evidence IS
    'Evidence snapshot at decision time, oriented by host UUID order.';
