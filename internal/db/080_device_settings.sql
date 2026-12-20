-- Device settings belong to a stable device UUID. An address can have its
-- own labels, exclusions and overrides, even when it is the only address
-- linked to a device. Never promote host values during this upgrade.

-- Keep the manual tag rules used for hosts. A flat, one-based array can be
-- read with pq.StringArray. The timing-derived slow-scan tag is address-only.
CREATE OR REPLACE FUNCTION valid_device_tags(tags TEXT[]) RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT cardinality(tags) = 0 OR (
        array_ndims(tags) = 1 AND array_lower(tags, 1) = 1 AND cardinality(tags) <= 100
        AND cardinality(tags) = (
            SELECT count(DISTINCT tag) FROM unnest(tags) AS t(tag)
            WHERE octet_length(tag) BETWEEN 1 AND 50
              AND tag !~ '^[[:space:]]|[[:space:]]$'
              AND lower(tag) <> 'slow-scan'
        )
    )
$$;

-- NULL means no manual choice. 'unknown' is an explicit device type.
-- Keep the type and family lists aligned with devicetype.All and osfamily.Families.
ALTER TABLE devices
    ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}' CHECK (valid_device_tags(tags)),
    ADD COLUMN IF NOT EXISTS manual_device_type TEXT CHECK (manual_device_type IN (
        'router', 'switch', 'access_point', 'firewall',
        'server', 'workstation', 'laptop', 'hypervisor', 'nas',
        'printer', 'camera', 'phone', 'tablet', 'tv_media',
        'appliance', 'climate', 'energy',
        'iot', 'smart_home', 'game_console', 'voip', 'unknown'
    )),
    ADD COLUMN IF NOT EXISTS manual_device_type_reason VARCHAR(500)
        CHECK (manual_device_type_reason IS NULL OR manual_device_type IS NOT NULL),
    ADD COLUMN IF NOT EXISTS manual_os_family TEXT CHECK (manual_os_family IN (
        'Linux', 'Windows', 'macOS', 'iOS', 'Android', 'BSD', 'Embedded', 'Other'
    )),
    ADD COLUMN IF NOT EXISTS manual_os_name VARCHAR(100)
        CHECK (manual_os_name IS NULL OR manual_os_family IS NOT NULL),
    ADD COLUMN IF NOT EXISTS manual_os_version VARCHAR(100)
        CHECK (manual_os_version IS NULL OR manual_os_family IS NOT NULL),
    ADD COLUMN IF NOT EXISTS manual_os_reason VARCHAR(500)
        CHECK (manual_os_reason IS NULL OR manual_os_family IS NOT NULL);

COMMENT ON COLUMN devices.tags IS 'Operator labels for this device, independent of every address tag list.';
COMMENT ON COLUMN devices.manual_device_type IS 'Operator choice for the device. NULL leaves the type unset.';
COMMENT ON COLUMN devices.manual_os_family IS 'Operator choice for the device. Host OS observations remain independent.';
