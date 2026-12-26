-- Migration 081: when an API key was revoked
--
-- The cleanup of expired keys and a revocation both set is_active = false, so
-- an expired key was shown as revoked (#1818).
--
--   revoked_at — when the key was revoked; NULL when it was not. An inactive
--                key without it was deactivated because it had expired.

ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ;

-- updated_at is the last trace of when a key was deactivated: the cleanup never
-- writes to a key before its expiry, so a key last written before then was
-- revoked. So was one that has not expired. A revoked key written to after its
-- expiry cannot be told from an expired one and stays without revoked_at.
-- Filling the column is not a change to the key, so keep updated_at as it is.
ALTER TABLE api_keys DISABLE TRIGGER trigger_api_keys_updated_at;
UPDATE api_keys
SET    revoked_at = updated_at
WHERE  NOT is_active
  AND  revoked_at IS NULL
  AND  (expires_at IS NULL OR expires_at > updated_at OR expires_at > NOW());
ALTER TABLE api_keys ENABLE TRIGGER trigger_api_keys_updated_at;

-- Authentication reads is_active only, so a revoked key must never have it set.
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_revoked_inactive;
ALTER TABLE api_keys
    ADD CONSTRAINT api_keys_revoked_inactive CHECK (revoked_at IS NULL OR NOT is_active);

COMMENT ON COLUMN api_keys.revoked_at IS 'When the key was revoked; NULL when it was not, also for a key deactivated because it expired';
