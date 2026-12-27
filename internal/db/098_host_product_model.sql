-- Store the optional model as part of a user's product answer for this host.
ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS product_confirmation_model TEXT,
    DROP CONSTRAINT IF EXISTS hosts_product_confirmation_model_check;

ALTER TABLE hosts
    ADD CONSTRAINT hosts_product_confirmation_model_check
        CHECK (product_confirmation_model IS NULL
            OR (product_confirmation_status IS NOT DISTINCT FROM 'confirmed'
                AND char_length(product_confirmation_model) BETWEEN 1 AND 120
                -- Reject C0 and C1 controls, including DEL. PostgreSQL TEXT already excludes NUL.
                AND product_confirmation_model COLLATE "C" !~ U&'[\0001-\001F\007F-\009F]'));
