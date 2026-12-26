-- Migration 084: store host tags in lowercase
--
-- The web UI lowercased every tag it added while the API stored tags as sent,
-- so "Web" and "web" were two tags and could both sit on one host (#1954).
--
-- needs-go-step: the tags themselves are rewritten by normalizeStoredHostTags,
-- which the migrator runs in the transaction of this file. SQL must not fold or
-- trim tags: lower() follows the database's locale and disagrees with the
-- server on some letters, which would merge tags that the server keeps apart.
--
-- The original spelling is lost: this cannot be undone.
--
-- A version older than this one stores tags as sent again. After going back to
-- such a version and upgrading once more, delete this migration's row from
-- schema_migrations before the start: the tags are then normalized again.

-- First, so that nothing is read before the lock is held. EXCLUSIVE also keeps
-- out SELECT ... FOR UPDATE: a host edit locks its row before it writes, and
-- with a weaker lock taken in between, the edit and the step would each wait
-- for the other. Plain reads go on.
LOCK TABLE hosts IN EXCLUSIVE MODE;

COMMENT ON COLUMN hosts.tags IS
    'User-defined labels as db.NormalizeHostTags returns them: lowercase, trimmed, without duplicates';
