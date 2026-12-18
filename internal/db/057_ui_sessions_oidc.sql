-- Migration 057: OIDC web UI sessions
--
-- A web UI session can now come from an OpenID Connect sign-in (#1445) as
-- well as an API key. Such a session is bound to the provider's issuer and
-- the user's stable subject (Entra: the oid claim), and carries the display
-- name shown in the UI, the preferred_username (for admins telling users
-- apart) and the role the ID token's claims mapped to. Nothing else from the
-- token is stored. The role is fixed at sign-in.
--
-- Each session has exactly one credential: a database API key, a config key,
-- or an OIDC identity.

ALTER TABLE ui_sessions
    ADD COLUMN IF NOT EXISTS oidc_issuer  TEXT,
    ADD COLUMN IF NOT EXISTS oidc_subject TEXT,
    ADD COLUMN IF NOT EXISTS display_name TEXT,
    ADD COLUMN IF NOT EXISTS preferred_username TEXT,
    ADD COLUMN IF NOT EXISTS role         TEXT;

ALTER TABLE ui_sessions DROP CONSTRAINT IF EXISTS ui_sessions_one_credential;
ALTER TABLE ui_sessions ADD CONSTRAINT ui_sessions_one_credential CHECK (
    (api_key_id IS NOT NULL)::int
    + (config_key_hash IS NOT NULL)::int
    + (oidc_subject IS NOT NULL)::int = 1
);

ALTER TABLE ui_sessions DROP CONSTRAINT IF EXISTS ui_sessions_oidc_identity;
ALTER TABLE ui_sessions ADD CONSTRAINT ui_sessions_oidc_identity CHECK (
    oidc_subject IS NULL
    OR (oidc_issuer IS NOT NULL AND role IN ('admin', 'operator', 'readonly'))
);

-- The OIDC columns belong to OIDC sessions only.
ALTER TABLE ui_sessions DROP CONSTRAINT IF EXISTS ui_sessions_oidc_columns;
ALTER TABLE ui_sessions ADD CONSTRAINT ui_sessions_oidc_columns CHECK (
    oidc_subject IS NOT NULL
    OR (role IS NULL AND oidc_issuer IS NULL AND display_name IS NULL AND preferred_username IS NULL)
);

CREATE INDEX IF NOT EXISTS idx_ui_sessions_oidc_subject
    ON ui_sessions (oidc_issuer, oidc_subject)
    WHERE oidc_subject IS NOT NULL;
