package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/tasks"
)

// TestRefreshReleaseGroupTagsQueuesRelink links one file, then refreshes the
// whole group: 202 with the release id and file count, plus a queued
// relink task for the release.
func TestRefreshReleaseGroupTagsQueuesRelink(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	id, _ := syncLinkWav(t, env.st, root, "a.wav")

	w := doRequest(t, env.router, "POST", "/api/v1/files/"+itoa(id)+"/link",
		map[string]string{"track_id": linkTestTrackID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("link = %d, want 204 (%s)", w.Code, w.Body.String())
	}

	w = doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		ReleaseID string `json:"release_id"`
		Files     int    `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v (%s)", err, w.Body.String())
	}
	if body.ReleaseID != linkTestRelID {
		t.Errorf("release_id = %q, want %q", body.ReleaseID, linkTestRelID)
	}
	if body.Files != 1 {
		t.Errorf("files = %d, want 1", body.Files)
	}
	if !env.queue.HasTask(tasks.TaskRelinkRelease, linkTestRelID) {
		t.Error("relink task not queued for the release")
	}
}

// TestRefreshReleaseGroupTagsEmpty answers 202 with zero files and queues
// nothing when the release has no linked files.
func TestRefreshReleaseGroupTagsEmpty(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	if _, err := env.st.GetRelease(context.Background(), linkTestRelID, false); err != nil {
		t.Fatalf("release not seeded: %v", err)
	}

	w := doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		ReleaseID string `json:"release_id"`
		Files     int    `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v (%s)", err, w.Body.String())
	}
	if body.Files != 0 {
		t.Errorf("files = %d, want 0", body.Files)
	}
	if env.queue.HasTask(tasks.TaskRelinkRelease, linkTestRelID) {
		t.Error("relink task queued for zero files, want none")
	}
}

// TestRefreshReleaseGroupUpdatesTracks re-fetches the saved release from
// MusicBrainz and upserts it: a renamed track in the stub response lands
// in the DB and the handler answers 200 with the group.
func TestRefreshReleaseGroupUpdatesTracks(t *testing.T) {
	env := newTestEnv(t)
	seedLinkRelease(t, env.st)

	env.mbMux.HandleFunc("/release/"+linkTestRelID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Release{
			ID: linkTestRelID, Title: "Link Release", Status: "Official",
			ReleaseGroup: musicbrainz.ReleaseGroup{
				ID: linkTestGroupID, Title: "Link Group", PrimaryType: "Album",
			},
			Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
				ID: linkTestTrackID, Position: 1, Number: "1", Title: "Renamed Track",
				Recording: musicbrainz.RecordingRef{ID: "77777777-8888-4999-baaa-bbbbbbbbbbbb"},
			}}}},
		})
	})

	w := doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh = %d, want 200 (%s)", w.Code, w.Body.String())
	}

	got, err := env.st.GetRelease(context.Background(), linkTestRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Title != "Renamed Track" {
		t.Errorf("tracks = %+v, want one renamed track", got.Tracks)
	}
}

// TestRefreshReleaseGroupErrors guards malformed/unknown ids and leaves
// the stored data untouched when MusicBrainz fails.
func TestRefreshReleaseGroupErrors(t *testing.T) {
	env := newTestEnv(t)

	w := doRequest(t, env.router, "POST", "/api/v1/release-groups/bad/refresh", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")

	w = doRequest(t, env.router, "POST",
		"/api/v1/release-groups/00000000-0000-4000-8000-000000000000/refresh", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")

	seedLinkRelease(t, env.st)
	env.mbMux.HandleFunc("/release/"+linkTestRelID, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	w = doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh", nil)
	assertAPIError(t, w, http.StatusBadGateway, "MUSICBRAINZ_FAILED")

	got, err := env.st.GetRelease(context.Background(), linkTestRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Title != "Link Track" {
		t.Errorf("tracks after MB failure = %+v, want untouched seed track", got.Tracks)
	}
}

// incompleteRefreshRelease is a release whose medium claims one track
// but the response carried none — the degraded shape MusicBrainz
// intermittently returns and the refresh must not silently save.
func incompleteRefreshRelease() musicbrainz.Release {
	return musicbrainz.Release{
		ID: linkTestRelID, Title: "Link Release", Status: "Official",
		ReleaseGroup: musicbrainz.ReleaseGroup{
			ID: linkTestGroupID, Title: "Link Group", PrimaryType: "Album",
		},
		Media: []musicbrainz.Medium{{Position: 1, Format: "Digital Media", TrackCount: 1}},
	}
}

func completeRefreshRelease() musicbrainz.Release {
	r := incompleteRefreshRelease()
	r.Media[0].Tracks = []musicbrainz.ReleaseTrack{{
		ID: linkTestTrackID, Position: 1, Number: "1", Title: "Renamed Track",
		Recording: musicbrainz.RecordingRef{ID: "77777777-8888-4999-baaa-bbbbbbbbbbbb"},
	}}
	return r
}

// TestRefreshReleaseGroupHealsIncompleteTracklist: the single-release
// lookup keeps returning a medium that claims a track but sends none;
// the browse-by-group fallback completes it and the track lands.
func TestRefreshReleaseGroupHealsIncompleteTracklist(t *testing.T) {
	env := newTestEnv(t)
	seedLinkRelease(t, env.st)

	env.mbMux.HandleFunc("/release/"+linkTestRelID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(incompleteRefreshRelease())
	})
	env.mbMux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases":      []musicbrainz.Release{completeRefreshRelease()},
		})
	})

	w := doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh = %d, want 200 (%s)", w.Code, w.Body.String())
	}

	got, err := env.st.GetRelease(context.Background(), linkTestRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Title != "Renamed Track" {
		t.Errorf("tracks = %+v, want the healed track", got.Tracks)
	}
}

// TestRefreshReleaseGroupIncompleteEverywhereFails: when neither the
// lookup nor the browse fallback yields the claimed track, the refresh
// answers 502 and leaves the stored tracks untouched.
func TestRefreshReleaseGroupIncompleteEverywhereFails(t *testing.T) {
	env := newTestEnv(t)
	seedLinkRelease(t, env.st)

	env.mbMux.HandleFunc("/release/"+linkTestRelID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(incompleteRefreshRelease())
	})
	env.mbMux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases":      []musicbrainz.Release{incompleteRefreshRelease()},
		})
	})

	w := doRequest(t, env.router, "POST",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh", nil)
	assertAPIError(t, w, http.StatusBadGateway, "MUSICBRAINZ_FAILED")

	got, err := env.st.GetRelease(context.Background(), linkTestRelID, false)
	if err != nil {
		t.Fatalf("GetRelease = %v", err)
	}
	if len(got.Tracks) != 1 || got.Tracks[0].Title != "Link Track" {
		t.Errorf("tracks after incomplete responses = %+v, want untouched seed track", got.Tracks)
	}
}

// TestRefreshReleaseGroupTagsErrors guards malformed and unknown ids.
func TestRefreshReleaseGroupTagsErrors(t *testing.T) {
	env := newTestEnv(t)

	w := doRequest(t, env.router, "POST",
		"/api/v1/release-groups/bad/refresh-tags", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")

	w = doRequest(t, env.router, "POST",
		"/api/v1/release-groups/00000000-0000-4000-8000-000000000000/refresh-tags", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
}
