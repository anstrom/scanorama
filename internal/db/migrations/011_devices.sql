-- A null device_id is an explicit separation. Automatic membership is derived
-- from current interface observations, so expiry needs no cleanup job.
CREATE TABLE device_members (
    host_id uuid PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
    device_id uuid,
    decided_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX device_interface_reports ON identity_observations(observed_at)
    WHERE source = 'ubiquiti.discovery' AND state = 'collected';

-- Scans update last_seen and other host fields. Only date a change of the
-- operator's value. Older installations have no decision date for these
-- fields, so preexisting values tie until the first edit.
ALTER TABLE hosts ADD COLUMN name_decided_at timestamptz,
                  ADD COLUMN type_decided_at timestamptz;

CREATE FUNCTION date_host_choices() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('scanorama.merging_host', true) = 'on' THEN
        RETURN NEW;
    END IF;
    IF (NEW.custom_name IS NOT NULL AND (TG_OP = 'INSERT' OR NEW.custom_name IS DISTINCT FROM OLD.custom_name)) OR
        (NEW.hostname_source = 'manual' AND NEW.custom_name IS NULL AND (NEW.hostname, NEW.hostname_source)
            IS DISTINCT FROM (OLD.hostname, OLD.hostname_source)) THEN
        NEW.name_decided_at = clock_timestamp();
    END IF;
    IF NEW.device_type_source IN ('confirmed','manual') AND
        (TG_OP = 'INSERT' OR (NEW.device_type, NEW.device_type_source)
        IS DISTINCT FROM (OLD.device_type, OLD.device_type_source)) THEN
        NEW.type_decided_at = clock_timestamp();
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER date_host_choices BEFORE INSERT OR UPDATE OF custom_name, hostname, hostname_source,
    device_type, device_type_source ON hosts FOR EACH ROW EXECUTE FUNCTION date_host_choices();
