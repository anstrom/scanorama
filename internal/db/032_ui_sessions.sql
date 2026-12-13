-- Migration 032: Web UI sessions
--
-- The web UI signs in once (today with an API key, later via OIDC) and then
-- authenticates with an HttpOnly session cookie. Only a SHA-256 hash of the
-- session token is stored. A session is bound to the credential that created
-- it: a database API key (revoking or deleting the key ends its sessions) or a
-- static key from config, identified by a PBKDF2-derived id (config keys are
-- operator-chosen and may be weak) so removing it from the config ends its
-- sessions too.

CREATE TABLE IF NOT EXISTS ui_sessions (
    id              UUID                     PRIMARY KEY DEFAULT uuid_generate_v4(),
    token_hash      CHAR(64)                 UNIQUE NOT NULL,
    api_key_id      UUID                     REFERENCES api_keys(id) ON DELETE CASCADE,
    config_key_hash CHAR(64),
    created_at      TIMESTAMP WITH TIME ZONE DEFAULT NOW() NOT NULL,
    expires_at      TIMESTAMP WITH TIME ZONE NOT NULL,
    CONSTRAINT ui_sessions_one_credential
        CHECK ((api_key_id IS NULL) <> (config_key_hash IS NULL)),
    CONSTRAINT ui_sessions_expires_after_created
        CHECK (expires_at > created_at)
);

CREATE INDEX IF NOT EXISTS idx_ui_sessions_expires_at ON ui_sessions (expires_at);
