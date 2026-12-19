package tasks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ppablomunoz/coda/internal/artwork"
	"github.com/ppablomunoz/coda/internal/config"
	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
	"github.com/ppablomunoz/coda/internal/utils"
)

// coverLocks serializes cover mutations per release/artist so concurrent
// cache misses (GET handler vs background prefetch), uploads, deletions,
// and refreshes never interleave on the same row/files. Uploads, deletes,
// and refreshes share this lock; Ensure fetches hold it too so a first
// fetch collapses into one provider call and waiters reuse the winner's
// row. Keys are prefixed ("release:"+id, "artist:"+id) so the two ID
// namespaces never collide. Entries are evicted when the last user of a
// key releases, and acquisition honors ctx so a canceled waiter (client
// disconnect, shutdown, task timeout) stops waiting instead of stacking
// behind the holder.
var coverLocks utils.KeyedMutex[string]

// WithReleaseCoverLock runs fn while holding the per-release cover lock.
func WithReleaseCoverLock(ctx context.Context, releaseID string, fn func() error) error {
	unlock, err := coverLocks.Lock(ctx, "release:"+releaseID)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// WithArtistCoverLock runs fn while holding the per-artist cover lock.
func WithArtistCoverLock(ctx context.Context, artistID string, fn func() error) error {
	unlock, err := coverLocks.Lock(ctx, "artist:"+artistID)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// coverMissInitialTTL is the retry delay after the first provider miss; each
// further miss doubles it up to coverMissMaxTTL.
const (
	coverMissInitialTTL = 6 * time.Hour
	coverMissMaxTTL     = 7 * 24 * time.Hour
)

// coverMissBackoff returns the retry delay for the given 1-based strike count.
func coverMissBackoff(misses int) time.Duration {
	if misses < 1 {
		misses = 1
	}
	d := coverMissInitialTTL
	for i := 1; i < misses; i++ {
		d *= 2
		if d >= coverMissMaxTTL {
			return coverMissMaxTTL
		}
	}
	if d > coverMissMaxTTL {
		return coverMissMaxTTL
	}
	return d
}

// coverFetcher is the subset of the artwork Fetcher the cover ensure and
// refresh paths call. A nil coverFetcher disables fetching.
type coverFetcher interface {
	Fetch(ctx context.Context, releaseMBID, artist, album string) (*artwork.Result, error)
	FetchArtist(ctx context.Context, artistMBID, artistName string) (*artwork.Result, error)
}

var _ coverFetcher = (*artwork.Fetcher)(nil)

// releaseCoverStore is the store surface the release-cover ensure/refresh
// paths use.
type releaseCoverStore interface {
	GetCover(ctx context.Context, releaseID string) (*store.CoverParams, error)
	UpsertCover(ctx context.Context, p store.CoverParams) error
	GetReleaseCoverMiss(ctx context.Context, releaseID string) (*store.CoverMiss, error)
	UpsertReleaseCoverMiss(ctx context.Context, releaseID string, misses int, checkedAt, retryAfter time.Time) error
}

// artistCoverStore is the store surface the artist-photo ensure/refresh
// paths use.
type artistCoverStore interface {
	GetArtistCover(ctx context.Context, artistID string) (*store.ArtistCoverParams, error)
	UpsertArtistCover(ctx context.Context, p store.ArtistCoverParams) error
	GetArtistCoverMiss(ctx context.Context, artistID string) (*store.CoverMiss, error)
	UpsertArtistCoverMiss(ctx context.Context, artistID string, misses int, checkedAt, retryAfter time.Time) error
}

var (
	_ releaseCoverStore = (*store.Store)(nil)
	_ artistCoverStore  = (*store.Store)(nil)
)

// isReleaseMissActive reports whether a recorded provider miss still
// suppresses fetches for a release. Expired misses stay stored (their strike
// count drives the next backoff) but no longer suppress.
func isReleaseMissActive(ctx context.Context, st releaseCoverStore, releaseID string) (bool, error) {
	m, err := st.GetReleaseCoverMiss(ctx, releaseID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return m.Active(time.Now()), nil
}

// recordReleaseCoverMiss increments the miss strike count for a release and
// pushes its retry time out by the backoff. Best-effort: a persistence
// failure only logs, so a miss that cannot be recorded simply refetches.
func recordReleaseCoverMiss(ctx context.Context, st releaseCoverStore, log utils.Logger, releaseID string) {
	misses := 0
	if m, err := st.GetReleaseCoverMiss(ctx, releaseID); err == nil {
		misses = m.Misses
	} else if !apperrors.Is(err, apperrors.ErrNotFound) {
		return
	}
	misses++
	now := time.Now()
	if err := st.UpsertReleaseCoverMiss(ctx, releaseID, misses, now, now.Add(coverMissBackoff(misses))); err != nil {
		return
	}
	log.Debugf("artwork: no art for release %s, miss %d cached", releaseID, misses)
}

// isArtistMissActive reports whether a recorded provider miss still
// suppresses photo fetches for an artist.
func isArtistMissActive(ctx context.Context, st artistCoverStore, artistID string) (bool, error) {
	m, err := st.GetArtistCoverMiss(ctx, artistID)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return m.Active(time.Now()), nil
}

// recordArtistCoverMiss increments the miss strike count for an artist.
// Best-effort: persistence failures only log.
func recordArtistCoverMiss(ctx context.Context, st artistCoverStore, log utils.Logger, artistID string) {
	misses := 0
	if m, err := st.GetArtistCoverMiss(ctx, artistID); err == nil {
		misses = m.Misses
	} else if !apperrors.Is(err, apperrors.ErrNotFound) {
		return
	}
	misses++
	now := time.Now()
	if err := st.UpsertArtistCoverMiss(ctx, artistID, misses, now, now.Add(coverMissBackoff(misses))); err != nil {
		return
	}
	log.Debugf("artwork: no photo for artist %s, miss %d cached", artistID, misses)
}

// EnsureCover returns the cached cover row for a release, fetching it first
// when missing. The fetched flag reports whether this call fetched and
// saved fresh bytes (vs serving the cache): callers queue the background
// re-embed only on a fresh fetch, so linked files pick up art that arrived
// after they were linked. A user-removed cover (tombstone) answers
// ErrNotFound without fetching, so a deletion is never undone by a later
// GET; a recorded provider miss does the same until its retry time.
// Concurrent misses for one release collapse into a single fetch: the first
// caller fetches, waiters re-check the cache and reuse its row.
// Artist/album feed the Deezer text fallback only. A nil fetcher disables
// fetching (tests): the existing cache still serves, a miss answers
// ErrNotFound.
func EnsureCover(ctx context.Context, st releaseCoverStore, art coverFetcher, log utils.Logger,
	coverDir, releaseID, artist, album string,
) (row *store.CoverParams, fetched bool, err error) {
	log = utils.OrNoop(log)
	if row, err := st.GetCover(ctx, releaseID); err == nil {
		if row.Removed {
			return nil, false, apperrors.ErrNotFound
		}
		log.Debugf("artwork: cover cache hit release %s", releaseID)
		return row, false, nil
	} else if !apperrors.Is(err, apperrors.ErrNotFound) {
		return nil, false, err
	}
	if active, err := isReleaseMissActive(ctx, st, releaseID); err != nil {
		return nil, false, err
	} else if active {
		log.Debugf("artwork: cover miss cache hit release %s", releaseID)
		return nil, false, apperrors.ErrNotFound
	}
	if art == nil {
		return nil, false, apperrors.ErrNotFound
	}

	var didFetch bool
	err = WithReleaseCoverLock(ctx, releaseID, func() error {
		// Another caller may have fetched while we waited.
		if cached, err := st.GetCover(ctx, releaseID); err == nil {
			if cached.Removed {
				return apperrors.ErrNotFound
			}
			log.Debugf("artwork: cover cache hit release %s", releaseID)
			row = cached
			return nil
		} else if !apperrors.Is(err, apperrors.ErrNotFound) {
			return err
		}
		if active, err := isReleaseMissActive(ctx, st, releaseID); err != nil {
			return err
		} else if active {
			log.Debugf("artwork: cover miss cache hit release %s", releaseID)
			return apperrors.ErrNotFound
		}
		res, err := art.Fetch(ctx, releaseID, artist, album)
		if err != nil {
			if apperrors.Is(err, apperrors.ErrNotFound) {
				recordReleaseCoverMiss(ctx, st, log, releaseID)
			}
			return fmt.Errorf("cover fetch release=%q artist=%q album=%q: %w",
				releaseID, artist, album, err)
		}
		if err := SaveCover(ctx, st, coverDir, releaseID, res); err != nil {
			return fmt.Errorf("cover save release=%q: %w", releaseID, err)
		}
		row, err = st.GetCover(ctx, releaseID)
		if err != nil {
			return fmt.Errorf("cover reload release=%q: %w", releaseID, err)
		}
		didFetch = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return row, didFetch, nil
}

// RefreshCover fetches provider art first and only swaps the cache on
// success: the new bytes are written (atomic tmp+rename) and the row is
// upserted, clearing any removal tombstone. A fetch failure or a no-art
// miss returns without touching the existing row or files, so the previous
// upload, refresh, or cached art survives. Callers enqueue the re-embed
// task after a successful return. The whole fetch+save holds the
// per-release lock so concurrent uploads, deletes, and refreshes serialize.
func RefreshCover(ctx context.Context, st releaseCoverStore, art coverFetcher, log utils.Logger,
	coverDir, releaseID, artist, album string,
) (*store.CoverParams, error) {
	log = utils.OrNoop(log)
	if art == nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover refresh unavailable"),
		)
	}
	var row *store.CoverParams
	err := WithReleaseCoverLock(ctx, releaseID, func() error {
		res, err := art.Fetch(ctx, releaseID, artist, album)
		if err != nil {
			if apperrors.Is(err, apperrors.ErrNotFound) {
				// Record the miss only when nothing is cached: an
				// existing upload or tombstone already determines the
				// next GET, so it must survive the refresh.
				if _, gerr := st.GetCover(ctx, releaseID); apperrors.Is(gerr, apperrors.ErrNotFound) {
					recordReleaseCoverMiss(ctx, st, log, releaseID)
				}
			}
			return fmt.Errorf("cover refresh release=%q artist=%q album=%q (previous cover kept): %w",
				releaseID, artist, album, err)
		}
		if err := SaveCover(ctx, st, coverDir, releaseID, res); err != nil {
			return fmt.Errorf("cover refresh release=%q artist=%q album=%q save: %w",
				releaseID, artist, album, err)
		}
		r, err := st.GetCover(ctx, releaseID)
		if err != nil {
			return fmt.Errorf("cover refresh release=%q reload: %w", releaseID, err)
		}
		row = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// SaveCover writes fetched bytes to the cache dir (atomic tmp+rename,
// dropping stale sibling extensions from an earlier MIME) and upserts the
// DB row. Bytes are normalized first (max 1200px JPEG), so raw uploads —
// the one path that bypasses the fetcher — land in the same compact form
// as provider art; fetcher results pass through unchanged. A DB failure
// removes the just-written file so rows and bytes never drift apart.
func SaveCover(ctx context.Context, st releaseCoverStore, coverDir, releaseID string,
	res *artwork.Result,
) error {
	if res == nil || len(res.Bytes) == 0 {
		return apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: empty result"),
		)
	}
	norm, mime, err := artwork.Normalize(ctx, res.Bytes)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("artwork: unusable cover image: %w", err),
		)
	}
	res = &artwork.Result{Bytes: norm, MIME: mime, Source: res.Source, SourceURL: res.SourceURL}
	path, err := config.CoverPath(coverDir, releaseID, res.MIME)
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover path: %w", err),
		)
	}
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover mkdir: %w", err),
		)
	}
	// Hidden, glob-invisible temp name: removeCoverFiles globs
	// <releaseID>.* and must never see an in-flight temp file.
	tmp, err := os.CreateTemp(coverDir, ".coda-cover-"+releaseID+"-*.tmp")
	if err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover temp file: %w", err),
		)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(res.Bytes); err != nil {
		_ = tmp.Close()
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover write: %w", err),
		)
	}
	if err := tmp.Close(); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover write: %w", err),
		)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("cover save: %w", err),
		)
	}
	// Drop stale siblings (same release, earlier MIME/extension).
	if matches, _ := filepath.Glob(filepath.Join(coverDir, releaseID+".*")); matches != nil {
		for _, m := range matches {
			if m != path && !strings.HasSuffix(m, ".tmp") {
				_ = os.Remove(m)
			}
		}
	}
	if err := st.UpsertCover(ctx, store.CoverParams{
		ReleaseID: releaseID,
		Source:    res.Source,
		SourceURL: utils.NullIfEmpty(res.SourceURL),
		MIME:      res.MIME,
		SizeBytes: int64(len(res.Bytes)),
	}); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

