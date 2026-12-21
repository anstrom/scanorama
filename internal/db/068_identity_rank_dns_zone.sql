-- Rank DNS zone names (forward A/AAAA/CNAME records synced from configured
-- zones) between SNMP sysName and PTR in the identity resolver's default
-- order. An order an operator has edited is left alone.
UPDATE settings
   SET value = '["mdns","snmp","dns_zone","ptr","cert"]'::jsonb,
       updated_at = NOW()
 WHERE key = 'identity.rank_order'
   AND value = '["mdns","snmp","ptr","cert"]'::jsonb;
