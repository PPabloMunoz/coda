-- 0013_release_group_active.sql — Allow deactivating release groups.
-- Deactivated groups stay in the library but are excluded from linked/total
-- track stats. The artist page renders them gray and dimmed under a Skipped
-- legend bucket instead of the red/orange/green completeness colors.

-- +goose Up
ALTER TABLE release_groups ADD COLUMN active INTEGER NOT NULL DEFAULT 1 CHECK (active IN (0, 1));

-- +goose Down
-- SQLite cannot drop a column with a CHECK via simple syntax on older
-- versions; recreate the table without the active column.
CREATE TABLE release_groups__down (
  id TEXT PRIMARY KEY CHECK (length(id) = 36),
  title TEXT NOT NULL,
  type TEXT NOT NULL DEFAULT 'other' CHECK (type IN ('album', 'ep', 'single', 'other')),
  artist_credit_id INTEGER REFERENCES artist_credits (id) ON DELETE SET NULL
);
INSERT INTO release_groups__down (id, title, type, artist_credit_id)
  SELECT id, title, type, artist_credit_id FROM release_groups;
DROP TABLE release_groups;
ALTER TABLE release_groups__down RENAME TO release_groups;
CREATE INDEX idx_release_groups_credit ON release_groups (artist_credit_id);
