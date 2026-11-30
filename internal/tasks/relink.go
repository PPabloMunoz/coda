package tasks

import (
	"context"
	"sync"
	"sync/atomic"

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
//
// Files link in parallel (up to the configured worker count) and the task
// returns only when every started file finished, so the queue never
// advances early. The per-file and per-destination locks keep concurrent
// links from overwriting each other; the single SQLite connection
// serializes the short DB queries while the slow filesystem copies and
// TagLib rewrites overlap. The cover resolves once for the whole release
// and is shared read-only by every worker — memory stays bounded by the
// worker count, not the file count. Workers never log; outcomes are folded
// in file order so logs and stats match a serial run.
func (r *Runner) relinkRelease(ctx context.Context, releaseID string, onProgress func(processed int)) RelinkStats {
	var stats RelinkStats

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

	// One cache read for the whole release; workers share the bytes.
	coverImg, _, coverErr := resolveCoverBytes(ctx, r.st, r.coverDir, releaseID)
	if coverErr != nil {
		for _, f := range files {
			stats.Processed++
			if f.TrackID != nil {
				stats.Failed++
			}
		}
		if onProgress != nil {
			onProgress(stats.Processed)
		}
		r.log.Warnf("relink release %q: %v", releaseID, coverErr)
		return stats
	}
	hint := &coverHint{releaseID: releaseID, img: coverImg}

	type outcome struct {
		done          bool
		linked, moved bool
		conflict      bool
		notFound      bool
		err           error
		id            int64
	}
	outs := make([]outcome, len(files))

	// Monotonic live progress: workers finish out of order, so only the
	// high-water mark reports. The callback runs outside the guard mutex;
	// the queue mutex it takes never calls back here.
	var done atomic.Int64
	var mu sync.Mutex
	reported := 0
	report := func() {
		n := int(done.Add(1))
		mu.Lock()
		should := n > reported
		if should {
			reported = n
		}
		mu.Unlock()
		if should && onProgress != nil {
			onProgress(n)
		}
	}

	idxs := make([]int, len(files))
	for i := range idxs {
		idxs[i] = i
	}
	parallelEach(ctx, idxs, r.autolinkWorkersOrDefault(), func(_ context.Context, i int) {
		f := files[i]
		o := outcome{id: f.ID}
		if f.TrackID == nil {
			o.done = true
			outs[i] = o
			report()
			return
		}
		linked, didMove, err := linkFileCover(ctx, r.st, r.coverDir, f.ID, *f.TrackID, true, hint)
		o.done = true
		switch {
		case err == nil:
			o.linked, o.moved = linked, didMove
		case apperrors.Is(err, apperrors.ErrAlreadyExists):
			o.conflict = true
		case apperrors.Is(err, apperrors.ErrNotFound):
			o.notFound = true
		default:
			o.err = err
		}
		outs[i] = o
		report()
	})

	for _, o := range outs {
		if !o.done {
			// Unstarted slot after a mid-task cancel; the next scan or
			// refresh retries the file.
			continue
		}
		stats.Processed++
		switch {
		case o.conflict:
			stats.Skipped++
			r.log.Warnf("relink release %q file=%d: destination occupied, skipped", releaseID, o.id)
		case o.notFound:
			continue
		case o.err != nil:
			stats.Failed++
			r.log.Warnf("relink release %q file=%d: %v", releaseID, o.id, o.err)
		default:
			if !o.linked {
				continue
			}
			stats.Relinked++
			if o.moved {
				stats.Moved++
			}
		}
	}
	// A canceled context stops further files; like the old serial loop the
	// partial outcome stands and the stop is logged.
	if ctx.Err() != nil {
		r.log.Warnf("relink release %q: stopped early (%d relinked, %d moved, %d skipped, %d failed)",
			releaseID, stats.Relinked, stats.Moved, stats.Skipped, stats.Failed)
		return stats
	}
	r.log.Infof("relink release %q done: %d relinked, %d moved, %d skipped, %d failed",
		releaseID, stats.Relinked, stats.Moved, stats.Skipped, stats.Failed)
	return stats
}
