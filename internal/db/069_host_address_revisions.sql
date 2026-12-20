-- A MAC or device link can change and then return to its original value.
-- Distinguish those periods without rewriting the old reports or decisions.
-- Keep the counter outside hosts so older SELECT * readers still map that row.
-- Hosts without a change since this migration are at revision zero.
CREATE TABLE IF NOT EXISTS host_address_revisions (
    host_id UUID PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL CHECK (revision > 0)
);

ALTER TABLE host_address_candidates
    ADD COLUMN IF NOT EXISTS incumbent_revision BIGINT NOT NULL DEFAULT 0 CHECK (incumbent_revision >= 0);

COMMENT ON COLUMN host_address_candidates.incumbent_revision IS
    'Host identity revision at comparison time. Zero for comparisons already present at upgrade.';

CREATE OR REPLACE FUNCTION advance_host_address_revision()
RETURNS TRIGGER AS $$
BEGIN
    INSERT INTO host_address_revisions (host_id, revision) VALUES (NEW.id, 1)
    ON CONFLICT (host_id) DO UPDATE SET revision = host_address_revisions.revision + 1;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS track_host_address_revision ON hosts;
CREATE TRIGGER track_host_address_revision
    AFTER UPDATE OF mac_address, device_id, ip_address, retired_at ON hosts
    FOR EACH ROW
    WHEN (OLD.mac_address IS DISTINCT FROM NEW.mac_address
       OR OLD.device_id IS DISTINCT FROM NEW.device_id
       OR OLD.ip_address IS DISTINCT FROM NEW.ip_address
       OR OLD.retired_at IS DISTINCT FROM NEW.retired_at)
    EXECUTE FUNCTION advance_host_address_revision();
