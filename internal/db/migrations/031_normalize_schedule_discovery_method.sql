-- Network and discovery job columns already enforce the current method names.
-- Older discovery schedules could store the alias in their JSON config.
UPDATE scheduled_jobs
SET config = jsonb_set(config, '{method}', '"tcp"')
WHERE type = 'discovery' AND config->>'method' = 'tcp_connect';
