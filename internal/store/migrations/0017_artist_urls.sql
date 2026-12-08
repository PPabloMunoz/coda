-- 0017_artist_urls.sql — External links for artists.
-- MusicBrainz URL relationships (inc=url-rels: official homepage,
-- Wikipedia, Discogs, streaming, social, …) are stored per artist so the
-- artist page can link out without a live MusicBrainz request. Rows are
-- replaced on every artist metadata refresh via RefreshArtistMeta and
-- cascade away with the artist; artists added before this migration gain
-- links on the next discography refresh. Companion to 0016_release_urls.

-- +goose Up
CREATE TABLE artist_urls (
  artist_id TEXT NOT NULL REFERENCES artists (id) ON DELETE CASCADE,
  position INTEGER NOT NULL CHECK (position >= 0),
  type TEXT NOT NULL,
  url TEXT NOT NULL,
  PRIMARY KEY (artist_id, url)
);
CREATE INDEX IF NOT EXISTS idx_artist_urls_artist ON artist_urls (artist_id, position);

-- +goose Down
DROP INDEX IF EXISTS idx_artist_urls_artist;
DROP TABLE IF EXISTS artist_urls;
