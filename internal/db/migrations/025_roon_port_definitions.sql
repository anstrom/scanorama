INSERT INTO port_definitions (port, protocol, service, description, category, is_standard)
VALUES
    (9003, 'udp', 'roon-discovery', 'Roon Server discovery (SOOD)', NULL, false),
    (9330, 'tcp', 'roon-server', 'Roon Server', NULL, false)
ON CONFLICT (port, protocol) DO NOTHING;
