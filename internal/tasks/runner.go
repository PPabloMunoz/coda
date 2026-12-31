package tasks

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/ppablomunoz/coda/internal/config"
	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/library"
	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/utils"
)

// musicBrainz is the subset of the MusicBrainz client the runner calls.
type musicBrainz interface {
	GetArtistByID(ctx context.Context, id string) (*musicbrainz.Artist, error)
	BrowseReleasesByArtist(ctx context.Context, id string, fn func([]musicbrainz.Release) error) error
	GetReleaseByID(ctx context.Context, releaseGroupID, releaseID string) (*musicbrainz.Release, error)
}

var _ musicBrainz = (*musicbrainz.Client)(nil)

type Runner struct {
	queue    *Queue
	st       *store.Store
	mb       musicBrainz  // same instance as server, don't make two (rate limiter is per-client)
	art      coverFetcher // nil disables cover prefetch
	coverDir string
	// mu guards scanTimeout/autolinkWorkers: read on the queue goroutine,
	// written at startup and by the settings endpoint.
	mu sync.RWMutex
	// scanTimeout bounds the whole scan (walk + sync + auto-link + prune).
	scanTimeout time.Duration
	// autolinkWorkers bounds parallel file rewrites in the auto-link pass,
	// the tag refresh (relink) tasks, and the cover embed/clear tasks.
	// Zero means the default; it is defaulted on load and clamped 1-8.
	autolinkWorkers int
	// baseCtx is the queue-run context from Start, used only to tell
	// shutdown interruptions apart from live failures.
	baseCtx context.Context
	log     utils.Logger
}

// relinkTimeout bounds one release tag-rewrite task. A release that exceeds
// it fails its refresh runs instead of leaving them queued/running forever.
const relinkTimeout = 10 * time.Minute

// NewRunner returns a Runner dispatching queued scan/import/prune work.
func NewRunner(st *store.Store, mb musicBrainz, l utils.Logger, q *Queue,
	art coverFetcher, coverDir string,
) *Runner {
	l = utils.OrNoop(l)
	return &Runner{
		queue:           q,
		st:              st,
		mb:              mb,
		art:             art,
		coverDir:        coverDir,
		scanTimeout:     config.DefaultScanTimeout,
		autolinkWorkers: config.DefaultAutolinkWorkers,
		log:             l,
	}
}

// SetScanTimeout overrides the scan bound; non-positive values keep the default.
func (r *Runner) SetScanTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scanTimeout = d
}

// SetAutolinkWorkers overrides the auto-link parallelism; out-of-range
// values clamp to 1-config.MaxAutolinkWorkers, non-positive keeps the default.
func (r *Runner) SetAutolinkWorkers(n int) {
	if n <= 0 {
		return
	}
	if n < 1 {
		n = 1
	}
	if n > config.MaxAutolinkWorkers {
		n = config.MaxAutolinkWorkers
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.autolinkWorkers = n
}

// autolinkWorkersOrDefault returns the configured auto-link parallelism or
// the default, clamped to the supported range.
func (r *Runner) autolinkWorkersOrDefault() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.autolinkWorkers <= 0 {
		return config.DefaultAutolinkWorkers
	}
	if r.autolinkWorkers > config.MaxAutolinkWorkers {
		return config.MaxAutolinkWorkers
	}
	return r.autolinkWorkers
}

// scanTimeoutOrDefault returns the configured scan bound or the default.
func (r *Runner) scanTimeoutOrDefault() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.scanTimeout > 0 {
		return r.scanTimeout
	}
	return config.DefaultScanTimeout
}

// Start runs queued tasks serially until ctx is canceled.
func (r *Runner) Start(ctx context.Context) {
	r.baseCtx = ctx
	r.queue.run(ctx, r.exec)
}

// shuttingDown reports whether the runner is stopping. Failures observed
// during shutdown are interruptions to resume on restart, not import
// failures to record.
func (r *Runner) shuttingDown() bool {
	return r.baseCtx != nil && r.baseCtx.Err() != nil
}

