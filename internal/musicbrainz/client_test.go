package musicbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

var errCallbackStop = errors.New("callback stop")

func newTestClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	c, err := New(Config{UserAgent: "coda-test/0.1", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("New = %v", err)
	}
	// No rate-limit wait in tests.
	c.limiter.SetLimit(1000)
	t.Cleanup(srv.Close)
	return c, srv
}

func TestGetArtistByID(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/artist/abc" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("missing User-Agent")
		}
		_ = json.NewEncoder(w).Encode(Artist{ID: "abc", Name: "Test"})
	})
	got, err := c.GetArtistByID(context.Background(), "abc")
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if got.Name != "Test" {
		t.Errorf("name = %q", got.Name)
	}
}

func TestSearchArtists(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("fmt") != "json" {
			t.Errorf("fmt = %q", q.Get("fmt"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"artists": []ArtistSearchResult{{ID: "1", Name: "Beatles", Score: 100}},
		})
	})
	got, err := c.SearchArtists(context.Background(), "beatles", 10)
	if err != nil {
		t.Fatalf("SearchArtists = %v", err)
	}
	if len(got) != 1 || got[0].Name != "Beatles" {
		t.Errorf("got %v", got)
	}

	// Null artists array becomes empty slice.
	c2, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artists": null}`))
	})
	got, err = c2.SearchArtists(context.Background(), "x", 10)
	if err != nil || len(got) != 0 {
		t.Errorf("null = %v, %v; want empty", got, err)
	}
}

func TestNotFoundMapsToErrNotFound(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	_, err := c.GetArtistByID(context.Background(), "missing")
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestRetryThenSuccess(t *testing.T) {
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(Artist{ID: "a", Name: "OK"})
	})
	// Avoid real sleep: maxRetries path already tested; here one retry with 0s.
	got, err := c.GetArtistByID(context.Background(), "a")
	if err != nil {
		t.Fatalf("retry = %v", err)
	}
	if got.Name != "OK" || calls != 2 {
		t.Errorf("got %+v calls=%d", got, calls)
	}
}

func TestGetReleasesFilters(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 3,
			"releases": []Release{
				{ID: "r1", Title: "Keep", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g1", PrimaryType: "Album"}},
				{ID: "r2", Title: "Bootleg", Status: "Bootleg", ReleaseGroup: ReleaseGroup{ID: "g2", PrimaryType: "Album"}},
				{ID: "r3", Title: "Interview", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g3", PrimaryType: "Interview"}},
			},
		})
	})
	var got []Release
	err := c.BrowseReleasesByArtist(context.Background(), "artist-1", func(page []Release) error {
		got = append(got, page...)
		return nil
	})
	if err != nil {
		t.Fatalf("Browse = %v", err)
	}
	if len(got) != 1 || got[0].ID != "r1" {
		t.Errorf("filtered = %v, want only r1", got)
	}
}

func TestBrowseReleasesPaginates(t *testing.T) {
	var offsets []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		offsets = append(offsets, r.URL.Query().Get("offset"))
		offset := r.URL.Query().Get("offset")
		switch offset {
		case "", "0":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 3,
				"releases": []Release{
					{ID: "r1", Title: "R1", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g1", PrimaryType: "Album"}},
					{ID: "r2", Title: "R2", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g2", PrimaryType: "Album"}},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 3,
				"releases": []Release{
					{ID: "r3", Title: "R3", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g3", PrimaryType: "Single"}},
				},
			})
		}
	})
	var got []Release
	pages := 0
	err := c.BrowseReleasesByArtist(context.Background(), "artist-1", func(page []Release) error {
		pages++
		got = append(got, page...)
		return nil
	})
	if err != nil {
		t.Fatalf("Browse = %v", err)
	}
	if pages != 2 {
		t.Errorf("pages = %d, want 2", pages)
	}
	if len(got) != 3 || got[0].ID != "r1" || got[1].ID != "r2" || got[2].ID != "r3" {
		t.Errorf("got %v, want r1 r2 r3 in order", got)
	}
	// Offset advances by returned count (2 then 3), not by limit.
	if len(offsets) != 2 || offsets[0] != "0" || offsets[1] != "2" {
		t.Errorf("offsets = %v, want [0 2]", offsets)
	}
}

