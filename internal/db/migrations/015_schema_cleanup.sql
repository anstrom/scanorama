-- Repair CIDR/IP GiST indexes, guard the network host-count trigger, drop
-- unused schema objects and extensions, tighten NOT NULL and CHECK constraints,
-- remove redundant/HOT-blocking indexes, and add missing foreign-key indexes.

-- 1. Repair GiST operator classes on inet/cidr columns.
-- 001_baseline installed btree_gist, whose default gist_inet_ops/gist_cidr_ops
-- only support ordering operators (<, =, >), not containment (<<=, >>=, &&).
-- Explicitly bind PostgreSQL's built-in pg_catalog.inet_ops so range lookups
-- use these indexes even if btree_gist cannot be dropped by a non-superuser.
DROP INDEX IF EXISTS idx_hosts_ip_address;
CREATE INDEX idx_hosts_ip_address ON hosts USING gist (ip_address pg_catalog.inet_ops);

DROP INDEX IF EXISTS idx_networks_cidr;
CREATE INDEX idx_networks_cidr ON networks USING gist (cidr pg_catalog.inet_ops);

DROP INDEX IF EXISTS idx_network_exclusions_cidr;
CREATE INDEX idx_network_exclusions_cidr ON network_exclusions USING gist (excluded_cidr pg_catalog.inet_ops);

-- 2. Fire update_network_host_counts() only when a counted field actually changes.
DROP TRIGGER IF EXISTS trigger_update_network_counts_update ON hosts;
CREATE TRIGGER trigger_update_network_counts_update
    AFTER UPDATE OF ip_address, status, ip_vacated ON hosts
    FOR EACH ROW
    WHEN (OLD.ip_address IS DISTINCT FROM NEW.ip_address
       OR OLD.status IS DISTINCT FROM NEW.status
       OR OLD.ip_vacated IS DISTINCT FROM NEW.ip_vacated)
    EXECUTE FUNCTION update_network_host_counts();

-- 3. Drop unused tables, views, functions, and duplicate trigger functions.
DROP TABLE IF EXISTS services;
DROP TABLE IF EXISTS api_key_roles;
DROP TABLE IF EXISTS roles;
DROP TABLE IF EXISTS host_history;

DROP VIEW IF EXISTS scan_performance_stats;
DROP VIEW IF EXISTS scan_type_usage_stats;

DROP FUNCTION IF EXISTS generate_host_ips(cidr, integer);
DROP FUNCTION IF EXISTS generate_host_ips_with_exclusions(cidr, uuid, integer);
DROP FUNCTION IF EXISTS get_network_info(cidr);
DROP FUNCTION IF EXISTS is_ip_excluded(inet, uuid);
DROP FUNCTION IF EXISTS cleanup_expired_api_keys();
DROP FUNCTION IF EXISTS get_recommended_udp_ports(text);
DROP FUNCTION IF EXISTS is_valid_scan_type(text);
DROP FUNCTION IF EXISTS update_modified_by();

DROP TRIGGER IF EXISTS trigger_api_keys_updated_at ON api_keys;
CREATE TRIGGER trigger_api_keys_updated_at
    BEFORE UPDATE ON api_keys
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trigger_network_exclusions_updated_at ON network_exclusions;
CREATE TRIGGER trigger_network_exclusions_updated_at
    BEFORE UPDATE ON network_exclusions
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trigger_networks_updated_at ON networks;
CREATE TRIGGER trigger_networks_updated_at
    BEFORE UPDATE ON networks
    FOR EACH ROW EXECUTE FUNCTION update_updated_at_column();

DROP FUNCTION IF EXISTS update_api_keys_updated_at();
DROP FUNCTION IF EXISTS update_network_exclusions_updated_at();
DROP FUNCTION IF EXISTS update_networks_updated_at();

-- Replace uuid-ossp defaults with built-in gen_random_uuid().
ALTER TABLE api_keys ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE discovery_jobs ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE dns_cache ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE dns_zone_records ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE dns_zones ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE host_ip_history ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE host_status_events ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE host_timeout_events ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE hosts ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE identity_observations ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE network_exclusions ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE networks ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE port_scans ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE scan_jobs ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE scheduled_jobs ALTER COLUMN id SET DEFAULT gen_random_uuid();
ALTER TABLE ui_sessions ALTER COLUMN id SET DEFAULT gen_random_uuid();

