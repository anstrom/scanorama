-- A host ID identifies one occupant of an address. A later replacement
-- will retire its row in place so history stays attached to the same ID.
ALTER TABLE hosts ADD COLUMN IF NOT EXISTS retired_at TIMESTAMPTZ;

COMMENT ON COLUMN hosts.retired_at IS
    'End of address ownership. NULL for current hosts regardless of reachability.';

-- Keep unique_ip_address for existing ON CONFLICT (ip_address) writers.
-- A separate migration can remove it after all current-host queries and
-- conflict targets use the predicate below. No rows are retired here.
CREATE UNIQUE INDEX IF NOT EXISTS idx_hosts_current_ip_address
    ON hosts (ip_address) WHERE retired_at IS NULL;
