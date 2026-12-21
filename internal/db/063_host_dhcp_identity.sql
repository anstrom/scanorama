-- Migration 063: Host DHCP identity — IP history, known MACs, MAC conflicts, and duplicate dismissals.
--
-- Keeps hosts (keyed by stable hosts.id) as the single inventory entity:
--   hosts.ip_vacated          — true when a gone host's last IP was taken over by another device
--   host_ip_history           — current and historical IP addresses observed for a host
--   host_known_macs           — all MAC addresses associated with a host
--   host_mac_conflicts        — pending unknown MAC reported at an existing host's current IP
--   host_dismissed_duplicates — host pairs explicitly marked "not the same"

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS ip_vacated BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN hosts.ip_vacated IS
    'True when another host took over this host''s last IP. ip_address stays populated as last known IP.';

-- Replace table-wide unique IP constraint with a partial unique index on active (non-vacated) hosts.
CREATE UNIQUE INDEX IF NOT EXISTS idx_hosts_current_ip
    ON hosts (ip_address) WHERE NOT ip_vacated;

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address;

-- Keep network host counts accurate when ip_vacated changes.
CREATE OR REPLACE FUNCTION update_network_host_counts()
RETURNS TRIGGER AS $$
DECLARE
    network_record RECORD;
BEGIN
    FOR network_record IN
        SELECT id, cidr FROM networks
        WHERE (TG_OP IN ('INSERT', 'UPDATE') AND NEW.ip_address <<= cidr)
           OR (TG_OP IN ('UPDATE', 'DELETE') AND OLD.ip_address <<= cidr)
    LOOP
        UPDATE networks SET
            host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE NOT ip_vacated AND ip_address <<= network_record.cidr
            ),
            active_host_count = (
                SELECT COUNT(*) FROM hosts
                WHERE NOT ip_vacated AND ip_address <<= network_record.cidr AND status = 'up'
            ),
            updated_at = NOW()
        WHERE id = network_record.id;
    END LOOP;
    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trigger_update_network_counts_update ON hosts;
CREATE TRIGGER trigger_update_network_counts_update
    AFTER UPDATE OF ip_address, status, ip_vacated ON hosts
    FOR EACH ROW EXECUTE FUNCTION update_network_host_counts();

CREATE TABLE IF NOT EXISTS host_ip_history (
    id         UUID        PRIMARY KEY DEFAULT uuid_generate_v4(),
    host_id    UUID        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    ip_address INET        NOT NULL,
    first_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    is_current BOOLEAN     NOT NULL DEFAULT TRUE
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_host_ip_history_host_ip
    ON host_ip_history (host_id, ip_address);
CREATE INDEX IF NOT EXISTS idx_host_ip_history_ip
    ON host_ip_history (ip_address);

CREATE TABLE IF NOT EXISTS host_known_macs (
    host_id     UUID        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    mac_address MACADDR     NOT NULL,
    first_seen  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (host_id, mac_address)
);

CREATE INDEX IF NOT EXISTS idx_host_known_macs_mac
    ON host_known_macs (mac_address);

CREATE TABLE IF NOT EXISTS host_mac_conflicts (
    host_id      UUID         NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    reported_mac MACADDR      NOT NULL,
    vendor       VARCHAR(255),
    first_seen   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_seen    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (host_id, reported_mac)
);

CREATE TABLE IF NOT EXISTS host_dismissed_duplicates (
    host_low     UUID        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    host_high    UUID        NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    dismissed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (host_low, host_high),
    CONSTRAINT host_dismissed_duplicates_order CHECK (host_low < host_high)
);

-- Seed history from existing hosts.
INSERT INTO host_ip_history (host_id, ip_address, first_seen, last_seen, is_current)
SELECT id, ip_address, COALESCE(first_seen, NOW()), COALESCE(last_seen, NOW()), NOT ip_vacated
FROM hosts
ON CONFLICT (host_id, ip_address) DO NOTHING;

INSERT INTO host_known_macs (host_id, mac_address, first_seen, last_seen)
SELECT id, mac_address, COALESCE(first_seen, NOW()), COALESCE(last_seen, NOW())
FROM hosts
WHERE mac_address IS NOT NULL
ON CONFLICT (host_id, mac_address) DO NOTHING;
