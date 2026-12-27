-- Migration 093: discovery_jobs.remote
--
-- A discovery can be run by another machine, with its own nmap, and sent here
-- as a report (scanorama discover --local). Record that, so a job on a
-- network this server cannot reach is not mistaken for one it ran itself.
-- Earlier jobs keep false: the server ran them all.

ALTER TABLE discovery_jobs
    ADD COLUMN IF NOT EXISTS remote BOOLEAN NOT NULL DEFAULT false;

COMMENT ON COLUMN discovery_jobs.remote IS
    'another machine ran the sweep and sent its nmap report to this server';
