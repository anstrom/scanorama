-- The same address can fall in several networks. Preserve the scope assigned
-- to the run, never infer it from current membership or a surviving job.
-- A network and discovery method do not establish direct layer-2 visibility.
-- Keep snapshots independent of job pruning and network deletion.
ALTER TABLE host_observations
    ADD COLUMN IF NOT EXISTS observed_network CIDR,
    ADD COLUMN IF NOT EXISTS observed_network_id UUID,
    ADD COLUMN IF NOT EXISTS discovery_method TEXT;

-- One candidate can collect reports from different runs and networks. The
-- original address belongs to the individual report, even before review.
ALTER TABLE host_address_candidate_observations
    ADD COLUMN IF NOT EXISTS observed_ip INET,
    ADD COLUMN IF NOT EXISTS observed_network CIDR,
    ADD COLUMN IF NOT EXISTS observed_network_id UUID,
    ADD COLUMN IF NOT EXISTS discovery_method TEXT;

-- Old writers can omit all new fields. Ad hoc runs can have a target CIDR
-- without a registered network ID. Only positive discovery methods apply.
-- Enforce identical rules on both sides of a review without scanning history
-- while the ALTER TABLE locks are held.
DO $$
DECLARE
    history REGCLASS;
BEGIN
    FOREACH history IN ARRAY ARRAY['host_observations'::regclass, 'host_address_candidate_observations'::regclass]
    LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_constraint WHERE conrelid = history AND conname = 'observation_network_scope'
        ) THEN
            EXECUTE format($check$
                ALTER TABLE %s ADD CONSTRAINT observation_network_scope CHECK (
                    (observed_network IS NULL AND observed_network_id IS NULL AND discovery_method IS NULL)
                    OR (
                        observed_network IS NOT NULL AND observed_ip IS NOT NULL
                        AND observed_ip <<= observed_network
                        AND (
                            (observation_kind = 'discovery' AND discovery_method IS NOT NULL
                                AND discovery_method IN ('ping', 'arp', 'icmp', 'tcp'))
                            OR (observation_kind <> 'discovery' AND discovery_method IS NULL)
                        )
                    )
                ) NOT VALID
            $check$, history);
        END IF;
    END LOOP;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'host_address_candidate_observations'::regclass
          AND conname = 'candidate_observation_single_address'
    ) THEN
        ALTER TABLE host_address_candidate_observations ADD CONSTRAINT candidate_observation_single_address
            CHECK (masklen(observed_ip) = CASE family(observed_ip) WHEN 4 THEN 32 ELSE 128 END) NOT VALID;
    END IF;
END;
$$;
