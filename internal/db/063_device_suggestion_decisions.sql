-- A suggestion ID identifies one version of the evidence. Accepting a
-- suggestion removes it, and refreshing the evidence can replace its ID.
-- Keep snapshots independent of the lifetime of the rows they describe.
-- Existing dismissals lack an actor and decision time. Do not backfill them.
CREATE TABLE IF NOT EXISTS device_suggestion_decisions (
    suggestion_id     UUID PRIMARY KEY,
    action            TEXT NOT NULL CHECK (action IN ('merge', 'keep_separate')),
    decided_at        TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    host_id           UUID NOT NULL,
    observed_ip       INET NOT NULL,
    device_id         UUID NOT NULL,
    device_name       TEXT NOT NULL,
    confidence_score  INTEGER NOT NULL,
    confidence_reason TEXT,
    suggested_at      TIMESTAMPTZ,
    actor_kind        TEXT NOT NULL,
    actor_name        TEXT,
    api_key_id        UUID,
    oidc_issuer       TEXT,
    oidc_subject      TEXT,
    CONSTRAINT decision_single_address CHECK (
        masklen(observed_ip) = CASE family(observed_ip) WHEN 4 THEN 32 ELSE 128 END
    ),
    CONSTRAINT decision_actor CHECK (
        (actor_kind = 'api_key' AND api_key_id IS NOT NULL
            AND oidc_issuer IS NULL AND oidc_subject IS NULL)
        OR (actor_kind = 'oidc' AND api_key_id IS NULL
            AND oidc_issuer IS NOT NULL AND oidc_issuer ~ '[^[:space:]]'
            AND oidc_subject IS NOT NULL AND oidc_subject ~ '[^[:space:]]')
        OR (actor_kind IN ('config_key', 'unauthenticated')
            AND api_key_id IS NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_device_suggestion_decisions_host
    ON device_suggestion_decisions (host_id, decided_at DESC, suggestion_id);

COMMENT ON TABLE device_suggestion_decisions IS
    'One decision per host-to-device suggestion. IDs and labels are snapshots. Replacement of an address owner is a distinct operation.';
COMMENT ON COLUMN device_suggestion_decisions.actor_kind IS
    'Authenticated identity where known. Never store tokens, credential hashes or session IDs.';
