package tasks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ppablomunoz/coda/internal/config"
	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/library"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
	"github.com/ppablomunoz/coda/internal/utils"
)

// AutoLinkStats tallies the scan auto-link pass. SkippedConflict counts files
// left untouched because their canonical destination was already occupied
// (filesystem or DB); the next scan retries them, so they are reported, not
// errors.
type AutoLinkStats struct {
	Checked         int
	Linked          int
	Moved           int
	SkippedConflict int
}

// LibraryTargetPath builds the on-disk destination for a linked track under
// root. The artist folder uses the canonical name of the first release-group
// artist only; tags still carry the full credits. Filesystem work stays in
// the caller; this is pure.
func LibraryTargetPath(root string, info *tags.LinkInfo, ext string) (string, error) {
	artist := info.FolderArtist
	if strings.TrimSpace(artist) == "" {
		artist = info.AlbumArtistDisplay
	}
	if strings.TrimSpace(artist) == "" {
		artist = info.ArtistDisplay
	}
	return library.Target{
		Root:       root,
		Artist:     artist,
		Album:      info.Album,
		Title:      info.Title,
		Disc:       info.DiscNumber,
		Track:      info.TrackNumber,
		TotalDiscs: info.DiscTotal,
		Ext:        ext,
	}.Path()
}

// embedCoverStore is the store surface cover embedding uses: read the
// cached-cover row and drop it when its file has vanished.
type embedCoverStore interface {
	GetCover(ctx context.Context, releaseID string) (*store.CoverParams, error)
	DeleteCover(ctx context.Context, releaseID string) error
}

var _ embedCoverStore = (*store.Store)(nil)

// EmbedCover stamps the cached release art into the audio file as its front
// cover. No cached art — or a user-removed cover — is a no-op (scan never
// blocks on the network); a present-but-unreadable cache surfaces as an
// error like any other link step.
func EmbedCover(ctx context.Context, st embedCoverStore, coverDir, filePath, releaseID string) error {
	img, ok, err := resolveCoverBytes(ctx, st, coverDir, releaseID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	return tags.WriteCover(ctx, filePath, img)
}

// resolveCoverBytes loads the cached cover bytes for releaseID. ok=false
// means "no cover to embed" (no row, user-removed tombstone, or a stale row
// whose file vanished and was just dropped) and is not an error. A
// present-but-unreadable cache surfaces as an error like any other link
// step. Split from EmbedCover so the link pipeline can write tags and cover
// in one atomic rewrite instead of two.
func resolveCoverBytes(ctx context.Context, st embedCoverStore, coverDir, releaseID string) (img []byte, ok bool, err error) {
	row, err := st.GetCover(ctx, releaseID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if row.Removed {
		return nil, false, nil
	}
	path, err := config.CoverPath(coverDir, releaseID, row.MIME)
	if err != nil {
		return nil, false, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover path: %w", err),
		)
	}
	img, err = os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Stale row; drop it so the next GET refetches, link goes on.
			// Only drop the row we checked: a concurrent upload, refresh,
			// or delete may have replaced it or recorded a tombstone.
			if cur, gerr := st.GetCover(ctx, releaseID); gerr == nil &&
				!cur.Removed && cur.MIME == row.MIME &&
				cur.SizeBytes == row.SizeBytes && cur.FetchedAt == row.FetchedAt {
				_ = st.DeleteCover(ctx, releaseID)
			}
			return nil, false, nil
		}
		return nil, false, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover file=%q read -> %w", releaseID, err),
		)
	}
	return img, true, nil
}

// trackIDFromTags returns the file's release-track MBID when it is a usable
// MusicBrainz UUID. Anything else means "not auto-linkable": the scan leaves
// the file alone for the manual link wizard.
func trackIDFromTags(snap *tags.Snapshot) (string, bool) {
	if snap == nil {
		return "", false
	}
	id := strings.TrimSpace(snap.MBReleaseTrackID)
	if utils.ValidateMBID(id) != nil {
		return "", false
	}
	return id, true
}