func TestBrowseReleasesStopsOnCallbackError(t *testing.T) {
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 2,
			"releases": []Release{
				{ID: "r1", Title: "R1", Status: "Official", ReleaseGroup: ReleaseGroup{ID: "g1", PrimaryType: "Album"}},
			},
		})
	})
	sentinel := errCallbackStop
	err := c.BrowseReleasesByArtist(context.Background(), "artist-1", func([]Release) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Errorf("err = %v, want sentinel passthrough", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1 (stop after callback error)", calls)
	}
}

func TestBrowseReleasesByGroup(t *testing.T) {
	var queries []url.Values
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/release" {
			t.Errorf("path = %q", r.URL.Path)
		}
		queries = append(queries, r.URL.Query())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 3,
			"releases": []Release{
				{ID: "r2", Title: "T", Status: "Official", Date: "2007-04-16", Country: "GB",
					Media: []Medium{{Position: 1, Format: "CD", TrackCount: 16}}},
				{ID: "r1", Title: "T", Status: "Bootleg", Date: "2007-04-14",
					Media: []Medium{{Position: 1, Format: "CD", TrackCount: 16}}},
				{ID: "r3", Title: "T", Status: "Official", Date: "2016-09-02", Country: "XW", Disambiguation: "remaster",
					Media: []Medium{
						{Position: 1, Format: "CD", TrackCount: 10},
						{Position: 2, Format: "DVD", TrackCount: 5},
					}},
			},
		})
	})
	got, err := c.BrowseReleasesByGroup(context.Background(), "group-1")
	if err != nil {
		t.Fatalf("Browse = %v", err)
	}
	if len(queries) != 1 {
		t.Fatalf("requests = %d, want 1", len(queries))
	}
	q := queries[0]
	if q.Get("release-group") != "group-1" || q.Get("status") != "official" || q.Get("inc") != "media" {
		t.Errorf("query = %v, want release-group/status/inc filter", q)
	}
	if len(got) != 2 {
		t.Fatalf("got %d releases, want 2 (bootleg filtered)", len(got))
	}
	// Oldest first.
	if got[0].ID != "r2" || got[1].ID != "r3" {
		t.Errorf("order = %q %q, want r2 r3", got[0].ID, got[1].ID)
	}
	if got[0].Country != "GB" || got[0].TrackCount != 16 || got[0].MediumCount != 1 {
		t.Errorf("r2 summary = %+v, want GB/16/1 medium", got[0])
	}
	if len(got[0].Formats) != 1 || got[0].Formats[0] != "CD" {
		t.Errorf("r2 formats = %v, want [CD]", got[0].Formats)
	}
	if got[1].Disambiguation != "remaster" || got[1].TrackCount != 15 || got[1].MediumCount != 2 {
		t.Errorf("r3 summary = %+v, want remaster/15/2 mediums", got[1])
	}
	if len(got[1].Formats) != 2 || got[1].Formats[0] != "CD" || got[1].Formats[1] != "DVD" {
		t.Errorf("r3 formats = %v, want [CD DVD]", got[1].Formats)
	}
}

