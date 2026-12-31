package musicbrainz

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

type ReleaseGroup struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	PrimaryType  string         `json:"primary-type"`
	ArtistCredit []ArtistCredit `json:"artist-credit"`
}

type Release struct {
	ID             string         `json:"id"`
	Title          string         `json:"title"`
	Status         string         `json:"status"`
	Date           string         `json:"date"`
	Country        string         `json:"country"`
	Disambiguation string         `json:"disambiguation"`
	ArtistCredit   []ArtistCredit `json:"artist-credit"`
	ReleaseGroup   ReleaseGroup   `json:"release-group"`
	Media          []Medium       `json:"media"`
	Relations      []Relation     `json:"relations"`
}

// Relation is a MusicBrainz URL relationship on a release (fetched via
// inc=url-rels). Only the relation type and the target URL resource are
// kept; everything else the API returns is ignored.
type Relation struct {
	Type string `json:"type"`
	URL  URLRef `json:"url"`
}

// URLRef is the target of a URL relationship.
type URLRef struct {
	ID       string `json:"id"`
	Resource string `json:"resource"`
}

type Medium struct {
	Position   int            `json:"position"`
	Format     string         `json:"format"`
	TrackCount int            `json:"track-count"`
	Tracks     []ReleaseTrack `json:"tracks"`
}

// ReleaseSummary is the compact row the switch-release picker lists: one
// official edition of a release group with enough metadata to tell editions
// apart (date, country, format, track count) without fetching tracklists.
type ReleaseSummary struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Status         string   `json:"status"`
	Date           string   `json:"date"`
	Country        string   `json:"country"`
	Disambiguation string   `json:"disambiguation"`
	MediumCount    int      `json:"medium_count"`
	TrackCount     int      `json:"track_count"`
	Formats        []string `json:"formats"`
}

type ReleaseTrack struct {
	ID           string         `json:"id"`
	Position     int            `json:"position"`
	Number       string         `json:"number"`
	Title        string         `json:"title"`
	Length       *int           `json:"length"`
	ArtistCredit []ArtistCredit `json:"artist-credit"`
	Recording    RecordingRef   `json:"recording"`
}

type RecordingRef struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Length       *int           `json:"length"`
	ArtistCredit []ArtistCredit `json:"artist-credit"`
}

// TrackCounts reports how many tracks MusicBrainz says the release has
// (expected) versus how many track entries the response actually carried
// (got). Expected trusts a medium's track-count when present and falls
// back to the parsed track count, since some responses omit track-count.
func (r Release) TrackCounts() (expected, got int) {
	for _, m := range r.Media {
		got += len(m.Tracks)
		if m.TrackCount > 0 {
			expected += m.TrackCount
		} else {
			expected += len(m.Tracks)
		}
	}
	return expected, got
}

// IncompleteTracklist reports whether the response is provably missing
// tracks: a medium claims more tracks than were sent. MusicBrainz
// intermittently returns exactly that (medium with track-count=1 but an
// empty tracks array, or no media at all), so callers must not treat the
// parsed tracklist as authoritative when this is true.
func (r Release) IncompleteTracklist() bool {
	expected, got := r.TrackCounts()
	return expected > got
}

// BrowseReleasesByArtist streams official albums/EPs/singles with tracks
// from MusicBrainz one page at a time, invoking fn per page so callers
// never retain the whole discography in memory. Query filters are
// lowercase (official); response Status is capitalized (Official), so
// compare case-insensitively. Pages with no kept releases are skipped.
// A fn error stops pagination and is returned unwrapped.
// Releases are capped at 500 tracks per page, so the offset advances by
// what was actually returned, not by limit.
func (c *Client) BrowseReleasesByArtist(ctx context.Context, id string, fn func([]Release) error) error {
	offset := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		q := url.Values{}
		q.Set("artist", id)
		q.Set("type", "album|ep|single")
		q.Set("status", "official")
		q.Set("inc", "release-groups+recordings+artist-credits+media+url-rels")
		q.Set("limit", "100")
		q.Set("offset", fmt.Sprintf("%d", offset))
		var res struct {
			Count    int       `json:"release-count"`
			Releases []Release `json:"releases"`
		}
		if err := c.getJSON(ctx, "/release", q, &res); err != nil {
			return fmt.Errorf("musicbrainz: releases: %w", err)
		}
		filtered := make([]Release, 0, len(res.Releases))
		for _, r := range res.Releases {
			if r.Status != "" && !strings.EqualFold(r.Status, "official") {
				continue
			}
			// Release itself has no primary type; gate on its group.
			if r.ReleaseGroup.PrimaryType != "" {
				switch r.ReleaseGroup.PrimaryType {
				case "Album", "EP", "Single": // keep
				default:
					continue
				}
			}
			filtered = append(filtered, r)
		}
		if len(filtered) > 0 {
			if err := fn(filtered); err != nil {
				return err
			}
		}
		offset += len(res.Releases)
		if offset >= res.Count || len(res.Releases) == 0 {
			break
		}
	}
	return nil
}

