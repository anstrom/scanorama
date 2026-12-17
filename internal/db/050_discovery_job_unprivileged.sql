-- Migration 050: discovery_jobs.unprivileged
--
-- Without raw sockets nmap replaces a discovery's ICMP and ARP probes with
-- TCP connect probes and reports no MAC addresses. Record when a run did, so
-- a "ping" or "arp" job is not mistaken for one that sent those probes.
-- Earlier jobs keep false: how they ran was never recorded.

ALTER TABLE discovery_jobs
    ADD COLUMN IF NOT EXISTS unprivileged BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN discovery_jobs.unprivileged IS
    'nmap ran without raw sockets: TCP connect probes only, no ICMP or ARP, no MAC addresses';
