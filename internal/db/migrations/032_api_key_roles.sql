-- Keep the existing privileges of all keys, including expired and revoked keys.
-- New keys must supply a role explicitly.
ALTER TABLE api_keys ADD COLUMN role text NOT NULL DEFAULT 'admin'
    CONSTRAINT api_keys_role_check CHECK (role IN ('admin', 'operator', 'readonly'));

ALTER TABLE api_keys ALTER COLUMN role DROP DEFAULT;
