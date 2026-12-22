-- Migration 071: allow only one active global exclusion of a range.
-- idx_network_exclusions_unique covers (network_id, excluded_cidr), but NULL
-- network_ids never compare equal, so global duplicates got through. The
-- extra copies already stored are disabled, keeping the oldest.
-- Hold off writes until the index exists, so a duplicate inserted after the
-- cleanup can't make building it fail. Reads carry on.
LOCK TABLE network_exclusions IN SHARE ROW EXCLUSIVE MODE;

UPDATE network_exclusions
   SET enabled = false
 WHERE id IN (
    SELECT id
      FROM (
        SELECT id, ROW_NUMBER() OVER (PARTITION BY excluded_cidr ORDER BY created_at, id) AS copy
          FROM network_exclusions
         WHERE network_id IS NULL AND enabled = true
      ) AS active_global
     WHERE copy > 1
 );

CREATE UNIQUE INDEX IF NOT EXISTS idx_network_exclusions_global_unique
    ON network_exclusions (excluded_cidr)
    WHERE network_id IS NULL AND enabled = true;
