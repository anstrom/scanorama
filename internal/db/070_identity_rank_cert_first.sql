-- Migration 070: rank DNS-verified certificate names first in the identity
-- resolver's default order. Certificate names now count only when DNS
-- resolves them to the host (certificates.dns_names, migration 069), and
-- such a name settles the host's name ahead of mDNS, SNMP, zone and PTR
-- names. An order an operator has edited is left alone.
UPDATE settings
   SET value = '["cert","mdns","snmp","dns_zone","ptr"]'::jsonb,
       updated_at = NOW()
 WHERE key = 'identity.rank_order'
   AND value = '["mdns","snmp","dns_zone","ptr","cert"]'::jsonb;