// exec dispatches a task with per-kind timeouts (configurable scan, 30m import).
func (r *Runner) exec(ctx context.Context, t Task) {
	switch t.Key {
	case TaskScanRoots:
		sctx, cancel := context.WithTimeout(ctx, r.scanTimeoutOrDefault())
		defer cancel()
		r.scanRoots(sctx, t.ForcePrune)
	case TaskRescanUnlinked:
		sctx, cancel := context.WithTimeout(ctx, r.scanTimeoutOrDefault())
		defer cancel()
		r.rescanUnlinked(sctx)
	case TaskImportDiscography:
		sctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		defer cancel()
		r.importArtist(sctx, t)
	case TaskPruneArtists:
		r.pruneArtists(ctx)
	case TaskDeleteInactiveArtists:
		r.deleteInactiveArtists(ctx)
	case TaskRefreshDiscographies:
		r.refreshDiscographies(ctx)
	case TaskEmbedReleaseCover:
		sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		r.embedReleaseCover(sctx, t.ID)
	case TaskClearReleaseCover:
		sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		r.clearReleaseCover(sctx, t.ID)
	case TaskRelinkRelease:
		sctx, cancel := context.WithTimeout(ctx, relinkTimeout)
		defer cancel()
		r.queue.StartRelinkRelease(t.ID)
		stats := r.relinkRelease(sctx, t.ID, func(processed int) {
			r.queue.RelinkProgress(t.ID, processed)
		})
		r.finishRelink(ctx, sctx, t.ID, stats)
	case TaskPrefetchCover:
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		r.prefetchCover(sctx, t.ID)
	case TaskPrefetchArtistCover:
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		r.prefetchArtistCoverTask(sctx, t.ID)
	default:
		r.log.Warnf("task unknown key %q, skipping", t.Key)
	}
}

// finishRelink closes the observable refresh runs for a relink task:
// success finishes them, a live timeout fails them with a timeout error,
// and a shutdown interrupt leaves them running (the process is exiting and
// the memory-only status goes with it; the durable task row is recovered on
// restart).
func (r *Runner) finishRelink(ctx, sctx context.Context, releaseID string, stats RelinkStats) {
	if sctx.Err() == nil && !r.shuttingDown() {
		r.queue.FinishRelinkRelease(releaseID, stats)
		return
	}
	if r.shuttingDown() || ctx.Err() != nil {
		r.log.Warnf("relink release %q interrupted by shutdown, refresh status stays running", releaseID)
		return
	}
	err := sctx.Err()
	if err == nil {
		err = context.DeadlineExceeded
	}
	timeoutErr := fmt.Errorf("relink release %q timed out after %s: %w", releaseID, relinkTimeout, err)
	r.queue.FailRelinkRelease(releaseID, stats, timeoutErr)
	r.log.Errorf("relink release %q failed: %v", releaseID, timeoutErr)
}

