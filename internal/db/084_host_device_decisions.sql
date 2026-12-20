-- An operator can identify an unassigned current host by creating a device
-- for it or linking it to an existing device. Record each decision once, with
-- the device name shown at review and the address the host held. IDs are
-- snapshots: deleting a host or device must not erase the audit. There are no
-- earlier decisions to backfill.
CREATE TABLE IF NOT EXISTS host_device_decisions (
    id                 UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    host_id            UUID NOT NULL,
    device_id          UUID NOT NULL,
    device_name        TEXT NOT NULL CHECK (device_name ~ '[^[:space:]]'),
    created_device     BOOLEAN NOT NULL,
    ip_address         INET NOT NULL,
    mac_address        MACADDR,
    identity_revision  BIGINT NOT NULL CHECK (identity_revision >= 0),
    reason             TEXT NOT NULL CHECK (reason ~ '[^[:space:]]'),
    actor_kind         TEXT NOT NULL,
    api_key_id         UUID,
    oidc_issuer        TEXT,
    oidc_subject       TEXT,
    decided_at         TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(decided_at)),

    -- One decision per host state shown to the operator; a retry finds it.
    UNIQUE (host_id, identity_revision),
    CONSTRAINT host_device_decision_ip CHECK (
        masklen(ip_address) = CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END
    ),
    CONSTRAINT host_device_decision_actor CHECK (
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_host_device_decisions_device_history
    ON host_device_decisions (device_id, decided_at DESC, id);

COMMENT ON TABLE host_device_decisions IS
    'Device creation and linking decisions for unassigned hosts. Records survive host and device deletion.';
COMMENT ON COLUMN host_device_decisions.created_device IS
    'True when the decision created the device, false when it linked an existing one.';
COMMENT ON COLUMN host_device_decisions.identity_revision IS
    'Reviewed host_address_revisions.revision (zero if absent), used to recognize exact retries.';
COMMENT ON COLUMN host_device_decisions.decided_at IS
    'Time the decision was recorded. Assignment timestamps are recorded separately.';
COMMENT ON COLUMN host_device_decisions.actor_kind IS
    'Operator authentication type. Only the type is public.';
