-- Older certificates did not record these subject attributes.
ALTER TABLE certificates ADD COLUMN subject_organizations text[], ADD COLUMN subject_units text[];

-- Keep probe details with the reply and its origin, including after scan retention.
ALTER TABLE port_scans ADD COLUMN service_os text, ADD COLUMN service_cpes text[];
ALTER TABLE retained_service_scans ADD COLUMN service_os text, ADD COLUMN service_cpes text[];

CREATE INDEX port_scans_service_details ON port_scans (host_id)
    WHERE service_os IS NOT NULL OR service_cpes IS NOT NULL;

CREATE INDEX retained_service_details ON retained_service_scans (host_id)
    WHERE service_os IS NOT NULL OR service_cpes IS NOT NULL;
