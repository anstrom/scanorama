-- Preserve the IDs and history of live and ended decisions alike.
UPDATE identity_decisions SET action = 'unknown' WHERE action = 'none';

ALTER TABLE identity_decisions
    DROP CONSTRAINT identity_decisions_action_check,
    ADD CONSTRAINT identity_decisions_action_check
        CHECK (action IN ('select', 'reject', 'unknown', 'revoke'));