// scanRoots walks configured roots, syncs DB rows by path in streamed
// chunks, auto-links exact-MBID files (tag rewrite + move), heals linked
// files sitting at a non-canonical path, normalizes unlinked paths in
// place, prunes missing
// files, and sweeps orphan credits/collaborators. Roots whose walk is
// incomplete never prune; roots whose complete walk yields zero files keep
// their rows unless forcePrune is set. The walk streams into the sync in
// bounded chunks so large libraries never materialize; each chunk is one
// short write tx. Tag evidence (mb_track_id + tags_read_at) makes settled
// rescans skip tag parses, and the auto-link pass pages DB candidates
// instead of re-reading every file.
func (r *Runner) scanRoots(ctx context.Context, forcePrune bool) {
	r.log.Info("scanning root folders...")

	start := time.Now()
	scanStart := time.Now().UTC().Format(time.RFC3339)
	r.queue.markScanRunning()

	roots := r.st.RootPaths()
	if len(roots) == 0 {
		auto := r.autoLinkMoves(ctx)
		heal := r.moveStalePaths(ctx)
		norm := r.normalizeUnlinkedPaths(ctx)
		r.cleanupCredits(ctx)
		r.pruneArtists(ctx)
		r.pruneOrphanCovers(ctx)
		moved := auto.Moved + heal.Moved + norm.Moved
		skipped := auto.SkippedConflict + heal.SkippedConflict + norm.SkippedConflict
		r.queue.markScanDone(ScanResult{
			AutoLinked:      auto.Linked,
			Moved:           moved,
			SkippedConflict: skipped,
		}, time.Since(start))
		r.log.Infof("scan done: found=0 upserted=0 pruned=0 failed=0 kept_roots=0 autolinked=%d moved=%d skipped=%d stale_checked=%d normalize_checked=%d in %s",
			auto.Linked, moved, skipped, heal.Checked, norm.Checked, time.Since(start))
		return
	}

	r.cleanupStaleTemps(ctx)
	rootIDs, existingCounts, err := r.st.LoadSyncState(ctx)
	if err != nil {
		if ctx.Err() != nil || r.shuttingDown() {
			r.log.Warnf("scan interrupted by shutdown, will resume on restart: %v", err)
			return
		}
		r.queue.markScanFailed(err, time.Since(start))
		r.log.Errorf("scan failed in %s: %v", time.Since(start), err)
		return
	}

	foundCounts := make(map[string]int, len(rootIDs))
	var found, upserted, tagReads, unchanged int
	var tagReadMs int64
	var failed []string
	incomplete := []string{}

	walkStart := time.Now()
	chunk := make([]store.ScannedFile, 0, store.SyncChunkSize)
	flush := func() error {
		if len(chunk) == 0 {
			return nil
		}
		stats, err := r.st.SyncFileChunk(ctx, chunk, scanStart, rootIDs)
		if err != nil {
			return err
		}
		upserted += stats.Upserted
		tagReads += stats.TagReads
		unchanged += stats.Unchanged
		tagReadMs += stats.TagReadMs
		failed = append(failed, stats.Failed...)
		chunk = chunk[:0]
		return nil
	}
	var syncPhaseMs int64
	// Roots walk concurrently (library.Scan), so the callback serializes on
	// mu; flush (the single-connection DB sync) runs under the same lock,
	// while other roots keep walking between callback calls.
	var mu sync.Mutex
	statuses, err := library.Scan(ctx, roots, func(f library.File) error {
		mu.Lock()
		defer mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		chunk = append(chunk, store.ScannedFile{
			LibraryRoot: f.LibraryRoot,
			Path:        f.Path,
			SizeBytes:   f.SizeBytes,
			MtimeNs:     f.MtimeNs,
			FormatHint:  f.FormatHint,
		})
		foundCounts[f.LibraryRoot]++
		found++
		if len(chunk) >= store.SyncChunkSize {
			t0 := time.Now()
			if ferr := flush(); ferr != nil {
				return ferr
			}
			syncPhaseMs += time.Since(t0).Milliseconds()
		}
		return nil
	})
	walkMs := time.Since(walkStart).Milliseconds()
	if err != nil {
		if ctx.Err() != nil || r.shuttingDown() {
			r.log.Warnf("scan interrupted by shutdown, will resume on restart: %v", err)
			return
		}
		r.queue.markScanFailed(err, time.Since(start))
		r.log.Errorf("scan failed in %s: %v", time.Since(start), err)
		return
	}
	for _, s := range statuses {
		if !s.Walked {
			r.log.Warnf("scan root=%q walk incomplete, skipping prune for its rows: %v", s.Root, s.WalkErr)
			incomplete = append(incomplete, s.Root)
		}
	}
	{
		t0 := time.Now()
		if err := flush(); err != nil {
			if ctx.Err() != nil || r.shuttingDown() {
				r.log.Warnf("scan interrupted by shutdown, will resume on restart: %v", err)
				return
			}
			r.queue.markScanFailed(err, time.Since(t0))
			r.log.Errorf("scan failed in %s: %v", time.Since(start), err)
			return
		}
		syncPhaseMs += time.Since(t0).Milliseconds()
	}

	pruneStart := time.Now()
	pruned, kept, err := r.st.PruneScanned(ctx, rootIDs, existingCounts, foundCounts, scanStart, store.SyncOptions{
		IncompleteRoots: incomplete,
		ForcePrune:      forcePrune,
	})
	if err != nil {
		if ctx.Err() != nil || r.shuttingDown() {
			r.log.Warnf("scan interrupted by shutdown, will resume on restart: %v", err)
			return
		}
		r.queue.markScanFailed(err, time.Since(start))
		r.log.Errorf("scan failed in %s: %v", time.Since(start), err)
		return
	}
	syncPhaseMs += time.Since(pruneStart).Milliseconds()

	autolinkStart := time.Now()
	auto := r.autoLinkMoves(ctx)
	heal := r.moveStalePaths(ctx)
	norm := r.normalizeUnlinkedPaths(ctx)
	autolinkMs := time.Since(autolinkStart).Milliseconds()
	if heal.Checked > 0 {
		r.log.Infof("scan stale-path heal: checked=%d moved=%d skipped=%d",
			heal.Checked, heal.Moved, heal.SkippedConflict)
	}
	if norm.Checked > 0 {
		r.log.Infof("scan normalize paths: checked=%d moved=%d skipped=%d",
			norm.Checked, norm.Moved, norm.SkippedConflict)
	}
	r.cleanupCredits(ctx)
	r.pruneArtists(ctx)
	r.pruneOrphanCovers(ctx)
	r.queue.markScanDone(ScanResult{
		Found:           found,
		Upserted:        upserted,
		Pruned:          pruned,
		AutoLinked:      auto.Linked,
		Moved:           auto.Moved + heal.Moved + norm.Moved,
		SkippedConflict: auto.SkippedConflict + heal.SkippedConflict + norm.SkippedConflict,
		Failed:          failed,
		KeptRoots:       kept,
		IncompleteRoots: incomplete,
		WalkMs:          walkMs,
		SyncMs:          syncPhaseMs,
		TagReadMs:       tagReadMs,
		AutolinkMs:      autolinkMs,
		TagReads:        tagReads,
		Unchanged:       unchanged,
	}, time.Since(start))
	r.log.Infof("scan done: found=%d upserted=%d pruned=%d failed=%d kept_roots=%d autolinked=%d moved=%d skipped=%d tag_reads=%d unchanged=%d walk_ms=%d sync_ms=%d tag_read_ms=%d autolink_ms=%d in %s",
		found, upserted, pruned, len(failed), len(kept), auto.Linked, auto.Moved+heal.Moved+norm.Moved, auto.SkippedConflict+heal.SkippedConflict+norm.SkippedConflict, tagReads, unchanged, walkMs, syncPhaseMs, tagReadMs, autolinkMs, time.Since(start))
}

