-- 0012_artist_cover_itunes.sql — Allow iTunes as an artist photo source.
-- artist_covers.source CHECK previously allowed only
-- ('deezer', 'wikimedia', 'upload'); the fetcher now tries Deezer, then
-- iTunes (album art as a display-only stand-in), then Wikimedia, so 'itunes'
-- must be a legal source. SQLite cannot alter a CHECK in place: rebuild the
-- table, copy rows, drop the old table, rename. New rows reference existing
-- artists, so the copy satisfies the FK throughout with no PRAGMA toggling.

-- +goose Up
CREATE TABLE artist_covers_new (
  artist_id TEXT PRIMARY KEY CHECK (length(artist_id) = 36) REFERENCES artists (id) ON DELETE CASCADE,
  source TEXT NOT NULL CHECK (source IN ('deezer', 'itunes', 'wikimedia', 'upload')),
  source_url TEXT,
  mime TEXT NOT NULL CHECK (mime IN ('image/jpeg', 'image/png', 'image/webp')),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  removed INTEGER NOT NULL DEFAULT 0
);
INSERT INTO artist_covers_new (artist_id, source, source_url, mime, size_bytes, fetched_at, removed)
  SELECT artist_id, source, source_url, mime, size_bytes, fetched_at, removed FROM artist_covers;
DROP TABLE artist_covers;
ALTER TABLE artist_covers_new RENAME TO artist_covers;

-- +goose Down
UPDATE artist_covers SET source = 'upload' WHERE source = 'itunes';
CREATE TABLE artist_covers_old (
  artist_id TEXT PRIMARY KEY CHECK (length(artist_id) = 36) REFERENCES artists (id) ON DELETE CASCADE,
  source TEXT NOT NULL CHECK (source IN ('deezer', 'wikimedia', 'upload')),
  source_url TEXT,
  mime TEXT NOT NULL CHECK (mime IN ('image/jpeg', 'image/png', 'image/webp')),
  size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
  fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  removed INTEGER NOT NULL DEFAULT 0
);
INSERT INTO artist_covers_old (artist_id, source, source_url, mime, size_bytes, fetched_at, removed)
  SELECT artist_id, source, source_url, mime, size_bytes, fetched_at, removed FROM artist_covers;
DROP TABLE artist_covers;
ALTER TABLE artist_covers_old RENAME TO artist_covers;
