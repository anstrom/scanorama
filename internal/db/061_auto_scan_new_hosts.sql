-- Migration 061: settings for automatic post-discovery host enrichment and
-- Smart Scan onboarding of newly discovered hosts.
INSERT INTO settings (key, value, type, description) VALUES
    ('discovery.auto_enrich_new_hosts',
     'true',
     'bool',
     'Run lightweight DNS and mDNS enrichment immediately when discovery finds new hosts'),
    ('discovery.auto_scan_new_hosts',
     'false',
     'bool',
     'Automatically queue Smart Scan onboarding for newly discovered hosts'),
    ('discovery.auto_scan_max_hosts',
     '25',
     'int',
     'Maximum newly discovered hosts queued for Smart Scan per discovery run (0 = default 25)')
ON CONFLICT (key) DO NOTHING;