type coverJob struct {
	releaseID string
	artist    string
	title     string
}

// coverJobs lists the releases of an artist that still need a cover, derived
// from saved release groups (one release per group). Group credit stands in
// for the release credit: close enough for text-search fallbacks.
func (r *Runner) coverJobs(ctx context.Context, artistID string) ([]coverJob, error) {
	jobs := []coverJob{}
	for offset := 0; ; {
		groups, total, err := r.st.ListReleaseGroups(ctx, store.ReleaseGroupListOptions{
			ArtistID:       artistID,
			IncludeRelease: true,
			PageOptions:    store.PageOptions{Limit: 100, Offset: offset},
		})
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			if g.Release == nil {
				continue
			}
			if _, err := r.st.GetCover(ctx, g.Release.ID); err == nil {
				continue
			} else if !apperrors.Is(err, apperrors.ErrNotFound) {
				r.log.Warnf("cover prefetch release %q check: %s", g.Release.ID, apperrors.LogDetail(err))
				continue
			}
			if active, err := isReleaseMissActive(ctx, r.st, g.Release.ID); err != nil {
				r.log.Warnf("cover prefetch release %q miss check: %s", g.Release.ID, apperrors.LogDetail(err))
				continue
			} else if active {
				continue
			}
			jobs = append(jobs, coverJob{
				releaseID: g.Release.ID,
				artist:    CreditDisplayName(g.Credit),
				title:     g.Release.Title,
			})
		}
		offset += len(groups)
		if offset >= total || len(groups) == 0 {
			break
		}
	}
	return jobs, nil
}