-- Drop the now-unused extensions when the migrating role has permission.
-- A non-superuser database owner may not own server-installed extensions;
-- leaving them installed is harmless once no schema object depends on them.
DO $$
BEGIN
    DROP EXTENSION IF EXISTS btree_gist;
EXCEPTION WHEN insufficient_privilege OR dependent_objects_still_exist THEN
    NULL;
END $$;

DO $$
BEGIN
    DROP EXTENSION IF EXISTS "uuid-ossp";
EXCEPTION WHEN insufficient_privilege OR dependent_objects_still_exist THEN
    NULL;
END $$;

-- 4. Tighten NOT NULL and CHECK constraints (backfilling legacy values first).
ALTER TABLE hosts DISABLE TRIGGER host_status_change;
UPDATE hosts SET status = 'unknown' WHERE status IS NULL;
ALTER TABLE hosts ENABLE TRIGGER host_status_change;
UPDATE hosts SET ignore_scanning = false WHERE ignore_scanning IS NULL;
UPDATE hosts SET discovery_method = 'tcp' WHERE discovery_method = 'tcp_connect';
UPDATE hosts SET discovery_method = NULL WHERE discovery_method = '';
ALTER TABLE hosts
    ALTER COLUMN status SET NOT NULL,
    ALTER COLUMN ignore_scanning SET NOT NULL,
    ADD CONSTRAINT hosts_discovery_method_check CHECK (
        discovery_method IS NULL OR discovery_method IN ('ping', 'tcp', 'arp', 'icmp', 'dns')
    );

UPDATE discovery_jobs SET status = 'pending' WHERE status IS NULL;
UPDATE discovery_jobs SET created_at = COALESCE(started_at, completed_at, NOW()) WHERE created_at IS NULL;
UPDATE discovery_jobs SET method = 'tcp' WHERE method = 'tcp_connect';
ALTER TABLE discovery_jobs
    ALTER COLUMN status SET NOT NULL,
    ALTER COLUMN created_at SET NOT NULL,
    ADD CONSTRAINT discovery_jobs_method_check CHECK (
        -- An empty method on a legacy run means the probe was unspecified.
        -- Keep it as recorded. New jobs resolve their method before insertion.
        method IN ('', 'ping', 'tcp', 'arp', 'icmp', 'dns')
    );

UPDATE scan_jobs
SET status = CASE
    WHEN started_at IS NULL THEN 'pending'
    WHEN completed_at IS NOT NULL THEN 'completed'
    ELSE 'failed'
END
WHERE status IS NULL;
UPDATE scan_jobs SET created_at = COALESCE(started_at, completed_at, NOW()) WHERE created_at IS NULL;
UPDATE scan_jobs SET source = NULL WHERE source = '';
UPDATE scan_jobs SET smart_stage = NULL WHERE smart_stage = '';
ALTER TABLE scan_jobs
    ALTER COLUMN status SET NOT NULL,
    ALTER COLUMN created_at SET NOT NULL,
    ADD CONSTRAINT scan_jobs_source_check CHECK (
        source IS NULL OR source IN ('api', 'auto', 'scheduled', 'remote')
    ),
    ADD CONSTRAINT scan_jobs_smart_stage_check CHECK (
        smart_stage IS NULL OR smart_stage IN (
            'os_detection', 'identity_enrichment', 'port_expansion', 'service_scan',
            'device_identification', 'refresh', 'full_tcp', 'timing_sample'
        )
    );

-- Only explicitly enabled schedules ran before the upgrade.
UPDATE scheduled_jobs SET enabled = false WHERE enabled IS NULL;
ALTER TABLE scheduled_jobs
    ALTER COLUMN enabled SET NOT NULL;

UPDATE networks n
SET (host_count, active_host_count) = (
    SELECT count(*), count(*) FILTER (WHERE status = 'up')
    FROM hosts
    WHERE NOT ip_vacated AND ip_address <<= n.cidr
)
WHERE host_count IS NULL OR active_host_count IS NULL;
ALTER TABLE networks
    ALTER COLUMN host_count SET NOT NULL,
    ALTER COLUMN active_host_count SET NOT NULL;

