-- Keep the outcome of extended probing separate from later banner and script reads.
ALTER TABLE port_banners
    ADD COLUMN extended_probe_origin evidence_origin,
    ADD COLUMN extended_probe_service text;
