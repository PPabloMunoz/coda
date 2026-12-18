-- 0019_audio_quality.sql — Persisted audio quality per local file.
-- local_files gains the encoding-level properties TagLib reports
-- (average bitrate in kbit/s, sample rate, channels, bit depth,
-- duration) so the file popup can show quality without re-reading the
-- file. Zero means unknown/not yet read: existing rows backfill on the
-- next scan, which re-reads files whose quality is still all-zero even
-- when their tags are already settled.

-- +goose Up
ALTER TABLE local_files ADD COLUMN bitrate_kbps INTEGER NOT NULL DEFAULT 0;
ALTER TABLE local_files ADD COLUMN sample_rate INTEGER NOT NULL DEFAULT 0;
ALTER TABLE local_files ADD COLUMN channels INTEGER NOT NULL DEFAULT 0;
ALTER TABLE local_files ADD COLUMN bit_depth INTEGER NOT NULL DEFAULT 0;
ALTER TABLE local_files ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE local_files DROP COLUMN duration_ms;
ALTER TABLE local_files DROP COLUMN bit_depth;
ALTER TABLE local_files DROP COLUMN channels;
ALTER TABLE local_files DROP COLUMN sample_rate;
ALTER TABLE local_files DROP COLUMN bitrate_kbps;
