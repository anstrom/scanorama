-- HostRepository.UpdateDetectedOS stores each detection of an OS as an observation,
-- with the address, MAC and period it was read in. What an operator sets, confirms
-- or resets is a decision (migration 101) and no observation. So the OS columns of
-- hosts are only what is shown, and nothing is read from their changes any more.
DROP TRIGGER IF EXISTS identity_pinned_os ON hosts;
DROP FUNCTION IF EXISTS capture_pinned_os_detection();

-- Records only that a host lost an address.
CREATE OR REPLACE FUNCTION capture_host_identity() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT OLD.ip_vacated AND (OLD.ip_address <> NEW.ip_address OR NEW.ip_vacated) THEN
        INSERT INTO identity_observations(host_id, observed_at, address, source, state)
        VALUES (NEW.id, clock_timestamp(), OLD.ip_address, 'inventory', 'retired');
    END IF;
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS identity_host ON hosts;
CREATE TRIGGER identity_host AFTER UPDATE OF ip_address, ip_vacated
ON hosts FOR EACH ROW EXECUTE FUNCTION capture_host_identity();
