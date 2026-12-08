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

func TestImportArtistRefreshesMetaAndURLs(t *testing.T) {
	const (
		artistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
		relID    = "33333333-4444-4555-b666-777777777777"
		groupID  = "11111111-2222-4333-8444-555555555555"
		trackID  = "55555555-6666-4777-b888-999999999999"
		recID    = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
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

	var artistInc string
	mux := http.NewServeMux()
	mux.HandleFunc("/artist/"+artistID, func(w http.ResponseWriter, r *http.Request) {
		artistInc = r.URL.Query().Get("inc")
		_ = json.NewEncoder(w).Encode(musicbrainz.Artist{
			ID: artistID, Name: "Test (renamed)",
			Relations: []musicbrainz.Relation{
				{Type: "official homepage", URL: musicbrainz.URLRef{Resource: "https://example.com/"}},
				{Type: "discogs", URL: musicbrainz.URLRef{Resource: "https://www.discogs.com/artist/1"}},
			},
		})
	})
	mux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases": []musicbrainz.Release{{
				ID: relID, Title: "Rel", Status: "Official",
				ReleaseGroup: musicbrainz.ReleaseGroup{ID: groupID, Title: "Group", PrimaryType: "Album"},
				Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
					ID: trackID, Position: 1, Number: "1", Title: "Song",
					Recording: musicbrainz.RecordingRef{ID: recID},
				}}}},
			}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mb, err := musicbrainz.New(musicbrainz.Config{UserAgent: "coda-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("mb New = %v", err)
	}

	q := NewQueue(log, st)
	r := NewRunner(st, mb, log, q, nil, "")
	q.EnqueueRefreshArtist(artistID)
	r.exec(context.Background(), Task{Key: TaskImportDiscography, ID: artistID})

	if got := q.ArtistImportStatus(artistID); got.State != ArtistImportDone {
		t.Fatalf("import state = %q, want done", got.State)
	}
	if artistInc != "url-rels" {
		t.Errorf("artist inc = %q, want url-rels", artistInc)
	}
	got, err := st.GetArtistByID(context.Background(), artistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if got.Name != "Test (renamed)" {
		t.Errorf("name = %q, want refreshed", got.Name)
	}
	if len(got.URLs) != 2 || got.URLs[0].URL != "https://example.com/" {
		t.Errorf("urls = %+v, want homepage+discogs", got.URLs)
	}
	if _, err := st.GetRelease(context.Background(), relID, false); err != nil {
		t.Errorf("release missing after import: %v", err)
	}
}

func TestImportArtistSurvivesMetaFetchFailure(t *testing.T) {
	const (
		artistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
		relID    = "33333333-4444-4555-b666-777777777777"
		groupID  = "11111111-2222-4333-8444-555555555555"
		trackID  = "55555555-6666-4777-b888-999999999999"
		recID    = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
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

	mux := http.NewServeMux()
	// Artist gone from MusicBrainz: the import must still save releases.
	mux.HandleFunc("/artist/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases": []musicbrainz.Release{{
				ID: relID, Title: "Rel", Status: "Official",
				ReleaseGroup: musicbrainz.ReleaseGroup{ID: groupID, Title: "Group", PrimaryType: "Album"},
				Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
					ID: trackID, Position: 1, Number: "1", Title: "Song",
					Recording: musicbrainz.RecordingRef{ID: recID},
				}}}},
			}},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mb, err := musicbrainz.New(musicbrainz.Config{UserAgent: "coda-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("mb New = %v", err)
	}

	q := NewQueue(log, st)
	r := NewRunner(st, mb, log, q, nil, "")
	q.EnqueueRefreshArtist(artistID)
	r.exec(context.Background(), Task{Key: TaskImportDiscography, ID: artistID})

	if got := q.ArtistImportStatus(artistID); got.State != ArtistImportDone {
		t.Fatalf("import state = %q, want done despite meta 404", got.State)
	}
	if _, err := st.GetRelease(context.Background(), relID, false); err != nil {
		t.Errorf("release missing after import: %v", err)
	}
	got, err := st.GetArtistByID(context.Background(), artistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if len(got.URLs) != 0 {
		t.Errorf("urls = %+v, want none after failed meta fetch", got.URLs)
	}
}
