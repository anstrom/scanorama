-- PostgreSQL inet equality includes the prefix. A legacy 192.0.2.7/24 and
-- 192.0.2.7/32 can therefore both satisfy the unique index from 065. Compare
-- host bits exactly, never all neighbours in the subnet. Only index exceptions.
CREATE INDEX IF NOT EXISTS idx_hosts_current_masked_address
    ON hosts ((host(ip_address)::inet))
    WHERE retired_at IS NULL AND masklen(ip_address) <> CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END;

-- Keep every original ID, prefix and link. A lone masked address also needs
-- review before matching a new report, since an exact IP lookup would miss it.
-- Allow point lookups to use the partial index even with two uses of masked.
CREATE OR REPLACE VIEW host_address_review AS
WITH masked AS NOT MATERIALIZED (
    SELECT id AS host_id, device_id, ip_address AS stored_ip, host(ip_address)::inet AS address
    FROM hosts
    WHERE retired_at IS NULL AND masklen(ip_address) <> CASE family(ip_address) WHEN 4 THEN 32 ELSE 128 END
), affected AS (
    SELECT host_id, device_id, stored_ip, address FROM masked
    UNION ALL
    SELECT id, device_id, ip_address, ip_address
    FROM hosts
    WHERE retired_at IS NULL AND ip_address IN (SELECT address FROM masked)
)
SELECT host_id, device_id, stored_ip, address,
       count(*) OVER (PARTITION BY address) AS current_records
FROM affected;

COMMENT ON VIEW host_address_review IS
    'Current records requiring prefix review. A count above one means multiple records share one IP.';
