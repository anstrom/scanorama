-- Discovery locks the incumbent FOR UPDATE before recording a MAC conflict.
-- It can leave the host row unchanged, so a conflict check in the locking
-- statement would still use the snapshot from before the wait. VOLATILE gives
-- the second query a fresh snapshot. Keep the lock through the probe write,
-- including any deletion of earlier DNS or TLS data.
CREATE OR REPLACE FUNCTION enrichment_host(host_id_arg uuid, probed_ip inet)
RETURNS SETOF uuid LANGUAGE plpgsql VOLATILE AS $$
DECLARE
    floating boolean;
BEGIN
    SELECT is_vip INTO floating FROM hosts
    WHERE id = host_id_arg AND ip_address = probed_ip AND NOT ip_vacated
    FOR UPDATE;
    IF NOT FOUND THEN
        RETURN;
    END IF;

    -- Match noMACConflictSQL: a floating address can change MAC by design.
    IF floating OR NOT EXISTS (SELECT 1 FROM host_mac_conflicts WHERE host_id = host_id_arg) THEN
        RETURN NEXT host_id_arg;
    END IF;
END;
$$;
