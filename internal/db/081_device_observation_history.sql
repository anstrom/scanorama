-- Search across addresses by the device recorded on each accepted report.
-- Keep the host history order, breaking ties by host when a single run
-- observes multiple addresses of the same device at the same instant.
CREATE INDEX IF NOT EXISTS idx_host_observations_device_history
    ON host_observations (device_id_at_observation, observed_at DESC, run_id DESC, observation_kind, host_id)
    WHERE device_id_at_observation IS NOT NULL;