// BrowseReleasesByGroup lists the official editions of one release group,
// oldest first with undated editions last. It pages MusicBrainz
// /release?release-group=<id> like BrowseReleasesByArtist does: releases are
// capped at 500 tracks per page, so the offset advances by what was actually
// returned, not by limit. Summaries carry no tracklists, only the metadata
// the switch-release picker needs to tell editions apart.
func (c *Client) BrowseReleasesByGroup(ctx context.Context, groupID string) ([]ReleaseSummary, error) {
	releases, err := c.browseGroupReleases(ctx, groupID, true, "media")
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseSummary, 0, len(releases))
	for _, r := range releases {
		out = append(out, summarizeRelease(r))
	}
	sortSummaries(out)
	if out == nil {
		out = []ReleaseSummary{}
	}
	return out, nil
}

// BrowseReleasesByGroupAnyStatus lists every edition of one release group
// regardless of status (official, bootleg, promotion, pseudo-release, …),
// oldest first with undated editions last. Used when adding a single group
// by MBID, where any type/status is acceptable.
func (c *Client) BrowseReleasesByGroupAnyStatus(ctx context.Context, groupID string) ([]ReleaseSummary, error) {
	releases, err := c.browseGroupReleases(ctx, groupID, false, "media")
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseSummary, 0, len(releases))
	for _, r := range releases {
		out = append(out, summarizeRelease(r))
	}
	sortSummaries(out)
	if out == nil {
		out = []ReleaseSummary{}
	}
	return out, nil
}

// browseGroupReleases pages /release?release-group=<id>, returning the raw
// releases. When officialOnly it requests status=official from MusicBrainz
// and drops non-official rows defensively; otherwise every status is kept.
func (c *Client) browseGroupReleases(ctx context.Context, groupID string, officialOnly bool, inc string) ([]Release, error) {
	var out []Release
	offset := 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := url.Values{}
		q.Set("release-group", groupID)
		if officialOnly {
			q.Set("status", "official")
		}
		q.Set("inc", inc)
		q.Set("limit", "100")
		q.Set("offset", fmt.Sprintf("%d", offset))
		var res struct {
			Count    int       `json:"release-count"`
			Releases []Release `json:"releases"`
		}
		if err := c.getJSON(ctx, "/release", q, &res); err != nil {
			return nil, fmt.Errorf("musicbrainz: releases: %w", err)
		}
		for _, r := range res.Releases {
			if officialOnly && r.Status != "" && !strings.EqualFold(r.Status, "official") {
				continue
			}
			out = append(out, r)
		}
		offset += len(res.Releases)
		if offset >= res.Count || len(res.Releases) == 0 {
			break
		}
	}
	return out, nil
}

// sortSummaries orders edition summaries oldest first with undated last.
func sortSummaries(out []ReleaseSummary) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			// Undated editions sort last; dated ones compare as ISO strings.
			if out[i].Date == "" {
				return false
			}
			if out[j].Date == "" {
				return true
			}
			if out[i].Date != out[j].Date {
				return out[i].Date < out[j].Date
			}
		}
		if out[i].Country != out[j].Country {
			return out[i].Country < out[j].Country
		}
		return out[i].ID < out[j].ID
	})
}

// summarizeRelease reduces a full release to the picker row: distinct medium
// formats in medium order, medium count, and total track count.
func summarizeRelease(r Release) ReleaseSummary {
	s := ReleaseSummary{
		ID:             r.ID,
		Title:          r.Title,
		Status:         r.Status,
		Date:           r.Date,
		Country:        r.Country,
		Disambiguation: r.Disambiguation,
		MediumCount:    len(r.Media),
		Formats:        []string{},
	}
	seen := map[string]struct{}{}
	for _, m := range r.Media {
		if n := m.TrackCount; n > 0 {
			s.TrackCount += n
		} else {
			s.TrackCount += len(m.Tracks)
		}
		if m.Format == "" {
			continue
		}
		if _, ok := seen[m.Format]; ok {
			continue
		}
		seen[m.Format] = struct{}{}
		s.Formats = append(s.Formats, m.Format)
	}
	return s
}

// releaseTracklistInc is the inc set every full-release fetch uses.
const releaseTracklistInc = "release-groups+recordings+artist-credits+media+url-rels"

// releaseFetchAttempts bounds single-release lookup retries when a
// response carries no usable tracklist. Each attempt still passes the
// rate limiter, so retries are naturally spaced.
const releaseFetchAttempts = 3

// GetReleaseByID fetches a single release with its parent release-group and
// tracklist. It only accepts official releases and hard-fails when the
// release does not belong to the expected release group.
func (c *Client) GetReleaseByID(ctx context.Context, releaseGroupID, releaseID string) (*Release, error) {
	return c.fetchRelease(ctx, releaseGroupID, releaseID, true)
}

