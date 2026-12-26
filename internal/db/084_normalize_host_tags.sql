-- Migration 084: store host tags in lowercase
--
-- The web UI lowercased every tag it added while the API stored tags as sent,
-- so "Web" and "web" were two tags and could both sit on one host (#1954).
--
-- The tags themselves are rewritten in Go, by normalizeStoredHostTags, which
-- the migrator runs in the transaction of this file. SQL must not fold or trim
-- tags: lower() follows the database's locale and disagrees with the server on
-- some letters, which would merge tags that the server keeps apart.
--
-- The original spelling is lost: this cannot be undone.
--
-- A version older than this one stores tags as sent again. After going back to
-- such a version and upgrading once more, delete this migration's row from
-- schema_migrations before the start: the tags are then normalized again.

COMMENT ON COLUMN hosts.tags IS
    'User-defined labels as db.NormalizeHostTags returns them: lowercase, trimmed, without duplicates';
