package tasks

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/utils"
)

// importDiscography streams official albums/EPs/singles with tracks from
// MusicBrainz one page at a time, saving each page in its own transaction
// so a large discography never sits fully in memory. Earlier pages stay
// saved when a later page fails; the next refresh upserts the missing
// pages. Logs per-page progress and totals.
func (r *Runner) importDiscography(ctx context.Context, id string) error {
	start := time.Now()
	pages := 0
	total := 0
	var saveTook time.Duration

	err := r.mb.BrowseReleasesByArtist(ctx, id, func(page []musicbrainz.Release) error {
		releases := make([]store.FullReleaseParams, 0, len(page))
		for _, rel := range page {
			releases = append(releases, FullReleaseFromMB(r.healIncompleteTracklist(ctx, rel)))
		}

		saveStart := time.Now()
		if err := r.st.SaveArtistDiscography(ctx, id, releases); err != nil {
			return err
		}
		saveTook += time.Since(saveStart)
		pages++
		total += len(releases)
		return nil
	})
	if err != nil {
		r.log.Warnf("discography for %q stopped after %d pages (%d releases saved): %v",
			id, pages, total, err)
		return fmt.Errorf("discography releases: %w", err)
	}
	r.log.Infof("discography for %q: %d pages, %d releases, save %s, total %s",
		id, pages, total, saveTook.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))

	return nil
}

// healIncompleteTracklist refetches a browsed release whose tracklist is
// missing tracks MusicBrainz says exist (a medium's track-count exceeds
// the tracks sent), or which arrived with no media at all. The
// single-release fetch retries and falls back to browse-by-group
// internally; when it yields more tracks it replaces the browsed
// release. On failure — or when even the refetch has no tracks — the
// browsed release is kept and saved as-is with a warning, so one bad
// release never fails the whole discography page. A release with media
// and no claimed tracks is genuinely trackless here and passes through
// untouched.
func (r *Runner) healIncompleteTracklist(ctx context.Context, rel musicbrainz.Release) musicbrainz.Release {
	expected, got := rel.TrackCounts()
	if got >= expected && len(rel.Media) > 0 {
		return rel
	}
	if rel.ReleaseGroup.ID == "" {
		r.log.Warnf("discography: release %q (%q) arrived with incomplete tracklist (%d of %d tracks) and no release-group to refetch by; saving as-is",
			rel.ID, rel.Title, got, expected)
		return rel
	}

	full, err := r.mb.GetReleaseByID(ctx, rel.ReleaseGroup.ID, rel.ID)
	if err != nil {
		r.log.Warnf("discography: release %q (%q) arrived with incomplete tracklist (%d of %d tracks); refetch failed, saving as-is: %v",
			rel.ID, rel.Title, got, expected, err)
		return rel
	}

	fullExpected, fullGot := full.TrackCounts()
	if fullGot > got {
		return *full
	}
	displayExpected := max(expected, fullExpected)
	r.log.Warnf("discography: release %q (%q) saved with incomplete tracklist (%d of %d tracks after refetch)",
		rel.ID, rel.Title, got, displayExpected)
	return rel
}

// ArtistFromMB converts a MusicBrainz artist to its store form.
// Single owner for MB→store artist mapping (server reuses this).
func ArtistFromMB(m *musicbrainz.Artist) store.Artist {
	return store.Artist{
		ID:             m.ID,
		Name:           m.Name,
		SortName:       utils.NullIfEmpty(m.SortName),
		Disambiguation: utils.NullIfEmpty(m.Disambiguation),
		Active:         1,
		InLibrary:      1,
		URLs:           externalURLsFromMB(m.Relations),
	}
}

// MBCreditToStore converts MusicBrainz credits to store entries, preserving join phrases.
func MBCreditToStore(c []musicbrainz.ArtistCredit) []store.CreditEntry {
	if len(c) == 0 {
		return nil
	}
	out := make([]store.CreditEntry, 0, len(c))
	for _, e := range c {
		out = append(out, store.CreditEntry{
			ArtistID:       e.Artist.ID,
			Name:           e.Artist.Name,
			SortName:       utils.NullIfEmpty(e.Artist.SortName),
			Disambiguation: utils.NullIfEmpty(e.Artist.Disambiguation),
			CreditedName:   e.Name,
			JoinPhrase:     e.JoinPhrase,
		})
	}
	return out
}

// FullReleaseFromMB converts a MusicBrainz release with media into store params.
func FullReleaseFromMB(r musicbrainz.Release) store.FullReleaseParams {
	p := store.FullReleaseParams{
		ID:     r.ID,
		Title:  r.Title,
		Date:   utils.NullIfEmpty(r.Date),
		Status: toLowerIfNotNull(utils.NullIfEmpty(r.Status)),
		Credit: MBCreditToStore(r.ArtistCredit),
		Group: store.ReleaseGroupParams{
			ID:     r.ReleaseGroup.ID,
			Title:  r.ReleaseGroup.Title,
			Type:   r.ReleaseGroup.PrimaryType,
			Credit: MBCreditToStore(r.ReleaseGroup.ArtistCredit),
		},
	}
	for _, m := range r.Media {
		for _, t := range m.Tracks {
			p.Tracks = append(p.Tracks, store.TrackParams{
				ID:          t.ID,
				Disc:        m.Position,
				Position:    t.Position,
				Number:      t.Number,
				Title:       t.Title,
				Credit:      MBCreditToStore(t.ArtistCredit),
				DurMS:       t.Length,
				RecordingID: t.Recording.ID,
			})
		}
	}
	p.URLs = externalURLsFromMB(r.Relations)
	return p
}

// externalURLsFromMB converts MusicBrainz URL relationships to stored
// external links, preserving MusicBrainz order. Only absolute http(s)
// targets are kept; blanks and duplicate URLs are dropped. The store
// dedupes again defensively, so callers never depend on this alone.
func externalURLsFromMB(rels []musicbrainz.Relation) []store.ExternalURL {
	var out []store.ExternalURL
	seen := make(map[string]struct{}, len(rels))
	for _, rel := range rels {
		raw := strings.TrimSpace(rel.URL.Resource)
		if raw == "" {
			continue
		}
		lower := strings.ToLower(raw)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			continue
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		seen[raw] = struct{}{}
		out = append(out, store.ExternalURL{
			Type: strings.TrimSpace(rel.Type),
			URL:  raw,
		})
	}
	return out
}

// toLowerIfNotNull lowercases s for DB storage, preserving nil.
func toLowerIfNotNull(s *string) *string {
	if s != nil {
		lower := strings.ToLower(*s)
		return &lower
	}
	return nil
}
