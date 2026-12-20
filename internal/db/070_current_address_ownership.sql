-- Address reuse is safe only while one current row per IP is enforced.
-- Check the index from 065 under the same lock required by DROP CONSTRAINT.
-- Older writers using bare ON CONFLICT (ip_address) must be stopped first.
DO $$
BEGIN
    LOCK TABLE hosts IN ACCESS EXCLUSIVE MODE;
    IF NOT EXISTS (
        SELECT 1
        FROM pg_index i
        JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
        WHERE i.indrelid = 'hosts'::regclass
          AND i.indexrelid = to_regclass('idx_hosts_current_ip_address')
          AND i.indisunique AND i.indisvalid AND i.indisready AND i.indimmediate
          AND i.indnkeyatts = 1 AND a.attname = 'ip_address'
          AND pg_get_expr(i.indpred, i.indrelid) = format('(%I IS NULL)', 'retired_at')
    ) THEN
        RAISE EXCEPTION 'Cannot remove unique_ip_address without the current-host unique index from migration 065';
    END IF;

    ALTER TABLE hosts DROP CONSTRAINT IF EXISTS unique_ip_address;
END;
$$;
