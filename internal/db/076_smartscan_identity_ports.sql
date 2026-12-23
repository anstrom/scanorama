-- Identity enrichment queries SNMP on UDP 161. Remove the old seeded
-- TCP port while preserving operator-configured port lists.
UPDATE settings
   SET value = '"22,80,443"'::jsonb,
       updated_at = NOW()
 WHERE key = 'smartscan.identity_enrichment.ports'
   AND value = '"22,80,161,443"'::jsonb;
