ALTER TABLE scan_jobs
    DROP CONSTRAINT scan_jobs_network_id_fkey,
    ADD CONSTRAINT scan_jobs_network_id_fkey
        FOREIGN KEY (network_id) REFERENCES networks(id) ON DELETE SET NULL;

-- Cancel pending jobs while their network_id still identifies this network.
-- Completed and running jobs keep their results when the FK clears the link.
CREATE OR REPLACE FUNCTION prepare_network_deletion() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE scan_jobs
    SET status = 'failed', started_at = NOW(), completed_at = NOW(),
        error_message = 'network was deleted'
    WHERE network_id = OLD.id AND status = 'pending';

    UPDATE scheduled_jobs
    SET enabled = false, next_run = NULL, updated_at = NOW()
    WHERE config->>'network_id' = OLD.id::text AND (enabled OR next_run IS NOT NULL);

    RETURN OLD;
END;
$$;

CREATE TRIGGER prepare_network_deletion
    BEFORE DELETE ON networks FOR EACH ROW EXECUTE FUNCTION prepare_network_deletion();
