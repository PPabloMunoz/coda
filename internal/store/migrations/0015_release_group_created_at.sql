-- 0015_release_group_created_at.sql — Track when release groups were added.
-- The Release groups page sorts by most recently added first, so it needs a
-- stable insertion timestamp. Re-imports must not bump it (see
-- SaveFullRelease, which only writes it on insert). Existing rows are
-- backfilled with the migration time: there is no earlier added date, and
-- the UI only uses the value for ordering, never displays it as history.

-- +goose Up
ALTER TABLE release_groups ADD COLUMN created_at TEXT NOT NULL DEFAULT '';
UPDATE release_groups SET created_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE created_at = '';
CREATE INDEX IF NOT EXISTS idx_release_groups_created ON release_groups (created_at);

-- +goose Down
DROP INDEX IF EXISTS idx_release_groups_created;
ALTER TABLE release_groups DROP COLUMN created_at;