// refreshArtistMeta re-fetches an artist's name fields and external links
// from MusicBrainz and stores them. It runs before every discography
// import so artist pages stay current. Failures only log: the discography
// that follows is authoritative for the import outcome, and a removed
// artist surfaces there as ErrNotFound.
func (r *Runner) refreshArtistMeta(ctx context.Context, id string) {
	mbArtist, err := r.mb.GetArtistByID(ctx, id)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Infof("artist %q gone from MusicBrainz, keeping stored metadata", id)
			return
		}
		r.log.Warnf("refreshing artist metadata %q: %v", id, err)
		return
	}
	if err := r.st.RefreshArtistMeta(ctx, ArtistFromMB(mbArtist)); err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Infof("skipping artist metadata refresh for removed artist %q", id)
			return
		}
		r.log.Warnf("refreshing artist metadata %q: %v", id, err)
	}
}

// importArtist imports an artist's discography, then queues low-priority
// cover prefetch tasks; removed/non-library artists are skipped as done.
func (r *Runner) importArtist(ctx context.Context, t Task) {
	if t.ID == "" {
		r.log.Warn("task import-discography missing artist id, skipping")
		return
	}

	start := time.Now()
	r.log.Infof("importing artist discography %q", t.ID)

	r.queue.markArtistImportRunning(t.ID)
	art, err := r.st.GetArtistByID(ctx, t.ID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Infof("skipping discography import for inactive artist %q", t.ID)
			r.queue.ForgetArtistImport(t.ID)
			return
		}
		if r.shuttingDown() {
			r.log.Warnf("importing artist discography %q interrupted by shutdown, will resume on restart", t.ID)
			return
		}
		r.queue.markArtistImportFailed(t.ID, err)
		r.log.Errorf("importing artist discography %q failed in %s: %v", t.ID, time.Since(start), err)
		return
	}
	if art.InLibrary != 1 {
		r.log.Infof("skipping discography import for non-library artist %q", t.ID)
		r.queue.markArtistImportDone(t.ID)
		return
	}
	// Artist metadata and external links refresh with every import, so the
	// artist page heals stale names and picks up new links without a
	// re-add. Non-fatal: a failed lookup must not fail the discography.
	r.refreshArtistMeta(ctx, t.ID)
	if err := r.importDiscography(ctx, t.ID); err != nil {
		// The artist was removed mid-fetch (or is permanently deleted):
		// the save wrote nothing, so forget the import instead of
		// leaving it failed and resurrecting anything.
		if apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Infof("skipping discography import for removed artist %q", t.ID)
			r.queue.ForgetArtistImport(t.ID)
			return
		}
		if r.shuttingDown() {
			r.log.Warnf("importing artist discography %q interrupted by shutdown, will resume on restart", t.ID)
			return
		}
		r.queue.markArtistImportFailed(t.ID, err)
		r.log.Errorf("importing artist discography %q failed in %s: %v", t.ID, time.Since(start), err)
		return
	}
	// Covers fill in through the serial queue at low priority: one short
	// task per release plus the artist photo, so user work (imports,
	// scans) always jumps ahead. Gaps are always backfilled lazily on
	// first GET .../cover. Prefetch is best-effort and never persisted.
	r.enqueueCoverPrefetch(ctx, t.ID)
	r.queue.EnqueuePrefetchArtistCover(t.ID)
	r.cleanupCredits(ctx)
	r.pruneArtists(ctx)
	r.queue.markArtistImportDone(t.ID)
	r.log.Infof("discography for %q saved in %s", t.ID, time.Since(start))
}