// autoLinkMoves links exactly-identifiable files and moves them to their
// library path: for every file whose stored tag MBID resolves to a known
// track but whose link differs, it rewrites tags + cover (same as manual
// link), renames into place, and records the link. Candidates come from a
// paged DB query on stored tag evidence, so a settled rescan reads no tags
// here (tag parses happen once in the sync). Best-effort by design:
// per-file failures only log, occupied destinations are skipped and
// reported via SkippedConflict, and the scan never fails because of this
// pass.
//
// The batch pages serially but files within a batch link in parallel (up
// to the configured worker count). The shared pipeline already serializes
// per file and per destination and moves with no-replace semantics, so
// concurrent files cannot overwrite each other; the single SQLite
// connection serializes the short DB queries while the slow filesystem
// copies and TagLib rewrites overlap. Stats and logs aggregate sequentially
// after each batch so output stays deterministic.
func (r *Runner) autoLinkMoves(ctx context.Context) AutoLinkStats {
	return r.autoLinkMovesFrom(ctx, false)
}

// autoLinkUnlinkedMoves retries linking for unlinked rows only. The targeted
// unlinked rescan uses it so a stale MBID stored on a linked row is never
// touched by that pass.
func (r *Runner) autoLinkUnlinkedMoves(ctx context.Context) AutoLinkStats {
	return r.autoLinkMovesFrom(ctx, true)
}

func (r *Runner) autoLinkMovesFrom(ctx context.Context, unlinkedOnly bool) AutoLinkStats {
	var stats AutoLinkStats
	workers := r.autolinkWorkersOrDefault()
	list := r.st.ListAutoLinkCandidates
	if unlinkedOnly {
		list = r.st.ListUnlinkedAutoLinkCandidates
	}

	const batch = 200
	var afterID int64
	for {
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		candidates, err := list(ctx, afterID, batch)
		if err != nil {
			r.log.Warnf("scan auto-link list candidates: %s", apperrors.LogDetail(err))
			return stats
		}
		if len(candidates) == 0 {
			break
		}
		// Advance the page cursor before linking: rows link out of the
		// candidate set as we go, but ordering by id keeps paging stable.
		afterID = candidates[len(candidates)-1].ID
		if workers <= 1 {
			r.linkBatchSerial(ctx, candidates, &stats)
		} else {
			r.linkBatchParallel(ctx, candidates, workers, &stats)
		}
		// A canceled context stops further pages; the current batch
		// already ran to completion so its stats stand.
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		if len(candidates) < batch {
			break
		}
	}

	return stats
}

// moveStalePaths heals already-linked files whose on-disk path no longer
// matches the sanitized canonical path (e.g. folders linked before
// diacritic folding, like "Sofía_Cámara/Canción/…"). The auto-link pass
// above only selects files whose link differs, so these rows are invisible
// to it; this pass pages every linked row and prefilters by path with
// library.NeedsNormalization — canonical rows skip the release load and
// tag rewrite entirely, only matches run the shared link pipeline (move +
// tags/cover rewrite + DB link, counted in Moved/SkippedConflict; the
// Linked counter is not merged into scan autolink totals because these
// files were already linked). Best-effort like auto-link: per-file
// failures only log and the scan never fails because of this pass.
func (r *Runner) moveStalePaths(ctx context.Context) AutoLinkStats {
	var stats AutoLinkStats
	workers := r.autolinkWorkersOrDefault()

	const batch = 200
	var afterID int64
	for {
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		rows, err := r.st.ListLinkedPathCandidates(ctx, afterID, batch)
		if err != nil {
			r.log.Warnf("scan stale-path list candidates: %s", apperrors.LogDetail(err))
			return stats
		}
		if len(rows) == 0 {
			break
		}
		// Advance the page cursor before linking: healed rows stay linked
		// under the same id, so ordering by id keeps paging stable.
		afterID = rows[len(rows)-1].ID
		candidates := make([]store.AutoLinkCandidate, 0, len(rows))
		for _, row := range rows {
			if library.NeedsNormalization(row.RootPath, row.Path) {
				candidates = append(candidates, store.AutoLinkCandidate{ID: row.ID, MbTrackID: row.TrackID})
			}
		}
		if len(candidates) > 0 {
			if workers <= 1 {
				r.linkBatchSerial(ctx, candidates, &stats)
			} else {
				r.linkBatchParallel(ctx, candidates, workers, &stats)
			}
		}
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		if len(rows) < batch {
			break
		}
	}

	return stats
}

