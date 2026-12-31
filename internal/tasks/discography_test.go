package tasks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/utils"
)

func TestArtistFromMB(t *testing.T) {
	got := ArtistFromMB(&musicbrainz.Artist{
		ID: "d5b32d03-2aaf-4baf-ba5d-3721d095b833", Name: "Test",
		SortName: "Test, The", Disambiguation: "band",
	})
	if got.ID == "" || got.Name != "Test" || got.Active != 1 || got.InLibrary != 1 {
		t.Errorf("got %+v", got)
	}
	if got.SortName == nil || *got.SortName != "Test, The" {
		t.Errorf("sort = %v", got.SortName)
	}
	// Empty optionals become nil.
	got = ArtistFromMB(&musicbrainz.Artist{ID: "x", Name: "Y"})
	if got.SortName != nil || got.Disambiguation != nil {
		t.Errorf("empty optionals should be nil: %+v", got)
	}
}

func TestMBCreditToStore(t *testing.T) {
	if out := MBCreditToStore(nil); out != nil {
		t.Errorf("nil = %v, want nil", out)
	}
	out := MBCreditToStore([]musicbrainz.ArtistCredit{{
		Name: "Credited", JoinPhrase: " & ",
		Artist: musicbrainz.Artist{ID: "id-1", Name: "Real"},
	}})
	if len(out) != 1 {
		t.Fatalf("len = %d", len(out))
	}
	if out[0].ArtistID != "id-1" || out[0].CreditedName != "Credited" || out[0].JoinPhrase != " & " {
		t.Errorf("got %+v", out[0])
	}
}

func TestFullReleaseFromMB(t *testing.T) {
	length := 200000
	r := musicbrainz.Release{
		ID: "33333333-4444-4555-b666-777777777777", Title: "Rel",
		Date: "2024-01-01", Status: "Official",
		ArtistCredit: []musicbrainz.ArtistCredit{{
			Name: "A", Artist: musicbrainz.Artist{ID: "d5b32d03-2aaf-4baf-ba5d-3721d095b833", Name: "A"},
		}},
		ReleaseGroup: musicbrainz.ReleaseGroup{
			ID: "11111111-2222-4333-8444-555555555555", Title: "Group", PrimaryType: "Album",
		},
		Media: []musicbrainz.Medium{{
			Position: 2, Tracks: []musicbrainz.ReleaseTrack{{
				ID: "55555555-6666-4777-b888-999999999999", Position: 1,
				Number: "1", Title: "Song", Length: &length,
				Recording: musicbrainz.RecordingRef{ID: "77777777-8888-4999-baaa-bbbbbbbbbbbb"},
			}},
		}},
	}
	got := FullReleaseFromMB(r)
	if got.ID != r.ID || got.Title != "Rel" {
		t.Errorf("got %+v", got)
	}
	if got.Date == nil || *got.Date != "2024-01-01" {
		t.Errorf("date = %v", got.Date)
	}
	if got.Status == nil || *got.Status != "official" {
		t.Errorf("status should be lowercased, got %v", got.Status)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Disc != 2 {
		t.Errorf("tracks = %+v", got.Tracks)
	}
	if got.Tracks[0].DurMS == nil || *got.Tracks[0].DurMS != length {
		t.Errorf("dur = %v", got.Tracks[0].DurMS)
	}

	// Nil status stays nil.
	r.Status = ""
	if got := FullReleaseFromMB(r); got.Status != nil {
		t.Errorf("empty status should be nil, got %v", got.Status)
	}
}

func TestToLowerIfNotNull(t *testing.T) {
	if out := toLowerIfNotNull(nil); out != nil {
		t.Errorf("nil = %v", out)
	}
	s := "Official"
	if out := toLowerIfNotNull(&s); out == nil || *out != "official" {
		t.Errorf("got %v", out)
	}
}

func TestFullReleaseFromMBStoreRoundTrip(t *testing.T) {
	// Mapping must produce something SaveDiscography-shaped.
	r := musicbrainz.Release{
		ID: "33333333-4444-4555-b666-777777777777", Title: "Rel",
		ReleaseGroup: musicbrainz.ReleaseGroup{
			ID: "11111111-2222-4333-8444-555555555555", Title: "G", PrimaryType: "Single",
		},
		Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{
			{ID: "55555555-6666-4777-b888-999999999999", Position: 1, Number: "1", Title: "T"},
		}}},
	}
	got := FullReleaseFromMB(r)
	if got.Group.Type != "Single" {
		t.Errorf("type = %q", got.Group.Type)
	}
}

