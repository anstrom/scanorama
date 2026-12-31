-- One successful PTR answer per address, with the period and lookup time
-- shared by all its names. Merges preserve the period of the kept address.
CREATE TABLE reverse_name_observations (
    ip_address inet PRIMARY KEY,
    period bigint NOT NULL,
    observed_at timestamptz NOT NULL,
    names text[] NOT NULL CHECK (cardinality(names) > 0)
);

-- The cache dates each value a microsecond apart to preserve answer order.
-- The newest timestamp is the start of the lookup. Only copy values that
-- can be attributed to the current period. An open MAC conflict leaves it
-- unknown which device was named.
INSERT INTO reverse_name_observations (ip_address, period, observed_at, names)
SELECT held.ip_address, held.period, max(dns.resolved_at),
       array_agg(dns.resolved_value ORDER BY dns.resolved_at DESC, dns.resolved_value)
FROM address_periods held
JOIN hosts ON hosts.ip_address = held.ip_address AND NOT hosts.ip_vacated
JOIN dns_cache dns ON dns.direction = 'reverse' AND dns.lookup_key = host(held.ip_address)
WHERE dns.last_error IS NULL AND dns.resolved_value <> '' AND dns.resolved_at > held.changed_at
  AND (hosts.is_vip OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = hosts.id))
GROUP BY held.ip_address, held.period;
