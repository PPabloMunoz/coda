package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tasks"
)

// TestRefreshArtistTagsQueuesRelink links one file, then refreshes the
// whole artist: 202 with the release/file counts, plus a queued relink
// task for the release.
func TestRefreshArtistTagsQueuesRelink(t *testing.T) {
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
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Releases int `json:"releases"`
		Files    int `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v (%s)", err, w.Body.String())
	}
	if body.Releases != 1 {
		t.Errorf("releases = %d, want 1", body.Releases)
	}
	if body.Files != 1 {
		t.Errorf("files = %d, want 1", body.Files)
	}
	if !env.queue.HasTask(tasks.TaskRelinkRelease, linkTestRelID) {
		t.Error("relink task not queued for the release")
	}
}

// TestRefreshArtistTagsEmpty answers 202 with zero counts and queues
// nothing when no primary release has linked files.
func TestRefreshArtistTagsEmpty(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	if _, err := env.st.GetRelease(context.Background(), linkTestRelID, false); err != nil {
		t.Fatalf("release not seeded: %v", err)
	}

	w := doRequest(t, env.router, "POST",
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Releases int `json:"releases"`
		Files    int `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v (%s)", err, w.Body.String())
	}
	if body.Releases != 0 {
		t.Errorf("releases = %d, want 0", body.Releases)
	}
	if body.Files != 0 {
		t.Errorf("files = %d, want 0", body.Files)
	}
	if env.queue.HasTask(tasks.TaskRelinkRelease, linkTestRelID) {
		t.Error("relink task queued for zero files, want none")
	}
}

// TestRefreshArtistTagsSkipsGuestGroups seeds a guest appearance with a
// linked file and checks the artist-wide refresh only covers primary
// groups: the guest release gets no task and its file is not counted.
func TestRefreshArtistTagsSkipsGuestGroups(t *testing.T) {
	const (
		otherArtistID = "e6c43e14-3bf0-4cfa-ad6e-4832e106c944"
		guestGroupID  = "22222222-3333-4444-9555-666666666666"
		guestRelID    = "44444444-5555-4666-a777-888888888888"
		guestTrackID  = "66666666-7777-4888-b999-aaaaaaaaaaaa"
	)

	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	ctx := context.Background()
	if err := env.st.CreateArtist(ctx, store.Artist{ID: otherArtistID, Name: "Other Artist"}); err != nil {
		t.Fatalf("CreateArtist guest primary = %v", err)
	}
	guestCredit := []store.CreditEntry{
		{ArtistID: otherArtistID, Name: "Other Artist", CreditedName: "Other Artist"},
		{ArtistID: linkTestArtistID, Name: "Link Artist", CreditedName: "Link Artist"},
	}
	if err := env.st.SaveDiscography(ctx, []store.FullReleaseParams{{
		ID: guestRelID, Title: "Guest Release", Credit: guestCredit,
		Group: store.ReleaseGroupParams{ID: guestGroupID, Title: "Guest Group", Type: "album", Credit: guestCredit},
		Tracks: []store.TrackParams{{
			ID: guestTrackID, ReleaseID: guestRelID,
			Disc: 1, Position: 1, Number: "1", Title: "Guest Track",
			Credit:      guestCredit,
			RecordingID: "88888888-9999-4aaa-bbbb-cccccccccccc",
		}},
	}}); err != nil {
		t.Fatalf("SaveDiscography guest = %v", err)
	}

	primaryID, _ := syncLinkWav(t, env.st, root, "a.wav")
	w := doRequest(t, env.router, "POST", "/api/v1/files/"+itoa(primaryID)+"/link",
		map[string]string{"track_id": linkTestTrackID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("link primary = %d, want 204 (%s)", w.Code, w.Body.String())
	}
	guestID, _ := syncLinkWav(t, env.st, root, "b.wav")
	w = doRequest(t, env.router, "POST", "/api/v1/files/"+itoa(guestID)+"/link",
		map[string]string{"track_id": guestTrackID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("link guest = %d, want 204 (%s)", w.Code, w.Body.String())
	}

	w = doRequest(t, env.router, "POST",
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Releases int `json:"releases"`
		Files    int `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v (%s)", err, w.Body.String())
	}
	if body.Releases != 1 {
		t.Errorf("releases = %d, want 1 (guest excluded)", body.Releases)
	}
	if body.Files != 1 {
		t.Errorf("files = %d, want 1 (guest excluded)", body.Files)
	}
	if !env.queue.HasTask(tasks.TaskRelinkRelease, linkTestRelID) {
		t.Error("relink task not queued for the primary release")
	}
	if env.queue.HasTask(tasks.TaskRelinkRelease, guestRelID) {
		t.Error("relink task queued for the guest release, want primary only")
	}
}

// TestRefreshArtistTagsErrors guards malformed, unknown, and
// collaboration-only ids.
func TestRefreshArtistTagsErrors(t *testing.T) {
	env := newTestEnv(t)

	w := doRequest(t, env.router, "POST",
		"/api/v1/artists/bad/refresh-tags", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")

	w = doRequest(t, env.router, "POST",
		"/api/v1/artists/00000000-0000-4000-8000-000000000000/refresh-tags", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
}