func TestImportDiscographyPartialProgress(t *testing.T) {
	const (
		artistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
		rel1     = "33333333-4444-4555-b666-777777777777"
		group1   = "11111111-2222-4333-8444-555555555555"
		track1   = "55555555-6666-4777-b888-999999999999"
		rec1     = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
		rel2     = "44444444-5555-4666-b777-888888888888"
	)
	log := utils.NewWithWriter(io.Discard)
	st, err := store.NewStore(filepath.Join(t.TempDir(), "test.db"), nil, log)
	if err != nil {
		t.Fatalf("NewStore = %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.CreateArtist(context.Background(), store.Artist{ID: artistID, Name: "Test"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}

	mkRelease := func(id, group, track, rec, title string) musicbrainz.Release {
		return musicbrainz.Release{
			ID: id, Title: title, Status: "Official",
			ReleaseGroup: musicbrainz.ReleaseGroup{ID: group, Title: title + " Group", PrimaryType: "Album"},
			Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
				ID: track, Position: 1, Number: "1", Title: title + " Track",
				Recording: musicbrainz.RecordingRef{ID: rec},
			}}}},
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "0" || r.URL.Query().Get("offset") == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"release-count": 2,
				"releases":      []musicbrainz.Release{mkRelease(rel1, group1, track1, rec1, "First")},
			})
			return
		}
		// Second page fails fast (400, no retries): page 1 must stay saved.
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	mb, err := musicbrainz.New(musicbrainz.Config{UserAgent: "coda-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("mb New = %v", err)
	}
	q := NewQueue(log, st)
	runner := NewRunner(st, mb, log, q, nil, "")

	if err := runner.importDiscography(context.Background(), artistID); err == nil {
		t.Fatal("importDiscography = nil, want error from second page")
	}
	if _, err := st.GetRelease(context.Background(), rel1, false); err != nil {
		t.Errorf("page 1 release missing after partial import: %v", err)
	}
	if _, err := st.GetRelease(context.Background(), rel2, false); err == nil {
		t.Errorf("page 2 release present, want missing after failed page")
	}
}

const (
	incompleteArtistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
	incompleteRelID    = "33333333-4444-4555-b666-777777777777"
	incompleteGroupID  = "11111111-2222-4333-8444-555555555555"
	incompleteTrackID  = "55555555-6666-4777-b888-999999999999"
	incompleteRecID    = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
)

func incompleteHealRelease(media []musicbrainz.Medium) musicbrainz.Release {
	return musicbrainz.Release{
		ID: incompleteRelID, Title: "Song Rel", Status: "Official",
		ReleaseGroup: musicbrainz.ReleaseGroup{
			ID: incompleteGroupID, Title: "Song Rel Group", PrimaryType: "Single",
		},
		Media: media,
	}
}

func incompleteHealMediaMissing() []musicbrainz.Medium {
	return []musicbrainz.Medium{{Position: 1, TrackCount: 1}}
}

func incompleteHealMediaComplete() []musicbrainz.Medium {
	return []musicbrainz.Medium{{Position: 1, TrackCount: 1, Tracks: []musicbrainz.ReleaseTrack{{
		ID: incompleteTrackID, Position: 1, Number: "1", Title: "Song Track",
		Recording: musicbrainz.RecordingRef{ID: incompleteRecID},
	}}}}
}

