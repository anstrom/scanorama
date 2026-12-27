-- Migration 092: the port rows of a report are not a sighting (#2053)
--
-- Every port row a scan stores moves the host's last_seen to now. The report
-- of a scan another machine ran is stored after that scan, sometimes long
-- after, and the host was seen when the scan saw it: the scan write records
-- that time (HostRepository.ForRemoteScan). Its port rows leave it alone.

CREATE OR REPLACE FUNCTION update_host_last_seen()
RETURNS TRIGGER AS $$
BEGIN
    UPDATE hosts
    SET last_seen = NOW()
    WHERE id = NEW.host_id
      AND NOT EXISTS (SELECT 1 FROM scan_jobs j WHERE j.id = NEW.job_id AND j.source = 'remote');
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