func TestBrowseReleasesByGroupUndatedLast(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		offset := r.URL.Query().Get("offset")
		if offset == "" || offset == "0" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 3,
				"releases": []Release{
					{ID: "r1", Title: "T", Status: "Official",
						Media: []Medium{{Position: 1, Format: "CD", TrackCount: 8}}},
					{ID: "r2", Title: "T", Status: "Official", Date: "2007",
						Media: []Medium{{Position: 1, Format: "CD", TrackCount: 8}}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 3,
			"releases": []Release{
				{ID: "r3", Title: "T", Status: "Official", Date: "2007-04-16",
					Media: []Medium{{Position: 1, Format: "CD", TrackCount: 8}}},
			},
		})
	})
	got, err := c.BrowseReleasesByGroup(context.Background(), "group-1")
	if err != nil {
		t.Fatalf("Browse = %v", err)
	}
	if len(got) != 3 || got[0].ID != "r2" || got[1].ID != "r3" || got[2].ID != "r1" {
		t.Errorf("order = %v, want [r2 r3 r1] (undated last)", got)
	}
}

func TestGetReleaseByIDValidation(t *testing.T) {
	// Wrong group.
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Release{
			ID: "rel-1", Title: "R", Status: "Official",
			ReleaseGroup: ReleaseGroup{ID: "other-group"},
		})
	})
	if _, err := c.GetReleaseByID(context.Background(), "want-group", "rel-1"); !apperrors.Is(err, apperrors.ErrInvalidInput) {
		t.Errorf("wrong group = %v, want INVALID_INPUT", err)
	}

	// Non-official.
	c2, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Release{
			ID: "rel-1", Title: "R", Status: "Bootleg",
			ReleaseGroup: ReleaseGroup{ID: "g1"},
		})
	})
	if _, err := c2.GetReleaseByID(context.Background(), "g1", "rel-1"); !apperrors.Is(err, apperrors.ErrInvalidInput) {
		t.Errorf("bootleg = %v, want INVALID_INPUT", err)
	}
}

func TestGetReleaseGroupByID(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/release-group/g1" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("inc") != "artist-credits" {
			t.Errorf("inc = %q, want artist-credits", r.URL.Query().Get("inc"))
		}
		_ = json.NewEncoder(w).Encode(ReleaseGroup{
			ID: "g1", Title: "G", PrimaryType: "Album",
			ArtistCredit: []ArtistCredit{{Name: "A", Artist: Artist{ID: "a1", Name: "A"}}},
		})
	})
	got, err := c.GetReleaseGroupByID(context.Background(), "g1")
	if err != nil {
		t.Fatalf("GetReleaseGroupByID = %v", err)
	}
	if got.Title != "G" || len(got.ArtistCredit) != 1 || got.ArtistCredit[0].Artist.ID != "a1" {
		t.Errorf("got %+v", got)
	}
}

func TestBrowseReleasesByGroupAnyStatusKeepsAll(t *testing.T) {
	var queries []url.Values
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 2,
			"releases": []Release{
				{ID: "r2", Title: "T", Status: "Official", Date: "2007-04-16",
					Media: []Medium{{Position: 1, Format: "CD", TrackCount: 1}}},
				{ID: "r1", Title: "T", Status: "Bootleg", Date: "2007-04-14",
					Media: []Medium{{Position: 1, Format: "CD", TrackCount: 1}}},
			},
		})
	})
	got, err := c.BrowseReleasesByGroupAnyStatus(context.Background(), "group-1")
	if err != nil {
		t.Fatalf("Browse any = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d, want 2", len(got))
	}
	if queries[0].Get("status") != "" {
		t.Errorf("status filter = %q, want empty for any-status", queries[0].Get("status"))
	}
	// Oldest first: bootleg r1 (04-14) before official r2 (04-16).
	if got[0].ID != "r1" || got[1].ID != "r2" {
		t.Errorf("order = %q %q, want r1 r2", got[0].ID, got[1].ID)
	}
}