func newIncompleteImportRunner(t *testing.T, handler http.HandlerFunc) (*Runner, *store.Store) {
	t.Helper()
	log := utils.NewWithWriter(io.Discard)
	st, err := store.NewStore(filepath.Join(t.TempDir(), "test.db"), nil, log)
	if err != nil {
		t.Fatalf("NewStore = %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.CreateArtist(context.Background(), store.Artist{ID: incompleteArtistID, Name: "Test"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	mb, err := musicbrainz.New(musicbrainz.Config{UserAgent: "coda-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("mb New = %v", err)
	}
	return NewRunner(st, mb, log, NewQueue(log, st), nil, ""), st
}

func incompleteBrowseResponse(w http.ResponseWriter, rel musicbrainz.Release) {
	_ = json.NewEncoder(w).Encode(map[string]any{
		"release-count": 1,
		"releases":      []musicbrainz.Release{rel},
	})
}

// TestImportDiscographyHealsIncompleteTracklist: the artist browse
// returns a release whose medium claims a track but sends none; the
// heal refetch completes it and the track lands in the DB.
func TestImportDiscographyHealsIncompleteTracklist(t *testing.T) {
	lookups := 0
	runner, st := newIncompleteImportRunner(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/release/"+incompleteRelID:
			lookups++
			if lookups == 1 {
				_ = json.NewEncoder(w).Encode(incompleteHealRelease(incompleteHealMediaMissing()))
				return
			}
			_ = json.NewEncoder(w).Encode(incompleteHealRelease(incompleteHealMediaComplete()))
		case r.URL.Query().Get("artist") != "":
			incompleteBrowseResponse(w, incompleteHealRelease(incompleteHealMediaMissing()))
		case r.URL.Query().Get("release-group") != "":
			incompleteBrowseResponse(w, incompleteHealRelease(incompleteHealMediaComplete()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	if err := runner.importDiscography(context.Background(), incompleteArtistID); err != nil {
		t.Fatalf("importDiscography = %v, want nil after heal", err)
	}
	got, err := st.GetRelease(context.Background(), incompleteRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Title != "Song Track" {
		t.Errorf("tracks = %+v, want the healed track", got.Tracks)
	}
}

// TestImportDiscographyIncompleteEverywhereSavesTrackless: when every
// MusicBrainz response is incomplete the import still succeeds (one bad
// release must not fail the page) and the release is saved trackless.
func TestImportDiscographyIncompleteEverywhereSavesTrackless(t *testing.T) {
	runner, st := newIncompleteImportRunner(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/release/"+incompleteRelID:
			_ = json.NewEncoder(w).Encode(incompleteHealRelease(incompleteHealMediaMissing()))
		case r.URL.Query().Get("artist") != "", r.URL.Query().Get("release-group") != "":
			incompleteBrowseResponse(w, incompleteHealRelease(incompleteHealMediaMissing()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	if err := runner.importDiscography(context.Background(), incompleteArtistID); err != nil {
		t.Fatalf("importDiscography = %v, want nil (trackless save, not a failed import)", err)
	}
	got, err := st.GetRelease(context.Background(), incompleteRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 0 {
		t.Errorf("tracks = %+v, want none saved", got.Tracks)
	}
}

func TestExternalURLsFromMB(t *testing.T) {
	rels := []musicbrainz.Relation{
		{Type: "discogs", URL: musicbrainz.URLRef{Resource: "https://www.discogs.com/release/1"}},
		{Type: "allmusic", URL: musicbrainz.URLRef{Resource: " https://www.allmusic.com/album/x "}},
		{Type: "discogs", URL: musicbrainz.URLRef{Resource: "https://www.discogs.com/release/1"}},
		{Type: "streaming", URL: musicbrainz.URLRef{Resource: "javascript:alert(1)"}},
		{Type: "other", URL: musicbrainz.URLRef{Resource: "/relative/path"}},
		{Type: "empty", URL: musicbrainz.URLRef{Resource: "   "}},
	}
	got := externalURLsFromMB(rels)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 (trimmed, deduped, http-only)", len(got))
	}
	if got[0].Type != "discogs" || got[0].URL != "https://www.discogs.com/release/1" {
		t.Errorf("first = %+v, want discogs link in MB order", got[0])
	}
	if got[1].Type != "allmusic" || got[1].URL != "https://www.allmusic.com/album/x" {
		t.Errorf("second = %+v, want trimmed allmusic link", got[1])
	}
	if out := externalURLsFromMB(nil); out != nil {
		t.Errorf("nil = %v, want nil", out)
	}

	// Mapping flows into the store params.
	r := musicbrainz.Release{
		ID: "33333333-4444-4555-b666-777777777777", Title: "Rel",
		ReleaseGroup: musicbrainz.ReleaseGroup{
			ID: "11111111-2222-4333-8444-555555555555", Title: "G", PrimaryType: "Album",
		},
		Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{
			{ID: "55555555-6666-4777-b888-999999999999", Position: 1, Number: "1", Title: "T"},
		}}},
		Relations: []musicbrainz.Relation{
			{Type: "discogs", URL: musicbrainz.URLRef{Resource: "https://www.discogs.com/release/1"}},
		},
	}
	if p := FullReleaseFromMB(r); len(p.URLs) != 1 || p.URLs[0].URL != "https://www.discogs.com/release/1" {
		t.Errorf("FullReleaseFromMB urls = %+v", p.URLs)
	}
}

func TestArtistFromMBMapsURLs(t *testing.T) {
	got := ArtistFromMB(&musicbrainz.Artist{
		ID: "d5b32d03-2aaf-4baf-ba5d-3721d095b833", Name: "Test",
		Relations: []musicbrainz.Relation{
			{Type: "official homepage", URL: musicbrainz.URLRef{Resource: "https://example.com/"}},
			{Type: "discogs", URL: musicbrainz.URLRef{Resource: "https://www.discogs.com/artist/1"}},
			{Type: "streaming", URL: musicbrainz.URLRef{Resource: "javascript:alert(1)"}},
		},
	})
	if len(got.URLs) != 2 {
		t.Fatalf("urls = %+v, want 2 http(s) links", got.URLs)
	}
	if got.URLs[0].Type != "official homepage" || got.URLs[0].URL != "https://example.com/" {
		t.Errorf("first = %+v, want homepage in MB order", got.URLs[0])
	}
}
