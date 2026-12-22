-- Migration 069: the certificate names that resolve to the host.
-- After banner grabbing, each CN and SAN of a certificate is looked up in
-- DNS. dns_names holds the ones whose A/AAAA answer includes the host's
-- address, names that resolve directly before CNAME aliases; they settle the
-- host's display name. dns_checked_at is when that lookup last ran, NULL
-- when it has not run for the certificate's current names.

ALTER TABLE certificates
    ADD COLUMN IF NOT EXISTS dns_names      TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS dns_checked_at TIMESTAMPTZ;