// normalizeUnlinkedPaths renames unlinked files whose on-disk path needs
// normalization (accented or otherwise unsanitized directory/file names)
// in place: the relative structure is preserved, each segment is folded
// (see library.NormalizedPath), and the DB row path is updated to match.
// Files auto-link could not resolve (no usable MBID, track not imported)
// are invisible to both other passes, so without this they would keep
// non-normalized names forever. Linked files are never touched here —
// the heal pass above moves them to their canonical destination. Moves
// are no-replace (an occupied destination skips the file, source
// untouched) and emptied legacy folders are swept like link moves.
func (r *Runner) normalizeUnlinkedPaths(ctx context.Context) AutoLinkStats {
	var stats AutoLinkStats
	workers := r.autolinkWorkersOrDefault()

	const batch = 200
	var afterID int64
	for {
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		rows, err := r.st.ListUnlinkedPathCandidates(ctx, afterID, batch)
		if err != nil {
			r.log.Warnf("scan normalize list candidates: %s", apperrors.LogDetail(err))
			return stats
		}
		if len(rows) == 0 {
			break
		}
		afterID = rows[len(rows)-1].ID
		candidates := make([]store.UnlinkedPathCandidate, 0, len(rows))
		for _, row := range rows {
			if library.NeedsNormalization(row.RootPath, row.Path) {
				candidates = append(candidates, row)
			}
		}
		if len(candidates) > 0 {
			outs := make([]normalizeOutcome, len(candidates))
			idxs := make([]int, len(candidates))
			for i := range idxs {
				idxs[i] = i
			}
			parallelEach(ctx, idxs, workers, func(ctx context.Context, i int) {
				outs[i] = r.normalizeOnePath(ctx, candidates[i])
			})
			for _, o := range outs {
				if !o.done {
					continue
				}
				stats.Checked++
				switch {
				case o.conflict:
					stats.SkippedConflict++
					r.log.Warnf("scan normalize file=%d skipped: destination occupied", o.id)
				case o.err != nil:
					r.log.Warnf("scan normalize file=%d: %s", o.id, apperrors.LogDetail(o.err))
				case o.moved:
					stats.Moved++
					r.log.Infof("scan normalize file=%d moved=%t", o.id, true)
				}
			}
		}
		select {
		case <-ctx.Done():
			return stats
		default:
		}
		if len(rows) < batch {
			break
		}
	}

	return stats
}

// normalizeOutcome is one normalizeOnePath result folded into pass stats
// sequentially by the caller (workers never log or touch shared stats).
// done=false marks a slot that never started (mid-feed cancel).
type normalizeOutcome struct {
	done            bool
	id              int64
	moved, conflict bool
	err             error
}

// normalizeOnePath renames one unlinked file to its normalized in-place
// destination under the per-file and per-destination locks, then records
// the new path. The row is re-read under the file lock so a concurrent
// link/refresh that already moved or linked it wins and this becomes a
// no-op. A DB update failure after the move rolls the file back.
func (r *Runner) normalizeOnePath(ctx context.Context, c store.UnlinkedPathCandidate) (o normalizeOutcome) {
	o.done = true
	o.id = c.ID

	unlockFile, err := LockFileOp(ctx, c.ID)
	if err != nil {
		o.err = fmt.Errorf("normalize file=%d wait for file lock: %w", c.ID, err)
		return o
	}
	defer unlockFile()

	fresh, err := r.st.GetFile(ctx, c.ID, false)
	if err != nil {
		o.err = fmt.Errorf("normalize file=%d load: %w", c.ID, err)
		return o
	}
	if fresh.TrackID != nil {
		return o // linked meanwhile; the link/heal pipeline owns its path
	}
	root, err := r.st.GetRoot(ctx, fresh.RootID)
	if err != nil {
		o.err = fmt.Errorf("normalize file=%d load root: %w", c.ID, err)
		return o
	}
	dst, changed := library.NormalizedPath(root.Path, fresh.Path)
	if !changed {
		return o
	}

	unlockDst, err := dstOpLocks.Lock(ctx, filepath.Clean(dst))
	if err != nil {
		o.err = fmt.Errorf("normalize file=%d wait for destination lock: %w", c.ID, err)
		return o
	}
	defer unlockDst()

	if err := moveFileNoReplace(ctx, "normalize", c.ID, "", fresh.Path, dst); err != nil {
		if apperrors.Is(err, apperrors.ErrAlreadyExists) {
			o.conflict = true
		} else {
			o.err = err
		}
		return o
	}
	fi, err := os.Stat(dst)
	if err != nil {
		if rbErr := moveFileNoReplace(ctx, "normalize-rollback", c.ID, "", dst, fresh.Path); rbErr != nil {
			o.err = apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("normalize file=%d stat: %w; rollback %q -> %q: %w", c.ID, err, dst, fresh.Path, rbErr),
			)
			return o
		}
		o.err = fmt.Errorf("normalize file=%d stat: %w", c.ID, err)
		return o
	}
	if err := r.st.UpdateFilePath(ctx, c.ID, dst, fi.Size(), fi.ModTime().UnixNano()); err != nil {
		if rbErr := moveFileNoReplace(ctx, "normalize-rollback", c.ID, "", dst, fresh.Path); rbErr != nil {
			o.err = apperrors.Wrap(
				apperrors.ErrInternal,
				fmt.Errorf("normalize file=%d save: %w; rollback %q -> %q: %w", c.ID, err, dst, fresh.Path, rbErr),
			)
			return o
		}
		if apperrors.Is(err, apperrors.ErrAlreadyExists) {
			o.conflict = true
		} else {
			o.err = err
		}
		return o
	}
	if err := removeEmptyParentsUpTo(root.Path, fresh.Path); err != nil {
		moveLog.Warnf("normalize file=%d remove empty parents of %q: %v", c.ID, fresh.Path, err)
	}
	o.moved = true
	return o
}

