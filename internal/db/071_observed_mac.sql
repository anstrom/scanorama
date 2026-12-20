-- A host's current MAC cannot establish what an earlier report contained.
-- Leave legacy sightings and reports without MAC evidence unknown.
ALTER TABLE host_observations ADD COLUMN IF NOT EXISTS observed_mac MACADDR;

-- Match individualMAC in the inventory writer. The low bit of the first
-- octet marks a group address. Locally administered addresses are valid.
-- The new column starts NULL on every old row. Enforce the check on writes
-- without scanning the observation history under the ALTER TABLE lock.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'host_observations'::regclass
          AND conname = 'host_observations_individual_mac'
    ) THEN
        ALTER TABLE host_observations ADD CONSTRAINT host_observations_individual_mac CHECK (
            observed_mac <> '00:00:00:00:00:00'::macaddr
            AND (observed_mac & '01:00:00:00:00:00'::macaddr) = '00:00:00:00:00:00'::macaddr
        ) NOT VALID;
    END IF;
END;
$$;

COMMENT ON COLUMN host_observations.observed_mac IS
    'Individual MAC reported in this observation. NULL means unknown. Never inferred from the current host or device.';
