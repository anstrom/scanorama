-- A discovery report identifies an address before its inventory host ID is
-- known. Keep the first result for that address in this run, even if the host
-- is later deleted or another device takes the address. Prior observations
-- lack the original input digest, so there is no reliable backfill.
CREATE TABLE IF NOT EXISTS discovery_inventory_receipts (
    run_id          UUID        NOT NULL REFERENCES discovery_jobs(id) ON DELETE CASCADE,
    observed_ip     INET        NOT NULL,
    host_id         UUID        NOT NULL,
    outcome         TEXT        NOT NULL,
    candidate_id    UUID,
    report_digest   BYTEA       NOT NULL,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (run_id, observed_ip),
    UNIQUE (run_id, host_id),
    CONSTRAINT discovery_receipt_single_address CHECK (
        masklen(observed_ip) = CASE family(observed_ip) WHEN 4 THEN 32 ELSE 128 END
    ),
    CONSTRAINT discovery_receipt_outcome CHECK (
        (outcome IN ('created', 'updated') AND candidate_id IS NULL)
        OR (outcome = 'held' AND candidate_id IS NOT NULL)
    ),
    CONSTRAINT discovery_receipt_digest CHECK (octet_length(report_digest) = 32)
);

COMMENT ON TABLE discovery_inventory_receipts IS
    'Original inventory result per discovery run and address. Pruned with the job. Held reports are not sightings.';
COMMENT ON COLUMN discovery_inventory_receipts.host_id IS
    'Snapshot of the original host ID. Deleting inventory must not let a retry recreate or update a host.';
COMMENT ON COLUMN discovery_inventory_receipts.candidate_id IS
    'Snapshot of the comparison ID for a held report, independent of later review decisions.';
COMMENT ON COLUMN discovery_inventory_receipts.report_digest IS
    'SHA-256 of the normalized report for retry comparison. Never derived from mutable inventory.';
