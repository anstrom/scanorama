-- Migration 090: check MAC conflicts after a scan write's lock wait (#2040).
--
-- Discovery locks the incumbent FOR UPDATE before recording a MAC conflict.
-- It can leave the host row and its address unchanged, so neither a recheck
-- of the row nor the address marker of migration 087 shows the conflict to a
-- scan that waited. A check in the scan's own statement would still use the
-- snapshot from before the wait. VOLATILE gives the query here a fresh one.
--
-- Returns what scan_address_owner returns, but no row for a host with a
-- pending MAC conflict unless seen_mac, the MAC that answered the scan, is
-- its own or a known one. A floating address changes MAC by design and is
-- never held (match noMACConflictSQL). The host stays locked through the write.
CREATE OR REPLACE FUNCTION scan_write_owner(
    address inet, before_scan pg_snapshot, selected uuid, seen_mac macaddr
) RETURNS TABLE(owner uuid) LANGUAGE plpgsql VOLATILE AS $$
BEGIN
    SELECT o.owner INTO owner FROM scan_address_owner(address, before_scan, selected) o;
    IF NOT FOUND THEN
        RETURN;
    END IF;
    IF EXISTS (
        SELECT 1 FROM hosts h
        WHERE h.id = owner AND NOT h.is_vip
          AND EXISTS (SELECT 1 FROM host_mac_conflicts c WHERE c.host_id = h.id)
          -- Two NULLs are no match: a down host shows no MAC.
          AND (h.mac_address = seen_mac) IS NOT TRUE
          AND NOT EXISTS (SELECT 1 FROM host_known_macs m
              WHERE m.host_id = h.id AND m.mac_address = seen_mac)
    ) THEN
        RETURN;
    END IF;
    RETURN NEXT;
END;
$$;
