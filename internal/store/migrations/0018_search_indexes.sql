-- 0018_search_indexes.sql — Expression indexes for diacritic-insensitive search.
--
-- List filters/sorts match on unaccent(<column>) (store/search.go registers
-- unaccent as a deterministic SQLite function at package init, before any
-- DB open, so indexes can maintain the folded values at write time).
-- Without these indexes every list request scans the whole table invoking
-- the Go fold per row and sorts in memory; with them, ORDER BY walks the
-- index in folded order and LIKE predicates evaluate against stored folded
-- text. Index expressions must match the query expressions exactly
-- (unaccent(<column>)). Deliberately absent: tracks/releases title — the
-- suggest contains-tiers table-scan regardless (planner prefers the table
-- when many columns are needed) and the indexes would only tax imports.

-- +goose Up
-- root_id rides along so the active-root filter is answerable from the
-- index itself and ordered walks can stop at LIMIT without a temp sort.
CREATE INDEX idx_local_files_path_norm ON local_files (unaccent(path), root_id);
CREATE INDEX idx_local_files_format_norm ON local_files (unaccent(format_hint));
CREATE INDEX idx_artists_name_norm ON artists (unaccent(name));
CREATE INDEX idx_artists_sort_name_norm ON artists (unaccent(sort_name));
CREATE INDEX idx_artists_disambiguation_norm ON artists (unaccent(disambiguation));
CREATE INDEX idx_release_groups_title_norm ON release_groups (unaccent(title));
CREATE INDEX idx_artist_credit_items_credited_name_norm ON artist_credit_items (unaccent(credited_name));

-- +goose Down
DROP INDEX IF EXISTS idx_artist_credit_items_credited_name_norm;
DROP INDEX IF EXISTS idx_release_groups_title_norm;
DROP INDEX IF EXISTS idx_artists_disambiguation_norm;
DROP INDEX IF EXISTS idx_artists_sort_name_norm;
DROP INDEX IF EXISTS idx_artists_name_norm;
DROP INDEX IF EXISTS idx_local_files_format_norm;
DROP INDEX IF EXISTS idx_local_files_path_norm;
