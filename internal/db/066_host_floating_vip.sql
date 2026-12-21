-- A floating address follows its IP, even when the backing node changes.
ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS is_vip BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS vip_reason TEXT;
