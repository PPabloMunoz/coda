-- 0016_release_urls.sql — External links for releases.
-- MusicBrainz URL relationships (inc=url-rels: Discogs, AllMusic,
-- Wikipedia, Bandcamp, official homepage, streaming, …) are stored per
-- release so the release page can link out without a live MusicBrainz
-- request. Rows are replaced on every import/switch via SaveFullRelease
-- (position preserves MusicBrainz order) and cascade away with the
-- release; releases imported before this migration gain links on the next
-- discography refresh or release switch.

-- +goose Up
CREATE TABLE release_urls (
  release_id TEXT NOT NULL REFERENCES releases (id) ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (position >= 0),
  type TEXT NOT NULL,
  url TEXT NOT NULL,
  PRIMARY KEY (release_id, url)
);
CREATE INDEX IF NOT EXISTS idx_release_urls_release ON release_urls (release_id, position);

-- +goose Down
DROP INDEX IF EXISTS idx_release_urls_release;
DROP TABLE IF EXISTS release_urls;
