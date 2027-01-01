-- Older scans did not record how nmap obtained a service name or whether
-- its protocol ran over TLS.
ALTER TABLE port_scans ADD COLUMN service_method text, ADD COLUMN service_tls boolean;

CREATE FUNCTION recognized_scan_service(state text, name text, product text, method text)
RETURNS boolean LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT state = 'open'
        AND regexp_replace(lower(btrim(coalesce(name, ''))), '^ssl/', '') NOT IN ('unknown', 'tcpwrapped')
        AND CASE WHEN method IS NULL THEN btrim(coalesce(product, '')) <> ''
            WHEN method = 'probed' THEN btrim(coalesce(name, product, '')) <> ''
            ELSE false END
$$;

CREATE INDEX port_scans_recognized_service ON port_scans (host_id, port, (coalesce(protocol, 'tcp')))
    WHERE recognized_scan_service(state, service_name, service_product, service_method);

-- Retention keeps the recognized scan separately from the latest port state.
-- The original observation and its origin move together.
CREATE TABLE retained_service_scans (
    host_id uuid NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    port integer NOT NULL,
    protocol text NOT NULL,
    id uuid NOT NULL,
    service_name text,
    service_product text,
    service_version text,
    service_tls boolean,
    banner text,
    origin evidence_origin NOT NULL,
    PRIMARY KEY (host_id, port, protocol)
);

-- The previous retention code kept just the latest port record. Keep any
-- recognition that survives in those records without inferring nmap's method.
INSERT INTO retained_service_scans (host_id, port, protocol, id,
    service_name, service_product, service_version, banner, origin)
SELECT host_id, port, protocol, id, service_name, service_product, service_version, banner, origin
FROM retained_port_states
WHERE (origin).observed_at IS NOT NULL AND recognized_scan_service(state, service_name, service_product, NULL);
