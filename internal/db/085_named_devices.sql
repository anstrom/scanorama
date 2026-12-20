-- Reuse the identification audit. A system decision can only create a device.
ALTER TABLE host_device_decisions DROP CONSTRAINT IF EXISTS host_device_decision_actor;
ALTER TABLE host_device_decisions ADD CONSTRAINT host_device_decision_actor CHECK (
    (actor_kind = 'system' AND created_device AND api_key_id IS NULL
        AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    OR
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    );
COMMENT ON COLUMN host_device_decisions.actor_kind IS
    'Operator authentication type or system for a device created from a host name.';
CREATE INDEX IF NOT EXISTS idx_device_assignments_host_history ON device_address_assignments(host_id);
