package artwork

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

// iTunes Search needs no key (~20 calls/min per IP) and returns album art
// with a resizable URL token. For releases it sits last in the chain: only
// CAA+Deezer misses get here, so the rate budget is rarely touched. For
// artists it sits between Deezer and Wikimedia (see fetchiTunesArtist).
// A 403 means the budget was exceeded and surfaces as an error so the
// caller retries later instead of caching a miss.

// itunesAlbumSearch is the subset of /search we read.
type itunesAlbumSearch struct {
	ResultCount int           `json:"resultCount"`
	Results     []itunesAlbum `json:"results"`
}

type itunesAlbum struct {
	ArtistName     string `json:"artistName"`
	CollectionName string `json:"collectionName"`
	ArtworkURL100  string `json:"artworkUrl100"`
	ArtworkURL600  string `json:"artworkUrl600"`
}

// fetchiTunes searches iTunes albums by artist/album and downloads the first
// exact match, upgrading artwork to 600px. No match is ErrNotFound.
func (f *Fetcher) fetchiTunes(ctx context.Context, artist, album string) (*Result, error) {
	artist = strings.TrimSpace(artist)
	album = strings.TrimSpace(album)
	if artist == "" && album == "" {
		return nil, apperrors.ErrNotFound
	}

	terms := []string{}
	if artist != "" {
		terms = append(terms, artist)
	}
	if album != "" {
		terms = append(terms, album)
	}
	q := url.Values{}
	q.Set("term", strings.Join(terms, " "))
	q.Set("entity", "album")
	q.Set("country", "US")
	q.Set("limit", "5")
	searchURL := f.itunesBase + "/search?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: build itunes request: %w", err),
		)
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", "application/json")

	resp, err := f.http.Do(req)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: itunes request: %w", err),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, apperrors.ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: itunes status %d", resp.StatusCode),
		)
	}

	// Search payloads are small; still cap the read so a rogue response
	// can't blow up memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: read itunes response: %w", err),
		)
	}
	var search itunesAlbumSearch
	if err := json.Unmarshal(raw, &search); err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: decode itunes response: %w", err),
		)
	}

	// First usable hit wins: the expected release with artwork, preferring
	// the larger rendition. Text search is fuzzy, so verify names — a
	// same-title stranger must never donate art that gets embedded into the
	// user's files.
	coverURL := ""
	wantTitle, wantArtist := normName(album), normName(artist)
	for _, a := range search.Results {
		if normName(a.CollectionName) != wantTitle {
			continue
		}
		if wantArtist != "" && normName(a.ArtistName) != wantArtist {
			continue
		}
		switch {
		case a.ArtworkURL600 != "":
			coverURL = a.ArtworkURL600
		case a.ArtworkURL100 != "":
			coverURL = a.ArtworkURL100
		}
		if coverURL != "" {
			break
		}
	}
	if coverURL == "" {
		return nil, apperrors.ErrNotFound
	}
	// Artwork URLs embed their size (…/100x100bb.jpg); ask for 600px.
	// Already-600 URLs are untouched by the replacement.
	coverURL = strings.Replace(coverURL, "100x100", "600x600", 1)

	body, _, err := f.download(ctx, coverURL, false)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return nil, apperrors.ErrNotFound
		}
		return nil, err
	}
	return f.normalizeResult(ctx, SourceiTunes, coverURL, body)
}

// fetchiTunesArtist downloads an artist photo by reusing the album search:
// iTunes artist entities carry no artwork, so the first exact artist-name
// hit with album art wins. Artist art is display-only (never embedded),
// so album art as a stand-in is acceptable here, unlike releases where a
// same-title stranger must never donate art. No match is ErrNotFound.
func (f *Fetcher) fetchiTunesArtist(ctx context.Context, name string) (*Result, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, apperrors.ErrNotFound
	}

	q := url.Values{}
	q.Set("term", name)
	q.Set("entity", "album")
	q.Set("country", "US")
	// Wider window than the release search: featuring/collaboration albums
	// ("X & Bad Bunny", "… (feat. Bad Bunny)") can fill the first results
	// for a featured artist, pushing their solo albums out of a limit=5
	// page. The exact-name check below still skips every collaboration.
	q.Set("limit", "25")
	searchURL := f.itunesBase + "/search?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, searchURL, nil)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: build itunes artist request: %w", err),
		)
	}
	req.Header.Set("User-Agent", f.ua)
	req.Header.Set("Accept", "application/json")

	resp, err := f.http.Do(req)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: itunes artist request: %w", err),
		)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return nil, apperrors.ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: itunes artist status %d", resp.StatusCode),
		)
	}

	// Search payloads are small; still cap the read so a rogue response
	// can't blow up memory.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: read itunes artist response: %w", err),
		)
	}
	var search itunesAlbumSearch
	if err := json.Unmarshal(raw, &search); err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("artwork: decode itunes artist response: %w", err),
		)
	}

	// First usable hit wins: any album by the expected artist with
	// artwork, preferring the larger rendition. Text search is fuzzy,
	// so verify the artist name — a same-name stranger must never
	// donate its art.
	coverURL := ""
	want := normName(name)
	for _, a := range search.Results {
		if normName(a.ArtistName) != want {
			continue
		}
		switch {
		case a.ArtworkURL600 != "":
			coverURL = a.ArtworkURL600
		case a.ArtworkURL100 != "":
			coverURL = a.ArtworkURL100
		}
		if coverURL != "" {
			break
		}
	}
	if coverURL == "" {
		return nil, apperrors.ErrNotFound
	}
	// Artwork URLs embed their size (…/100x100bb.jpg); ask for 600px.
	// Already-600 URLs are untouched by the replacement.
	coverURL = strings.Replace(coverURL, "100x100", "600x600", 1)

	body, _, err := f.download(ctx, coverURL, false)
	if err != nil {
		if apperrors.Is(err, apperrors.ErrNotFound) {
			return nil, apperrors.ErrNotFound
		}
		return nil, err
	}
	return f.normalizeResult(ctx, SourceiTunes, coverURL, body)
}