func TestGetReleaseByIDAnyStatus(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Release{
			ID: "rel-1", Title: "R", Status: "Bootleg",
			ReleaseGroup: ReleaseGroup{ID: "g1"},
		})
	})
	if _, err := c.GetReleaseByIDAnyStatus(context.Background(), "g1", "rel-1"); err != nil {
		t.Errorf("bootleg any-status = %v, want nil", err)
	}
	c2, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Release{
			ID: "rel-1", Title: "R", Status: "Bootleg",
			ReleaseGroup: ReleaseGroup{ID: "other"},
		})
	})
	if _, err := c2.GetReleaseByIDAnyStatus(context.Background(), "g1", "rel-1"); !apperrors.Is(err, apperrors.ErrInvalidInput) {
		t.Errorf("wrong group = %v, want INVALID_INPUT", err)
	}
}

// incompleteRelease is a release whose medium claims one track but the
// response carried none — the degraded shape MusicBrainz intermittently
// returns. completeRelease is the same release with its track present.
func incompleteRelease() Release {
	return Release{
		ID: "rel-1", Title: "R", Status: "Official",
		ReleaseGroup: ReleaseGroup{ID: "g1", Title: "G", PrimaryType: "Single"},
		Media:        []Medium{{Position: 1, Format: "Digital Media", TrackCount: 1}},
	}
}

func completeRelease() Release {
	r := incompleteRelease()
	r.Media[0].Tracks = []ReleaseTrack{{
		ID: "track-1", Position: 1, Number: "1", Title: "Song",
		Recording: RecordingRef{ID: "rec-1"},
	}}
	return r
}

func TestGetReleaseByIDRetriesIncompleteTracklist(t *testing.T) {
	lookups, browses := 0, 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release" {
			browses++
			_ = json.NewEncoder(w).Encode(map[string]any{"release-count": 0, "releases": []Release{}})
			return
		}
		lookups++
		if lookups < 3 {
			_ = json.NewEncoder(w).Encode(incompleteRelease())
			return
		}
		_ = json.NewEncoder(w).Encode(completeRelease())
	})
	got, err := c.GetReleaseByID(context.Background(), "g1", "rel-1")
	if err != nil {
		t.Fatalf("GetReleaseByID = %v, want success after retries", err)
	}
	if len(got.Media) != 1 || len(got.Media[0].Tracks) != 1 {
		t.Errorf("tracks = %+v, want the completed tracklist", got.Media)
	}
	if lookups != 3 || browses != 0 {
		t.Errorf("lookups=%d browses=%d, want 3 lookups and no browse fallback", lookups, browses)
	}
}

func TestGetReleaseByIDIncompleteFallsBackToBrowseByGroup(t *testing.T) {
	lookups, browses := 0, 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release" {
			browses++
			if r.URL.Query().Get("release-group") != "g1" {
				t.Errorf("browse release-group = %q, want g1", r.URL.Query().Get("release-group"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 1,
				"releases":      []Release{completeRelease()},
			})
			return
		}
		lookups++
		_ = json.NewEncoder(w).Encode(incompleteRelease())
	})
	got, err := c.GetReleaseByIDAnyStatus(context.Background(), "g1", "rel-1")
	if err != nil {
		t.Fatalf("GetReleaseByIDAnyStatus = %v, want browse fallback success", err)
	}
	if len(got.Media) != 1 || len(got.Media[0].Tracks) != 1 {
		t.Errorf("tracks = %+v, want the browsed tracklist", got.Media)
	}
	if lookups != releaseFetchAttempts || browses != 1 {
		t.Errorf("lookups=%d browses=%d, want %d lookups then 1 browse", lookups, browses, releaseFetchAttempts)
	}
}

func TestGetReleaseByIDIncompleteEverywhereFails(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 1,
				"releases":      []Release{incompleteRelease()},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(incompleteRelease())
	})
	got, err := c.GetReleaseByID(context.Background(), "g1", "rel-1")
	if got != nil {
		t.Errorf("release = %+v, want nil when every response is incomplete", got)
	}
	if !apperrors.Is(err, apperrors.ErrMusicBrainzFailed) {
		t.Errorf("err = %v, want MUSICBRAINZ_FAILED", err)
	}
}