// enqueueCoverPrefetch lists the releases of an artist that still need a
// cover and queues one low-priority fetch task per release. Best-effort:
// a list failure only warns.
func (r *Runner) enqueueCoverPrefetch(ctx context.Context, artistID string) {
	if r.art == nil {
		return
	}
	jobs, err := r.coverJobs(ctx, artistID)
	if err != nil {
		r.log.Warnf("cover prefetch artist %q list: %s", artistID, apperrors.LogDetail(err))
		return
	}
	if len(jobs) == 0 {
		r.log.Infof("cover prefetch artist %q: nothing to fetch", artistID)
		return
	}
	r.log.Infof("cover prefetch artist %q: %d releases queued", artistID, len(jobs))
	for _, j := range jobs {
		r.queue.EnqueuePrefetchCover(j.releaseID)
	}
}

// prefetchCover fetches and caches one release cover. Best-effort: a
// missing release is a clean no-op, misses stay quiet, and other failures
// only log. Gaps backfill lazily on first GET .../cover.
func (r *Runner) prefetchCover(ctx context.Context, releaseID string) {
	if r.art == nil {
		return
	}
	rel, err := r.st.GetRelease(ctx, releaseID, false)
	if err != nil {
		if !apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Warnf("cover prefetch release %q: %s", releaseID, apperrors.LogDetail(err))
		}
		return
	}
	artist := CreditDisplayName(rel.Credit)
	if artist == "" {
		artist = CreditDisplayName(rel.Group.Credit)
	}
	if _, _, err := EnsureCover(ctx, r.st, r.art, r.log, r.coverDir, releaseID, artist, rel.Title); err != nil {
		if !apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Warnf("cover prefetch release %q: %s", releaseID, apperrors.LogDetail(err))
		}
	}
}

