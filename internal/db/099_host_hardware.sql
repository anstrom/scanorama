-- Inference is computed from current observations. NULL restores automatic mode.
ALTER TABLE hosts ADD COLUMN IF NOT EXISTS hardware_override text
    CHECK (hardware_override IN ('physical', 'virtual', 'unknown'));
