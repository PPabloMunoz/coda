package tasks

import (
	"context"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/utils"
)

// RelinkStats counts one relink-release task's outcome: files processed,
// rewritten, moved, skipped on occupied destinations, and failed.
type RelinkStats struct {
	Processed int
	Relinked  int
	Moved     int
	Skipped   int
	Failed    int
}

// relinkRelease rewrites tags, cover, and paths for every file linked to a
// release after a release switch. The DB link is already remapped
// synchronously in ReplaceRelease, so this only heals on-disk state.
// Best-effort: per-file failures only log, occupied destinations are
// skipped and retried by the next scan, and a missing release or no linked
// files is a clean no-op. onProgress (nil-safe) reports processed files as
// they complete so refresh runs can show live progress.
func (r *Runner) relinkRelease(ctx context.Context, releaseID string, onProgress func(processed int)) RelinkStats {
	var stats RelinkStats
	report := func() {
		if onProgress != nil {
			onProgress(stats.Processed)
		}
	}

	if err := utils.ValidateMBID(releaseID); err != nil {
		r.log.Warnf("relink release %q: invalid id", releaseID)
		return stats
	}

	files, err := r.st.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		r.log.Warnf("relink release %q list files: %v", releaseID, err)
		return stats
	}
	if len(files) == 0 {
		return stats
	}

	for _, f := range files {
		select {
		case <-ctx.Done():
			r.log.Warnf("relink release %q: stopped early (%d relinked, %d moved, %d skipped, %d failed)",
				releaseID, stats.Relinked, stats.Moved, stats.Skipped, stats.Failed)
			return stats
		default:
		}
		if f.TrackID == nil {
			stats.Processed++
			report()
			continue
		}
		linked, didMove, err := linkFile(ctx, r.st, r.coverDir, f.ID, *f.TrackID, true)
		stats.Processed++
		report()
		if err != nil {
			if apperrors.Is(err, apperrors.ErrAlreadyExists) {
				stats.Skipped++
				r.log.Warnf("relink release %q file=%d: destination occupied, skipped", releaseID, f.ID)
				continue
			}
			if apperrors.Is(err, apperrors.ErrNotFound) {
				continue
			}
			stats.Failed++
			r.log.Warnf("relink release %q file=%d: %v", releaseID, f.ID, err)
			continue
		}
		if !linked {
			continue
		}
		stats.Relinked++
		if didMove {
			stats.Moved++
		}
	}
	r.log.Infof("relink release %q done: %d relinked, %d moved, %d skipped, %d failed",
		releaseID, stats.Relinked, stats.Moved, stats.Skipped, stats.Failed)
	return stats
}
