-- An operator can move addresses between devices, merge one device into
-- another, or split addresses off into a new device. Record each correction
-- once, with the names shown at review and the assignments it ended and
-- started. IDs are snapshots: deleting a device, host or assignment must not
-- erase the audit. There are no earlier corrections to backfill.
CREATE TABLE IF NOT EXISTS device_corrections (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    action            TEXT NOT NULL CHECK (action IN ('move', 'merge', 'split')),
    source_device_id  UUID NOT NULL,
    target_device_id  UUID NOT NULL,
    source_name       TEXT NOT NULL CHECK (source_name ~ '[^[:space:]]'),
    target_name       TEXT NOT NULL CHECK (target_name ~ '[^[:space:]]'),
    reason            TEXT NOT NULL CHECK (reason ~ '[^[:space:]]'),
    basis_version     TEXT NOT NULL CHECK (basis_version ~ '^[0-9a-f]{64}$'),
    actor_kind        TEXT NOT NULL,
    api_key_id        UUID,
    oidc_issuer       TEXT,
    oidc_subject      TEXT,
    decided_at        TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp() CHECK (isfinite(decided_at)),

    -- Target of the composite reference from device_merges.
    UNIQUE (id, action, source_device_id, target_device_id),
    UNIQUE (source_device_id, basis_version),
    CONSTRAINT device_correction_devices CHECK (source_device_id <> target_device_id),
    CONSTRAINT device_correction_actor CHECK (
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_device_corrections_target_history
    ON device_corrections (target_device_id, decided_at DESC, id);

COMMENT ON TABLE device_corrections IS
    'One operator correction of device identity. Deleting a device preserves the audit.';
COMMENT ON COLUMN device_corrections.basis_version IS
    'SHA-256 hex of the device state shown to the operator, used to recognize exact retries.';
COMMENT ON COLUMN device_corrections.decided_at IS
    'Time the decision was recorded. Assignment timestamps are recorded separately.';
COMMENT ON COLUMN device_corrections.actor_kind IS
    'Operator authentication type. Only the type is public.';

-- Each host the correction moved, with the address it held and the
-- assignment interval that ended and the one that replaced it. An interval
-- can be ended once and started once.
CREATE TABLE IF NOT EXISTS device_correction_hosts (
    correction_id          UUID NOT NULL REFERENCES device_corrections (id) ON DELETE CASCADE,
    host_id                UUID NOT NULL,
    ip_address             INET NOT NULL,
    ended_assignment_id    UUID NOT NULL UNIQUE,
    started_assignment_id  UUID NOT NULL UNIQUE,

    PRIMARY KEY (correction_id, host_id),
    CONSTRAINT device_correction_host_ip CHECK (
        masklen(ip_address) = CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END
    ),
    CONSTRAINT device_correction_host_assignments CHECK (ended_assignment_id <> started_assignment_id)
);

-- A merged device is retired once. Lookups by source follow it to the
-- device that absorbed it. The reference requires a merge correction
-- between the same two devices.
CREATE TABLE IF NOT EXISTS device_merges (
    source_device_id  UUID PRIMARY KEY,
    target_device_id  UUID NOT NULL,
    correction_id     UUID NOT NULL UNIQUE,
    action            TEXT NOT NULL DEFAULT 'merge' CHECK (action = 'merge'),

    CONSTRAINT device_merge_devices CHECK (source_device_id <> target_device_id),
    CONSTRAINT device_merge_correction
        FOREIGN KEY (correction_id, action, source_device_id, target_device_id)
        REFERENCES device_corrections (id, action, source_device_id, target_device_id)
);

CREATE INDEX IF NOT EXISTS idx_device_merges_target
    ON device_merges (target_device_id);

COMMENT ON TABLE device_merges IS
    'Devices retired by a merge correction and the device that absorbed each.';