// embedReleaseCover re-stamps the currently cached release cover into every
// linked file of the release. Files embed in parallel (up to the configured
// worker count); the task returns only when every started file finished.
// Best-effort: per-file failures only log, and
// a missing cover or no linked files is a clean no-op. The bytes are loaded
// at run time (not enqueue time) so a later refresh wins over an older
// upload when the two race.
func (r *Runner) embedReleaseCover(ctx context.Context, releaseID string) {
	if err := utils.ValidateMBID(releaseID); err != nil {
		r.log.Warnf("embed cover release %q: invalid id", releaseID)
		return
	}

	row, err := r.st.GetCover(ctx, releaseID)
	if err != nil {
		if !apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Warnf("embed cover release %q check: %s", releaseID, apperrors.LogDetail(err))
		}
		return
	}
	if row.Removed {
		// A removal won over the queued upload: leave the tombstone alone.
		return
	}
	path, err := config.CoverPath(r.coverDir, releaseID, row.MIME)
	if err != nil {
		r.log.Warnf("embed cover release %q path: %s", releaseID, apperrors.LogDetail(err))
		return
	}
	img, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Only drop the row we checked: a concurrent upload, refresh,
			// or delete may have replaced it or recorded a tombstone while
			// we were reading. Never drop a tombstone or a newer row.
			if cur, gerr := r.st.GetCover(ctx, releaseID); gerr == nil &&
				!cur.Removed && cur.MIME == row.MIME &&
				cur.SizeBytes == row.SizeBytes && cur.FetchedAt == row.FetchedAt {
				_ = r.st.DeleteCover(ctx, releaseID)
			}
		} else {
			r.log.Warnf("embed cover release %q read: %s", releaseID, apperrors.LogDetail(err))
		}
		return
	}

	files, err := r.st.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		r.log.Warnf("embed cover release %q list files: %s", releaseID, apperrors.LogDetail(err))
		return
	}
	if len(files) == 0 {
		return
	}

	embedded, failed := 0, 0
	idxs := make([]int, len(files))
	for i := range idxs {
		idxs[i] = i
	}
	type outcome struct {
		done bool
		err  error
	}
	outs := make([]outcome, len(files))
	parallelEach(ctx, idxs, r.autolinkWorkersOrDefault(), func(ctx context.Context, i int) {
		outs[i] = outcome{done: true, err: tags.WriteCover(ctx, files[i].Path, img)}
	})
	for i, f := range files {
		o := outs[i]
		if !o.done {
			// Unstarted slot after a mid-task cancel; the next run
			// retries the file.
			continue
		}
		if o.err != nil {
			failed++
			r.log.Warnf("embed cover release %q file=%d: %s", releaseID, f.ID, apperrors.LogDetail(o.err))
			continue
		}
		embedded++
	}
	if ctx.Err() != nil {
		r.log.Warnf("embed cover release %q: stopped early (%d embedded, %d failed)", releaseID, embedded, failed)
		return
	}
	r.log.Infof("embed cover release %q done: %d embedded, %d failed", releaseID, embedded, failed)
}

