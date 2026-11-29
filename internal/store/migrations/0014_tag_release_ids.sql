-- 0014_tag_release_ids.sql — Store release-group/release tag evidence.
-- The Unlinked page needs to know which files carry both
-- MUSICBRAINZ_RELEASEGROUPID and MUSICBRAINZ_ALBUMID so it can offer a
-- tag-driven release switch without re-reading every file on page load.
-- The IDs are raw tag evidence like mb_track_id: the tagged release need not
-- be stored or match the group's saved release. Linked rows are backfilled
-- from the current link (Coda wrote those tags), and unlinked rows get
-- tags_read_at cleared so the next scan or targeted unlinked rescan reads
-- their tags once and fills the new columns.

-- +goose Up
ALTER TABLE local_files ADD COLUMN mb_release_group_id TEXT CHECK (mb_release_group_id IS NULL OR length(mb_release_group_id) = 36);
ALTER TABLE local_files ADD COLUMN mb_release_id TEXT CHECK (mb_release_id IS NULL OR length(mb_release_id) = 36);

UPDATE local_files
SET mb_release_group_id = (
      SELECT r.release_group_id
      FROM tracks t
      JOIN releases r ON r.id = t.release_id
      WHERE t.id = local_files.track_id
    ),
    mb_release_id = (
      SELECT t.release_id
      FROM tracks t
      WHERE t.id = local_files.track_id
    )
WHERE track_id IS NOT NULL;

UPDATE local_files SET tags_read_at = NULL WHERE track_id IS NULL;

-- +goose Down
ALTER TABLE local_files DROP COLUMN mb_release_id;
ALTER TABLE local_files DROP COLUMN mb_release_group_id;
