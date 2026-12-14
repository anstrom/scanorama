-- Migration 035: remove the API key seeded by migration 001
--
-- 001_initial_schema.sql inserted an active admin key on every fresh install.
-- Only its bcrypt hash was ever stored, and the hash is public, so no operator
-- could use the key and anyone holding the plaintext could. Create the first
-- key with `scanorama apikeys create` instead.
--
-- Match on the exact hash so no other key is touched. A key that was never
-- used is deleted (its api_key_roles rows cascade). One with recorded use is
-- deactivated instead, so the usage record survives for review.

DELETE FROM api_keys
WHERE key_hash = '$2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6TtxMQJqhN8/lewQ9L93Y0X9F8/oa'
  AND usage_count = 0
  AND last_used_at IS NULL;

UPDATE api_keys
SET is_active = false,
    updated_at = NOW()
WHERE key_hash = '$2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6TtxMQJqhN8/lewQ9L93Y0X9F8/oa';
