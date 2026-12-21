-- Migration 065: router ARP enrichment — a network's gateway and where a host's MAC came from.
--
--   networks.gateway_ip            — the router whose ARP table (read over SNMP) supplies MAC
--                                    addresses for hosts on a routed subnet the scanner cannot ARP.
--   hosts.mac_source               — how mac_address was learned: 'arp' (seen on the scanner's own
--                                    segment), 'arp_router' (read from the gateway's ARP table).
--                                    NULL for MACs stored before this migration, which were all
--                                    seen locally.
--   host_mac_conflicts.mac_source  — who reported the conflicting MAC, with the same values;
--                                    resolving the conflict gives the host this source. NULL for
--                                    conflicts recorded before this migration, all seen locally.

ALTER TABLE networks
    ADD COLUMN IF NOT EXISTS gateway_ip INET;

COMMENT ON COLUMN networks.gateway_ip IS
    'Router whose SNMP ARP table supplies MAC addresses for hosts on this network. NULL: none.';

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS mac_source VARCHAR(32);

ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_mac_source_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_mac_source_check CHECK (mac_source IS NULL OR mac_source IN ('arp', 'arp_router'));

COMMENT ON COLUMN hosts.mac_source IS
    'How mac_address was learned: arp (local segment) or arp_router (gateway ARP table over SNMP).';

ALTER TABLE host_mac_conflicts
    ADD COLUMN IF NOT EXISTS mac_source VARCHAR(32);

ALTER TABLE host_mac_conflicts DROP CONSTRAINT IF EXISTS host_mac_conflicts_mac_source_check;

ALTER TABLE host_mac_conflicts
    ADD CONSTRAINT host_mac_conflicts_mac_source_check
    CHECK (mac_source IS NULL OR mac_source IN ('arp', 'arp_router'));

COMMENT ON COLUMN host_mac_conflicts.mac_source IS
    'Who reported reported_mac: arp (local segment) or arp_router (gateway ARP table over SNMP).';