// prefetchArtistCoverTask fetches and caches one artist photo. Best-effort:
// a missing artist is a clean no-op; the photo backfills lazily on first GET.
func (r *Runner) prefetchArtistCoverTask(ctx context.Context, artistID string) {
	if r.art == nil {
		return
	}
	art, err := r.st.GetArtistByID(ctx, artistID)
	if err != nil {
		if !apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Warnf("artist cover prefetch artist %q: %s", artistID, apperrors.LogDetail(err))
		}
		return
	}
	r.prefetchArtistCover(ctx, artistID, art.Name)
}

// pruneArtists soft-deletes collaboration-only artists with no track left.
func (r *Runner) pruneArtists(ctx context.Context) {
	n, err := r.st.PruneOrphanCollaborators(ctx)
	if err != nil {
		r.log.Errorf("pruning orphan collaborators: %v", err)
		return
	}
	if n > 0 {
		r.log.Infof("pruned %d orphan collaborators", n)
	}
}

// cleanupCredits deletes artist_credits rows no longer referenced by any entity.
func (r *Runner) cleanupCredits(ctx context.Context) {
	n, err := r.st.CleanupOrphanCredits(ctx)
	if err != nil {
		r.log.Errorf("cleaning orphan artist credits: %v", err)
		return
	}
	if n > 0 {
		r.log.Infof("cleaned %d orphan artist credits", n)
	}
}

// deleteInactiveArtists hard-deletes soft-deleted artists with no credits left,
// then sweeps cover files orphaned by the cascade.
func (r *Runner) deleteInactiveArtists(ctx context.Context) {
	n, err := r.st.DeleteInactiveArtists(ctx)
	if err != nil {
		r.log.Errorf("deleting inactive artists: %v", err)
		return
	}
	if n > 0 {
		r.log.Infof("deleted %d artists", n)
	}
	r.pruneOrphanCovers(ctx)
}

// refreshDiscographies enqueues a discography import for every library
// artist so new releases land weekly. Per-artist imports dedupe while
// queued/running and run serially through the queue at MusicBrainz's rate
// limit; a restart drops only the fan-out itself, the next Friday re-queues.
func (r *Runner) refreshDiscographies(ctx context.Context) {
	ids, err := r.st.ListLibraryArtistIDs(ctx)
	if err != nil {
		r.log.Errorf("refreshing discographies: %v", err)
		return
	}
	if len(ids) == 0 {
		r.log.Info("discography refresh: no library artists")
		return
	}
	r.log.Infof("discography refresh: queuing %d artists", len(ids))
	for _, id := range ids {
		if ctx.Err() != nil {
			r.log.Warnf("discography refresh interrupted, queued partial list")
			return
		}
		r.queue.EnqueueRefreshArtist(id)
	}
}

// pruneOrphanCovers sweeps cached cover files with no live row (deleted
// releases/groups/artists, tombstones, stale MIME siblings, old temps).
func (r *Runner) pruneOrphanCovers(ctx context.Context) {
	if n := PruneOrphanCovers(ctx, r.st, r.coverDir, r.log); n > 0 {
		r.log.Infof("cover GC removed %d orphan files", n)
	}
}
