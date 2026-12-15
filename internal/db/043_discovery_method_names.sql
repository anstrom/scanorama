-- Migration 042: one set of discovery method names
--
-- Networks accepted ping, tcp, arp and icmp; discovery jobs accepted ping,
-- arp, icmp, tcp_connect and dns. Both now use ping, tcp, arp, icmp and dns
-- (#1282). tcp_connect, the discovery API's old name for tcp, is still
-- accepted on input but stored as tcp, so rewrite the rows that have it.

ALTER TABLE networks DROP CONSTRAINT IF EXISTS networks_discovery_method_check;
ALTER TABLE networks ADD CONSTRAINT networks_discovery_method_check
    CHECK (discovery_method IN ('ping', 'tcp', 'arp', 'icmp', 'dns'));

COMMENT ON COLUMN networks.discovery_method IS 'Method for discovering hosts (ping, tcp, arp, icmp, dns)';

-- Renaming a method is not a change to the job, so keep updated_at as it is.
ALTER TABLE discovery_jobs DISABLE TRIGGER trigger_discovery_jobs_updated_at;
UPDATE discovery_jobs SET method = 'tcp' WHERE method = 'tcp_connect';
ALTER TABLE discovery_jobs ENABLE TRIGGER trigger_discovery_jobs_updated_at;

UPDATE hosts SET discovery_method = 'tcp' WHERE discovery_method = 'tcp_connect';
