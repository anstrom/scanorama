-- Group alert rules were never evaluated and the API refused them. A rule that
-- names only a group would have no target left.
DELETE FROM alert_rules WHERE host_id IS NULL AND tag IS NULL;

-- Dropping the column also drops its index, its foreign key and the check that
-- a rule has one target.
ALTER TABLE alert_rules DROP COLUMN group_id;
ALTER TABLE alert_rules
    ADD CONSTRAINT alert_rules_single_target CHECK ((host_id IS NULL) <> (tag IS NULL));

-- Nothing evaluated the filter rule of a group.
ALTER TABLE host_groups DROP COLUMN filter_rule;