// linkBatchSerial links one page of candidates one file at a time.
func (r *Runner) linkBatchSerial(ctx context.Context, candidates []store.AutoLinkCandidate, stats *AutoLinkStats) {
	for _, c := range candidates {
		select {
		case <-ctx.Done():
			return
		default:
		}
		r.linkOne(ctx, c, stats)
	}
}

// linkBatchParallel links one page of candidates with up to workers
// goroutines. Workers never log or touch stats; outcomes are collected in
// candidate order and applied sequentially so logs and counters match a
// serial run.
func (r *Runner) linkBatchParallel(ctx context.Context, candidates []store.AutoLinkCandidate, workers int, stats *AutoLinkStats) {
	if workers < 1 {
		workers = 1
	}
	if len(candidates) < workers {
		workers = len(candidates)
	}
	type outcome struct {
		linked, moved bool
		conflict      bool
		notFound      bool
		err           error
		id            int64
		trackID       string
	}
	outs := make([]outcome, len(candidates))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				c := candidates[idx]
				linked, moved, err := LinkFile(ctx, r.st, r.coverDir, c.ID, c.MbTrackID)
				o := outcome{id: c.ID, trackID: c.MbTrackID, linked: linked, moved: moved}
				switch {
				case err == nil:
				case apperrors.Is(err, apperrors.ErrAlreadyExists):
					o.conflict = true
				case apperrors.Is(err, apperrors.ErrNotFound):
					o.notFound = true
				default:
					o.err = err
				}
				outs[idx] = o
			}
		}()
	}
feed:
	for i := range candidates {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	for _, o := range outs {
		// Unstarted slots after a mid-batch cancel stay zero-valued
		// (id 0); the file was never checked, so skip it silently —
		// the next scan retries it.
		if o.id == 0 {
			continue
		}
		stats.Checked++
		switch {
		case o.conflict:
			stats.SkippedConflict++
			r.log.Warnf("scan auto-link file=%d track=%q skipped: destination occupied", o.id, o.trackID)
		case o.notFound:
			continue
		case o.err != nil:
			r.log.Warnf("scan auto-link file=%d track=%q: %s", o.id, o.trackID, apperrors.LogDetail(o.err))
		default:
			if !o.linked {
				continue
			}
			stats.Linked++
			if o.moved {
				stats.Moved++
			}
			r.log.Infof("scan auto-link file=%d track=%q moved=%t", o.id, o.trackID, o.moved)
		}
	}
}

// linkOne runs the shared pipeline for one candidate and folds the result
// into stats with the same logging as the parallel path.
func (r *Runner) linkOne(ctx context.Context, c store.AutoLinkCandidate, stats *AutoLinkStats) {
	stats.Checked++

	// The shared pipeline serializes per file and per destination,
	// moves with no-replace semantics before writing tags, and maps an
	// occupied destination to ErrAlreadyExists.
	linked, moved, err := LinkFile(ctx, r.st, r.coverDir, c.ID, c.MbTrackID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrAlreadyExists) {
			stats.SkippedConflict++
			r.log.Warnf("scan auto-link file=%d track=%q skipped: destination occupied", c.ID, c.MbTrackID)
			return
		}
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return
		}
		r.log.Warnf("scan auto-link file=%d track=%q: %s", c.ID, c.MbTrackID, apperrors.LogDetail(err))
		return
	}
	if !linked {
		return
	}

	stats.Linked++
	if moved {
		stats.Moved++
	}
	r.log.Infof("scan auto-link file=%d track=%q moved=%t", c.ID, c.MbTrackID, moved)
}
