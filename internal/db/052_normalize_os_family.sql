-- Migration 052: normalize hosts.os_family
--
-- os_family used to hold nmap's raw osfamily attribute, which for appliances
-- is a product line ("2-Series", "Xbox 360", "VM Server") rather than an
-- operating system, and spelled "embedded" in lower case next to "Linux".
-- Scans now store one of Linux, Windows, macOS, iOS, Android, BSD, Embedded
-- or Other (see internal/osfamily) and keep nmap's class in os_details.
-- This migration applies the same mapping to existing rows; keep the alias
-- lists here and in internal/osfamily in step.
--
-- The raw family is copied into os_details first, when os_details is empty,
-- so the product line is not lost. Stored rows have no nmap vendor or
-- device class, so the fallback differs slightly from the scanner's: a
-- family that is neither a known name nor a known general-purpose OS
-- (Solaris, AIX, HP-UX, ...: Other) becomes Linux or Windows when the OS
-- name says so and Embedded otherwise, because the product lines nmap
-- reports ("2-Series", "Xbox 360") are appliances. The next scan with OS
-- detection rewrites each row with full information.

UPDATE hosts
SET    os_details = jsonb_build_object('family', os_family)
WHERE  os_details IS NULL
  AND  os_family IS NOT NULL AND os_family <> ''
  AND  os_family NOT IN ('Linux', 'Windows', 'macOS', 'iOS', 'Android', 'BSD', 'Embedded', 'Other');

UPDATE hosts
SET    os_family = CASE
         WHEN lower(os_family) = 'linux'                         THEN 'Linux'
         WHEN lower(os_family) = 'windows'                       THEN 'Windows'
         WHEN lower(os_family) IN ('mac os x', 'macos', 'os x')  THEN 'macOS'
         WHEN lower(os_family) IN ('ios', 'ipados')
              AND COALESCE(os_name, '') ILIKE '%cisco%'          THEN 'Embedded'
         WHEN lower(os_family) IN ('ios', 'ipados')              THEN 'iOS'
         WHEN lower(os_family) = 'android'                       THEN 'Android'
         WHEN lower(os_family) IN ('bsd', 'freebsd', 'openbsd', 'netbsd', 'dragonfly bsd')
                                                                 THEN 'BSD'
         WHEN lower(os_family) = 'embedded'                      THEN 'Embedded'
         WHEN lower(os_family) IN ('other', 'solaris', 'sunos', 'aix', 'hp-ux', 'openvms',
                                   'irix', 'chrome os', 'haiku')  THEN 'Other'
         WHEN COALESCE(os_name, '') ILIKE '%linux%'              THEN 'Linux'
         WHEN COALESCE(os_name, '') ILIKE '%windows%'            THEN 'Windows'
         ELSE 'Embedded'
       END
WHERE  os_family IS NOT NULL AND os_family <> ''
  AND  os_family NOT IN ('Linux', 'Windows', 'macOS', 'iOS', 'Android', 'BSD', 'Embedded', 'Other');

-- Empty strings mean "no OS"; store them as NULL like every other host
-- without OS data.
UPDATE hosts SET os_family = NULL WHERE os_family = '';

COMMENT ON COLUMN hosts.os_family IS
    'Normalized OS family: Linux, Windows, macOS, iOS, Android, BSD, Embedded or Other. '
    'nmap''s raw class (vendor, family, generation, device_class) is kept in os_details.';
