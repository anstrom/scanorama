-- Migration 085: when a host was last observed (#1968)
--
-- hosts.last_seen is moved by every write that concerns a host: a sweep that
-- saw it, but also a scan storing its results long after the host answered, a
-- DNS sweep that found a PTR record, a merge and a user adding the host. The
-- "Possible Duplicates" list needs to know when a host really answered, so two
-- columns record that apart from last_seen.
--
--   last_observed_at         the latest time one of our own probes got an
--                            answer from the host: the time a sweep recorded
--                            it, or the time of a scan that reached it. Only
--                            ever raised.
--   last_unobserved_seen_at  the latest time the record, or one merged into
--                            it, was recorded as seen without such an
--                            observation behind it. It is the time an
--                            observation has to reach before the record can be
--                            read by its observations alone, and is NULL once
--                            one has.
--
-- Every existing host starts without an observation: none of the stored times
-- is known to be one. The second column takes last_seen, so the list reads
-- such a host as widely as before until a sweep or a scan sees it again.

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS last_observed_at        TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_unobserved_seen_at TIMESTAMPTZ;

COMMENT ON COLUMN hosts.last_observed_at IS
    'Latest time a sweep or a scan got an answer from the host; never a storage time';
COMMENT ON COLUMN hosts.last_unobserved_seen_at IS
    'Latest time the record was seen without an observation behind it; NULL once an observation has reached it';

-- A host without last_seen keeps the time it was marked gone, as the list used
-- for it before, and otherwise counts as possibly present until now.
UPDATE hosts
SET last_unobserved_seen_at =
        COALESCE(last_seen, CASE WHEN status = 'gone' THEN status_changed_at END, NOW())
WHERE last_observed_at IS NULL
  AND last_unobserved_seen_at IS NULL;

-- A host inserted without an observation gets the same bound, whatever inserts
-- it: a user, a resolved MAC conflict, a DNS sweep or a scan without a time.
-- On an upsert this runs before the conflict is found, so the conflict update
-- must not copy the value from EXCLUDED.
CREATE OR REPLACE FUNCTION set_host_unobserved_seen()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    IF NEW.last_observed_at IS NULL THEN
        NEW.last_unobserved_seen_at := COALESCE(
            NEW.last_unobserved_seen_at, NEW.last_seen,
            CASE WHEN NEW.status = 'gone' THEN NEW.status_changed_at END, NOW());
    ELSIF NEW.last_unobserved_seen_at <= NEW.last_observed_at THEN
        NEW.last_unobserved_seen_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS host_unobserved_seen ON hosts;

CREATE TRIGGER host_unobserved_seen
    BEFORE INSERT ON hosts
    FOR EACH ROW
    EXECUTE FUNCTION set_host_unobserved_seen();

-- A host has an observation or the bound one has to reach, and a bound an
-- observation has reached is gone.
ALTER TABLE hosts DROP CONSTRAINT IF EXISTS hosts_observation_evidence;

ALTER TABLE hosts ADD CONSTRAINT hosts_observation_evidence CHECK (
    COALESCE(last_observed_at, last_unobserved_seen_at) IS NOT NULL
    AND (last_observed_at IS NULL
         OR last_unobserved_seen_at IS NULL
         OR last_unobserved_seen_at > last_observed_at)
);
