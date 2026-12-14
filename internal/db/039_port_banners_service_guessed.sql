-- Migration 039: mark port_banners service names that are only guesses.
--
-- Banner enrichment falls back to the port catalog (port_definitions) when it
-- cannot recognize a banner. Such a name says what usually listens on the port,
-- not what this host runs, so it must not count as an identified service: smart
-- scan would skip its service-detection stage and the knowledge score would
-- credit the host. Existing rows were identified from the banner itself.

ALTER TABLE port_banners
    ADD COLUMN IF NOT EXISTS service_guessed BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN port_banners.service_guessed IS
    'TRUE when service comes from the port catalog rather than the banner or a fingerprint rule';
