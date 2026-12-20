-- A device retired by a merge keeps its row so that history recorded under
-- its ID still resolves. Keep that row and its merge edge unchanged, and stop
-- new inventory from reaching it. Every rejection uses SQLSTATE P1533, which
-- the application reports as a conflict. Retired host links, dismissed
-- suggestions and existing MAC and name rows stay where they are.
--
-- Locking: a merge takes FOR UPDATE on both device rows, in ID order, before
-- it checks anything. A new link takes FOR KEY SHARE on its device, which
-- waits for that merge. Each check then runs in a separate statement, so
-- under READ COMMITTED it sees a merge that committed during the wait.

-- A device absorbed by another may not receive a new reference.
CREATE OR REPLACE FUNCTION guard_merged_device_reference() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM devices WHERE id = NEW.device_id FOR KEY SHARE;
    IF EXISTS (SELECT 1 FROM device_merges WHERE source_device_id = NEW.device_id) THEN
        RAISE EXCEPTION 'device % was merged into another device', NEW.device_id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    RETURN NEW;
END;
$$;

-- Only current links count. A retired host keeps the device it had.
DROP TRIGGER IF EXISTS guard_merged_device_host_insert ON hosts;
CREATE TRIGGER guard_merged_device_host_insert
    AFTER INSERT ON hosts
    FOR EACH ROW WHEN (NEW.device_id IS NOT NULL AND NEW.retired_at IS NULL)
    EXECUTE FUNCTION guard_merged_device_reference();

DROP TRIGGER IF EXISTS guard_merged_device_host_update ON hosts;
CREATE TRIGGER guard_merged_device_host_update
    AFTER UPDATE OF device_id, retired_at ON hosts
    FOR EACH ROW WHEN (NEW.device_id IS NOT NULL AND NEW.retired_at IS NULL
        AND (OLD.device_id IS DISTINCT FROM NEW.device_id OR OLD.retired_at IS NOT NULL))
    EXECUTE FUNCTION guard_merged_device_reference();

-- Check the proposed owner before ON CONFLICT and the actual owner on refresh.
DROP TRIGGER IF EXISTS guard_merged_device_mac ON device_known_macs;
CREATE TRIGGER guard_merged_device_mac
    BEFORE INSERT OR UPDATE ON device_known_macs
    FOR EACH ROW EXECUTE FUNCTION guard_merged_device_reference();

DROP TRIGGER IF EXISTS guard_merged_device_name ON device_known_names;
CREATE TRIGGER guard_merged_device_name
    BEFORE INSERT OR UPDATE ON device_known_names
    FOR EACH ROW EXECUTE FUNCTION guard_merged_device_reference();

-- A dismissed suggestion may stay. Reopening one would make it pending again.
DROP TRIGGER IF EXISTS guard_merged_device_suggestion_insert ON device_suggestions;
CREATE TRIGGER guard_merged_device_suggestion_insert
    AFTER INSERT ON device_suggestions
    FOR EACH ROW EXECUTE FUNCTION guard_merged_device_reference();

DROP TRIGGER IF EXISTS guard_merged_device_suggestion_update ON device_suggestions;
CREATE TRIGGER guard_merged_device_suggestion_update
    AFTER UPDATE OF device_id, dismissed ON device_suggestions
    FOR EACH ROW WHEN (OLD.device_id IS DISTINCT FROM NEW.device_id
        OR (OLD.dismissed IS TRUE AND NEW.dismissed IS NOT TRUE))
    EXECUTE FUNCTION guard_merged_device_reference();

-- An absorbed device cannot be edited. Neither end of a merge can be deleted
-- or change its ID, since history resolves through both.
CREATE OR REPLACE FUNCTION guard_merged_device_row() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM device_merges WHERE source_device_id = OLD.id) THEN
        RAISE EXCEPTION 'device % was merged into another device', OLD.id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    IF (TG_OP = 'DELETE' OR NEW.id <> OLD.id)
        AND EXISTS (SELECT 1 FROM device_merges WHERE target_device_id = OLD.id) THEN
        RAISE EXCEPTION 'device % holds the history of a merged device', OLD.id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS guard_merged_device_row ON devices;
CREATE TRIGGER guard_merged_device_row
    BEFORE UPDATE OR DELETE ON devices
    FOR EACH ROW EXECUTE FUNCTION guard_merged_device_row();

-- Validate a merge after the row and its correction reference are checked.
-- Foreign key triggers are named RI_..., which sorts before this name, so a
-- missing or mismatched correction still fails as a foreign key violation.
CREATE OR REPLACE FUNCTION guard_device_merge_insert() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
DECLARE
    locked INTEGER;
BEGIN
    SELECT count(*) INTO locked FROM (
        SELECT id FROM devices
        WHERE id IN (NEW.source_device_id, NEW.target_device_id)
        ORDER BY id FOR UPDATE
    ) l;
    IF locked < 2 THEN
        RAISE EXCEPTION 'merge of % into % needs both devices', NEW.source_device_id, NEW.target_device_id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    -- Only a live target can absorb a device, ruling out cycles.
    IF EXISTS (SELECT 1 FROM device_merges WHERE source_device_id = NEW.target_device_id) THEN
        RAISE EXCEPTION 'device % was merged into another device', NEW.target_device_id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    IF EXISTS (SELECT 1 FROM hosts WHERE device_id = NEW.source_device_id AND retired_at IS NULL) THEN
        RAISE EXCEPTION 'device % still has current addresses', NEW.source_device_id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    IF EXISTS (SELECT 1 FROM device_suggestions
               WHERE device_id = NEW.source_device_id AND dismissed IS NOT TRUE) THEN
        RAISE EXCEPTION 'device % still has pending suggestions', NEW.source_device_id
            USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
    END IF;
    RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS guard_device_merge_insert ON device_merges;
CREATE TRIGGER guard_device_merge_insert
    AFTER INSERT ON device_merges
    FOR EACH ROW EXECUTE FUNCTION guard_device_merge_insert();

-- A merge edge is permanent.
CREATE OR REPLACE FUNCTION reject_device_merge_change() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'device merges cannot be changed or removed'
        USING ERRCODE = 'P1533', TABLE = TG_TABLE_NAME;
END;
$$;

DROP TRIGGER IF EXISTS reject_device_merge_change ON device_merges;
CREATE TRIGGER reject_device_merge_change
    BEFORE UPDATE OR DELETE ON device_merges
    FOR EACH ROW EXECUTE FUNCTION reject_device_merge_change();

DROP TRIGGER IF EXISTS reject_device_merge_truncate ON device_merges;
CREATE TRIGGER reject_device_merge_truncate
    BEFORE TRUNCATE ON device_merges
    FOR EACH STATEMENT EXECUTE FUNCTION reject_device_merge_change();
