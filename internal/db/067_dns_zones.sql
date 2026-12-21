-- DNS zones as an inventory source: a zone is synced from its provider (zone
-- transfer, or a cloud DNS API) and its forward records are matched to hosts
-- by address.

CREATE TABLE IF NOT EXISTS dns_zones (
    id                    UUID         PRIMARY KEY DEFAULT uuid_generate_v4(),
    -- Display label, unique so split-horizon copies of one zone stay apart.
    name                  VARCHAR(255) NOT NULL,
    -- The zone's FQDN, lowercase without the trailing dot.
    zone_name             VARCHAR(255) NOT NULL
        CHECK (zone_name <> '' AND zone_name = lower(zone_name) AND zone_name NOT LIKE '%.'),
    provider              VARCHAR(32)  NOT NULL
        CHECK (provider IN ('axfr', 'azure_dns', 'azure_private_dns')),
    -- NULL: the zone is global and its records match hosts in any network.
    network_id            UUID         REFERENCES networks(id) ON DELETE SET NULL,
    -- Non-secret provider settings, e.g. the AXFR server and TSIG key name.
    config                JSONB        NOT NULL DEFAULT '{}'::jsonb,
    -- The provider secret (TSIG secret, client secret), AES-256-GCM encrypted.
    secret_enc            TEXT,
    enabled               BOOLEAN      NOT NULL DEFAULT TRUE,
    -- 0 disables the periodic sync; the zone then syncs only on request.
    sync_interval_minutes INTEGER      NOT NULL DEFAULT 60
        CHECK (sync_interval_minutes = 0 OR sync_interval_minutes >= 5),
    last_synced_at        TIMESTAMPTZ,
    -- When the last sync, successful or not, finished: paces the periodic sync.
    last_attempted_at     TIMESTAMPTZ,
    last_serial           BIGINT,
    last_record_count     INTEGER      NOT NULL DEFAULT 0,
    last_matched_hosts    INTEGER      NOT NULL DEFAULT 0,
    last_error            TEXT,
    -- Bumped by every update: a sync started before an update stores neither
    -- its records nor its error, as they come from the zone's old settings.
    config_version        BIGINT       NOT NULL DEFAULT 1,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_dns_zones_name ON dns_zones (lower(name));
CREATE INDEX IF NOT EXISTS idx_dns_zones_network_id ON dns_zones (network_id) WHERE network_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_dns_zones_zone_name ON dns_zones (zone_name);

-- One row per record and resolved address: a CNAME whose intra-zone chain
-- ends at a round-robin name with two addresses has two rows, one per
-- address; a CNAME that resolves to nothing has one row without an address.
CREATE TABLE IF NOT EXISTS dns_zone_records (
    id          UUID         PRIMARY KEY DEFAULT uuid_generate_v4(),
    zone_id     UUID         NOT NULL REFERENCES dns_zones(id) ON DELETE CASCADE,
    fqdn        VARCHAR(255) NOT NULL,
    record_type VARCHAR(16)  NOT NULL,
    value       TEXT         NOT NULL,
    -- The address an A/AAAA record holds, or a CNAME's chain ends at.
    resolved_ip INET,
    ttl         INTEGER      NOT NULL DEFAULT 0,
    -- The current (non-vacated) host holding resolved_ip.
    host_id     UUID         REFERENCES hosts(id) ON DELETE SET NULL,
    last_seen   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- md5(value): a TXT value can outgrow a btree index entry.
CREATE UNIQUE INDEX IF NOT EXISTS idx_dns_zone_records_unique
    ON dns_zone_records (zone_id, fqdn, record_type, md5(value), resolved_ip) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS idx_dns_zone_records_zone_id ON dns_zone_records (zone_id);
CREATE INDEX IF NOT EXISTS idx_dns_zone_records_host_id
    ON dns_zone_records (host_id) WHERE host_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_dns_zone_records_resolved_ip
    ON dns_zone_records (resolved_ip) WHERE resolved_ip IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_dns_zone_records_fqdn ON dns_zone_records (lower(fqdn));
