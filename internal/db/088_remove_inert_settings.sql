-- Remove settings seeded by 009 that no runtime code reads.
DELETE FROM settings WHERE key IN (
    'scan.default_timing',
    'scan.max_concurrent',
    'discovery.ping_timeout_ms',
    'discovery.methods',
    'notifications.scan_complete',
    'notifications.host_down',
    'notifications.new_host'
);
