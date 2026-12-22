-- Migration 072: the product a user says a host is (#1635).
-- This is a user-supplied annotation. Automatic product matching, device
-- type and public contributions never read or write it.
-- 'confirmed' names a catalog product; 'none' records that none of the
-- offered products fits; 'unknown' that the user does not know.

ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS product_confirmation_status TEXT,
    ADD COLUMN IF NOT EXISTS product_confirmation_id     TEXT,
    ADD COLUMN IF NOT EXISTS product_confirmation_reason TEXT,
    ADD COLUMN IF NOT EXISTS product_confirmed_at        TIMESTAMPTZ;

-- Drop-then-add keeps the migration re-runnable.
ALTER TABLE hosts
    DROP CONSTRAINT IF EXISTS hosts_product_confirmation_status_check,
    DROP CONSTRAINT IF EXISTS hosts_product_confirmation_id_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_product_confirmation_status_check
        CHECK (product_confirmation_status IS NULL
            OR product_confirmation_status IN ('confirmed', 'none', 'unknown')),
    -- A product ID goes with 'confirmed' and with nothing else.
    ADD CONSTRAINT hosts_product_confirmation_id_check
        CHECK ((COALESCE(product_confirmation_status, '') = 'confirmed')
             = (COALESCE(product_confirmation_id, '') <> ''));
