-- A router or proxy may answer for several addresses. A MAC seen at two
-- addresses in one discovery run cannot identify a move on its own.
-- Keep lookups by MAC independent of the size of unrelated report history.
CREATE INDEX IF NOT EXISTS idx_discovery_observed_mac
    ON host_observations (observed_mac, run_id, observed_ip)
    WHERE observation_kind = 'discovery' AND observed_mac IS NOT NULL;

-- Candidates can also hold non-MAC evidence. Only interpret the canonical
-- form written by the inventory repositories. An unrelated JSON value must
-- never break an index build or a subsequent lookup.
CREATE OR REPLACE FUNCTION discovery_candidate_mac(evidence JSONB) RETURNS MACADDR
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT CASE WHEN evidence->>'mac' ~ '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
                THEN (evidence->>'mac')::macaddr END
$$;

CREATE INDEX IF NOT EXISTS idx_discovery_candidate_mac
    ON host_address_candidates (discovery_candidate_mac(candidate_evidence));

-- Use only reported addresses. The host may since have changed or retired.
-- A reviewed merge leaves a copy in each history at the same address.
CREATE OR REPLACE VIEW shared_discovery_macs AS
SELECT observed_mac, run_id, count(DISTINCT observed_ip) AS address_count
FROM (
    SELECT observed_mac, run_id, observed_ip
    FROM host_observations
    WHERE observation_kind = 'discovery' AND observed_mac IS NOT NULL
    UNION ALL
    SELECT discovery_candidate_mac(c.candidate_evidence), o.run_id, o.observed_ip
    FROM host_address_candidate_observations o
    JOIN host_address_candidates c ON c.host_id = o.host_id AND c.id = o.candidate_id
    WHERE o.observation_kind = 'discovery' AND o.observed_ip IS NOT NULL
) reports
WHERE observed_mac IS NOT NULL
GROUP BY observed_mac, run_id
HAVING count(DISTINCT observed_ip) > 1;

COMMENT ON VIEW shared_discovery_macs IS
    'MACs reported at multiple distinct IPs in a single retained discovery run, including reports held for review.';

-- Check the actual MAC from the snapshot trigger. This is a backstop for
-- retained reports. The writer must also check the complete incoming batch
-- before linking its first address. Never rewrite an earlier decision.
CREATE OR REPLACE FUNCTION check_assignment_shared_mac() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM shared_discovery_macs WHERE observed_mac = NEW.observed_mac) THEN
        RAISE EXCEPTION 'automatic assignment requires a MAC without shared discovery reports'
            USING ERRCODE = '23514', CONSTRAINT = 'assignment_mac_not_shared';
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS check_assignment_shared_mac ON device_assignment_evidence;
CREATE TRIGGER check_assignment_shared_mac
    AFTER INSERT ON device_assignment_evidence
    FOR EACH ROW EXECUTE FUNCTION check_assignment_shared_mac();
