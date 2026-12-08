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
	releases, err := c.browseGroupReleases(ctx, groupID, true)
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
	releases, err := c.browseGroupReleases(ctx, groupID, false)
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
func (c *Client) browseGroupReleases(ctx context.Context, groupID string, officialOnly bool) ([]Release, error) {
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
		q.Set("inc", "media")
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

// GetReleaseByID fetches a single release with its parent release-group and
// tracklist. It only accepts official releases and hard-fails when the
// release does not belong to the expected release group.
func (c *Client) GetReleaseByID(ctx context.Context, releaseGroupID, releaseID string) (*Release, error) {
	q := url.Values{}
	q.Set("inc", "release-groups+recordings+artist-credits+media+url-rels")
	var r Release
	if err := c.getJSON(ctx, "/release/"+releaseID, q, &r); err != nil {
		return nil, fmt.Errorf("musicbrainz: release: %w", err)
	}
	if r.Status != "" && !strings.EqualFold(r.Status, "official") {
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

// GetReleaseByIDAnyStatus fetches a single release with its parent
// release-group and tracklist regardless of status. It still hard-fails
// when the release does not belong to the expected release group.
func (c *Client) GetReleaseByIDAnyStatus(ctx context.Context, releaseGroupID, releaseID string) (*Release, error) {
	q := url.Values{}
	q.Set("inc", "release-groups+recordings+artist-credits+media+url-rels")
	var r Release
	if err := c.getJSON(ctx, "/release/"+releaseID, q, &r); err != nil {
		return nil, fmt.Errorf("musicbrainz: release: %w", err)
	}
	if r.ReleaseGroup.ID != releaseGroupID {
		return nil, apperrors.Wrap(
			apperrors.ErrInvalidInput,
			fmt.Errorf("musicbrainz: release %s belongs to release-group %s, not %s", releaseID, r.ReleaseGroup.ID, releaseGroupID),
		)
	}
	return &r, nil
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
