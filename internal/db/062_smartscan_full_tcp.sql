-- Migration 062: settings for opt-in conditional Full TCP (1-65535) Smart Scan
-- follow-ups on genuinely fast, non-filtered hosts.
INSERT INTO settings (key, value, type, description) VALUES
    ('smartscan.auto_full_tcp',
     'false',
     'bool',
     'Automatically queue a Full TCP (1-65535) scan for fast, non-filtered hosts after initial scanning'),
    ('smartscan.full_tcp_max_ms_per_port',
     '20',
     'int',
     'Maximum latest ms/port allowed for automatic Full TCP eligibility (0 = default 20)'),
    ('smartscan.full_tcp_min_sample_ports',
     '20',
     'int',
     'Minimum ports scanned in the latest timing sample before Full TCP eligibility (0 = default 20)'),
    ('smartscan.full_tcp_cooldown_days',
     '30',
     'int',
     'Minimum days between automatic Full TCP scans for the same host (0 = default 30)')
ON CONFLICT (key) DO NOTHING;
