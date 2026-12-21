-- Hardware identifier and optional OS version advertised in DNS-SD TXT records.
ALTER TABLE hosts
    ADD COLUMN IF NOT EXISTS mdns_model TEXT,
    ADD COLUMN IF NOT EXISTS mdns_osxvers TEXT;