ALTER TABLE address_ports
    ADD CONSTRAINT address_ports_port_check CHECK (port >= 1 AND port <= 65535),
    ADD CONSTRAINT address_ports_transport_check CHECK (transport IN ('tcp', 'udp')),
    ADD CONSTRAINT address_ports_state_check CHECK (state IN ('open', 'closed', 'filtered', 'unknown'));

ALTER TABLE retained_port_states
    ADD CONSTRAINT retained_port_states_port_check CHECK (port >= 1 AND port <= 65535),
    ADD CONSTRAINT retained_port_states_protocol_check CHECK (protocol IN ('tcp', 'udp')),
    ADD CONSTRAINT retained_port_states_state_check CHECK (state IN ('open', 'closed', 'filtered', 'unknown'));

ALTER TABLE host_status_events
    ADD CONSTRAINT host_status_events_from_status_check CHECK (from_status IN ('up', 'down', 'unknown', 'gone')),
    ADD CONSTRAINT host_status_events_to_status_check CHECK (to_status IN ('up', 'down', 'unknown', 'gone'));

ALTER TABLE alert_rules
    ADD CONSTRAINT alert_rules_channel_type_check CHECK (channel_type IN ('webhook'));

-- 5. Drop redundant, unused, and HOT-blocking indexes; add missing FK indexes.
DROP INDEX IF EXISTS idx_api_keys_last_used;
DROP INDEX IF EXISTS idx_api_keys_active_valid;
DROP INDEX IF EXISTS idx_api_keys_key_hash;
DROP INDEX IF EXISTS idx_api_keys_active;

DROP INDEX IF EXISTS idx_port_scans_job_id;
DROP INDEX IF EXISTS idx_port_scans_job_host;
DROP INDEX IF EXISTS idx_port_scans_service_name;
DROP INDEX IF EXISTS idx_port_scans_service_detection;
DROP INDEX IF EXISTS idx_port_scans_state;
DROP INDEX IF EXISTS idx_port_scans_scanned_at;
-- Keep idx_port_scans_port for open_port filters across the inventory.
DROP INDEX IF EXISTS idx_port_scans_latest_state;

DROP INDEX IF EXISTS idx_hosts_discovery_method;
DROP INDEX IF EXISTS idx_hosts_discovery_status;
DROP INDEX IF EXISTS idx_hosts_os_family;
DROP INDEX IF EXISTS idx_hosts_os_family_status;
DROP INDEX IF EXISTS idx_hosts_ignore_scanning;
DROP INDEX IF EXISTS idx_hosts_status_last_seen;
DROP INDEX IF EXISTS idx_hosts_gone;
DROP INDEX IF EXISTS idx_hosts_last_seen;

DROP INDEX IF EXISTS idx_networks_active;
DROP INDEX IF EXISTS idx_networks_scan_enabled;
DROP INDEX IF EXISTS idx_networks_discovery_method;
DROP INDEX IF EXISTS idx_networks_last_discovery;
DROP INDEX IF EXISTS idx_networks_last_scan;

DROP INDEX IF EXISTS idx_scan_jobs_status;

DROP INDEX IF EXISTS idx_dns_cache_lookup;
DROP INDEX IF EXISTS idx_dns_cache_resolved_at;

DROP INDEX IF EXISTS idx_certificates_host;
DROP INDEX IF EXISTS idx_port_banners_host;

DROP INDEX IF EXISTS idx_scheduled_jobs_next_run_enabled;
DROP INDEX IF EXISTS idx_scheduled_jobs_enabled;

DROP INDEX IF EXISTS idx_scan_profiles_udp_type;

CREATE INDEX idx_scan_jobs_network_id ON scan_jobs (network_id) WHERE network_id IS NOT NULL;
CREATE INDEX idx_host_dismissed_duplicates_host_high ON host_dismissed_duplicates (host_high);
CREATE INDEX idx_ui_sessions_api_key_id ON ui_sessions (api_key_id) WHERE api_key_id IS NOT NULL;
