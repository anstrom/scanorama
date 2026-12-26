-- Migration 083: forget the hostname source ptr recorded so far
--
-- Migration 027 marked every hostname as ptr, also those a user had typed, and
-- nothing corrected the source when a hostname was edited or replaced later.
-- DNS enrichment now removes a hostname with the source ptr together with its
-- PTR record (#1915), so the label must be true.
--
-- NULL means the origin is not known, and enrichment leaves such a hostname
-- alone. The hostnames themselves do not change.

UPDATE hosts
SET    hostname_source = NULL
WHERE  hostname_source = 'ptr';

COMMENT ON COLUMN hosts.hostname_source IS
    'Where hosts.hostname came from: one of manual|ptr|mdns|snmp|cert. '
    'NULL means not known, as for each PTR name stored before migration 083';