// clearReleaseCover removes the embedded front cover from every linked file
// of a user-removed release. Files clear in parallel (up to the configured
// worker count); the task returns only when every started file finished.
// Best-effort: per-file failures only log, and a
// missing row or no linked files is a clean no-op. The tombstone is checked
// at run time (not enqueue time) so an upload or refresh that won the race
// keeps its art: only a still-removed cover clears files.
func (r *Runner) clearReleaseCover(ctx context.Context, releaseID string) {
	if err := utils.ValidateMBID(releaseID); err != nil {
		r.log.Warnf("clear cover release %q: invalid id", releaseID)
		return
	}

	row, err := r.st.GetCover(ctx, releaseID)
	if err != nil {
		if !apperrors.Is(err, apperrors.ErrNotFound) {
			r.log.Warnf("clear cover release %q check: %s", releaseID, apperrors.LogDetail(err))
		}
		return
	}
	if !row.Removed {
		return
	}

	files, err := r.st.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		r.log.Warnf("clear cover release %q list files: %s", releaseID, apperrors.LogDetail(err))
		return
	}
	if len(files) == 0 {
		return
	}

	cleared, failed := 0, 0
	idxs := make([]int, len(files))
	for i := range idxs {
		idxs[i] = i
	}
	type outcome struct {
		done bool
		err  error
	}
	outs := make([]outcome, len(files))
	parallelEach(ctx, idxs, r.autolinkWorkersOrDefault(), func(ctx context.Context, i int) {
		outs[i] = outcome{done: true, err: tags.ClearCover(ctx, files[i].Path)}
	})
	for i, f := range files {
		o := outs[i]
		if !o.done {
			// Unstarted slot after a mid-task cancel; the next run
			// retries the file.
			continue
		}
		if o.err != nil {
			failed++
			r.log.Warnf("clear cover release %q file=%d: %s", releaseID, f.ID, apperrors.LogDetail(o.err))
			continue
		}
		cleared++
	}
	if ctx.Err() != nil {
		r.log.Warnf("clear cover release %q: stopped early (%d cleared, %d failed)", releaseID, cleared, failed)
		return
	}
	r.log.Infof("clear cover release %q done: %d cleared, %d failed", releaseID, cleared, failed)
}