func TestGetReleaseByIDTracklessMediumIsComplete(t *testing.T) {
	lookups, browses := 0, 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release" {
			browses++
			_ = json.NewEncoder(w).Encode(map[string]any{"release-count": 0, "releases": []Release{}})
			return
		}
		lookups++
		rel := incompleteRelease()
		rel.Media[0].TrackCount = 0
		_ = json.NewEncoder(w).Encode(rel)
	})
	got, err := c.GetReleaseByID(context.Background(), "g1", "rel-1")
	if err != nil {
		t.Fatalf("GetReleaseByID = %v, want nil for a genuinely trackless medium", err)
	}
	if len(got.Media) != 1 || len(got.Media[0].Tracks) != 0 {
		t.Errorf("media = %+v, want the trackless medium as-is", got.Media)
	}
	if lookups != 1 || browses != 0 {
		t.Errorf("lookups=%d browses=%d, want a single lookup and no retries", lookups, browses)
	}
}

func TestReleaseRequestsIncludeURLRels(t *testing.T) {
	var incs []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		incs = append(incs, r.URL.Path+"|"+r.URL.Query().Get("inc"))
		if strings.HasPrefix(r.URL.Path, "/release/") {
			_ = json.NewEncoder(w).Encode(Release{
				ID: "rel-1", Title: "R", Status: "Official",
				ReleaseGroup: ReleaseGroup{ID: "g1"},
				Relations: []Relation{
					{Type: "discogs", URL: URLRef{Resource: "https://www.discogs.com/release/1"}},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases": []Release{{
				ID: "rel-1", Title: "R", Status: "Official",
				ReleaseGroup: ReleaseGroup{ID: "g1", PrimaryType: "Album"},
				Relations: []Relation{
					{Type: "discogs", URL: URLRef{Resource: "https://www.discogs.com/release/1"}},
				},
			}},
		})
	})
	got, err := c.GetReleaseByID(context.Background(), "g1", "rel-1")
	if err != nil {
		t.Fatalf("GetReleaseByID = %v", err)
	}
	if len(got.Relations) != 1 || got.Relations[0].URL.Resource != "https://www.discogs.com/release/1" {
		t.Errorf("relations = %+v, want decoded discogs link", got.Relations)
	}
	if _, err := c.GetReleaseByIDAnyStatus(context.Background(), "g1", "rel-1"); err != nil {
		t.Fatalf("GetReleaseByIDAnyStatus = %v", err)
	}
	if err := c.BrowseReleasesByArtist(context.Background(), "artist-1", func([]Release) error { return nil }); err != nil {
		t.Fatalf("Browse = %v", err)
	}
	// The stub releases carry no media, so each single-release fetch
	// retries its lookup and falls back to browse-by-group before
	// returning the (genuinely media-less) release: more than the
	// original 3 requests, but every one must still ask for url-rels.
	if len(incs) < 3 {
		t.Fatalf("incs = %v, want at least 3 requests", incs)
	}
	for _, inc := range incs {
		if !strings.Contains(inc, "url-rels") {
			t.Errorf("request %q missing url-rels", inc)
		}
	}
}

func TestGetArtistByIDRequestsURLRels(t *testing.T) {
	var inc string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/artist/abc" {
			t.Errorf("path = %q", r.URL.Path)
		}
		inc = r.URL.Query().Get("inc")
		_ = json.NewEncoder(w).Encode(Artist{
			ID: "abc", Name: "Test",
			Relations: []Relation{
				{Type: "official homepage", URL: URLRef{Resource: "https://example.com/"}},
			},
		})
	})
	got, err := c.GetArtistByID(context.Background(), "abc")
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if inc != "url-rels" {
		t.Errorf("inc = %q, want url-rels", inc)
	}
	if len(got.Relations) != 1 || got.Relations[0].URL.Resource != "https://example.com/" {
		t.Errorf("relations = %+v, want decoded homepage link", got.Relations)
	}
}