// GetReleaseByIDAnyStatus fetches a single release with its parent
// release-group and tracklist regardless of status. It still hard-fails
// when the release does not belong to the expected release group.
func (c *Client) GetReleaseByIDAnyStatus(ctx context.Context, releaseGroupID, releaseID string) (*Release, error) {
	return c.fetchRelease(ctx, releaseGroupID, releaseID, false)
}

// usableTracklist reports whether a fetched release's tracklist can be
// trusted as-is: it arrived with media and no provable deficit. A
// genuinely trackless release (medium with track-count 0) qualifies; a
// response with no media at all does not, since degraded responses omit
// media entirely.
func usableTracklist(r *Release) bool {
	return len(r.Media) > 0 && !r.IncompleteTracklist()
}

// fetchRelease fetches one release, retrying while responses carry no
// usable tracklist (see IncompleteTracklist) and finally falling back to
// a browse-by-group fetch, which does not always degrade the same way.
// A response that is still provably incomplete after every attempt fails
// with ErrMusicBrainzFailed so callers never silently save or switch to a
// trackless release; a release with no media and no claimed tracks is
// returned as-is (genuinely trackless as far as anyone can tell).
func (c *Client) fetchRelease(ctx context.Context, releaseGroupID, releaseID string, officialOnly bool) (*Release, error) {
	var best *Release
	for attempt := 0; attempt < releaseFetchAttempts; attempt++ {
		r, err := c.fetchReleaseOnce(ctx, releaseGroupID, releaseID, officialOnly)
		if err != nil {
			return nil, err
		}
		if best == nil {
			best = r
		} else if _, got := r.TrackCounts(); got > trackGot(best) {
			best = r
		}
		if usableTracklist(r) {
			return r, nil
		}
		expected, got := r.TrackCounts()
		c.warnf("musicbrainz release %s returned no usable tracklist (%d of %d tracks, attempt %d/%d)",
			releaseID, got, expected, attempt+1, releaseFetchAttempts)
	}

	if browsed, err := c.fetchReleaseByGroupBrowse(ctx, releaseGroupID, releaseID, officialOnly); err == nil && browsed != nil {
		if usableTracklist(browsed) {
			return browsed, nil
		}
		if trackGot(browsed) > trackGot(best) {
			best = browsed
		}
	}

	if best != nil && best.IncompleteTracklist() {
		expected, got := best.TrackCounts()
		return nil, apperrors.Wrap(
			apperrors.ErrMusicBrainzFailed,
			fmt.Errorf("musicbrainz: release %s returned incomplete tracklist (%d of %d tracks)", releaseID, got, expected),
		)
	}
	return best, nil
}

func trackGot(r *Release) int {
	_, got := r.TrackCounts()
	return got
}

// fetchReleaseOnce performs one lookup request and the hard validation
// (official-only, expected group). Validation failures are deterministic
// and returned unretried; tracklist completeness is fetchRelease's job.
func (c *Client) fetchReleaseOnce(ctx context.Context, releaseGroupID, releaseID string, officialOnly bool) (*Release, error) {
	q := url.Values{}
	q.Set("inc", releaseTracklistInc)
	var r Release
	if err := c.getJSON(ctx, "/release/"+releaseID, q, &r); err != nil {
		return nil, fmt.Errorf("musicbrainz: release: %w", err)
	}
	if officialOnly && r.Status != "" && !strings.EqualFold(r.Status, "official") {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("musicbrainz: release %s is not official (status %q)", releaseID, r.Status),
		)
	}
	if r.ReleaseGroup.ID != releaseGroupID {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("musicbrainz: release %s belongs to release-group %s, not %s", releaseID, r.ReleaseGroup.ID, releaseGroupID),
		)
	}
	return &r, nil
}

// fetchReleaseByGroupBrowse finds one release via the browse-by-group
// endpoint with the full tracklist inc set. Returns (nil, nil) when the
// release is not among the group's releases.
func (c *Client) fetchReleaseByGroupBrowse(ctx context.Context, releaseGroupID, releaseID string, officialOnly bool) (*Release, error) {
	releases, err := c.browseGroupReleases(ctx, releaseGroupID, officialOnly, releaseTracklistInc)
	if err != nil {
		return nil, err
	}
	for i := range releases {
		if releases[i].ID != releaseID {
			continue
		}
		r := releases[i]
		if r.ReleaseGroup.ID != "" && r.ReleaseGroup.ID != releaseGroupID {
			continue
		}
		return &r, nil
	}
	return nil, nil
}

// GetReleaseGroupByID fetches a single release group with its artist
// credits. A missing group surfaces as ErrNotFound via getJSON.
func (c *Client) GetReleaseGroupByID(ctx context.Context, id string) (*ReleaseGroup, error) {
	q := url.Values{}
	q.Set("inc", "artist-credits")
	var g ReleaseGroup
	if err := c.getJSON(ctx, "/release-group/"+id, q, &g); err != nil {
		return nil, fmt.Errorf("musicbrainz: release-group: %w", err)
	}
	return &g, nil
}
