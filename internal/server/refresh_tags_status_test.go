package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ppablomunoz/coda/internal/tasks"
)

// TestArtistRefreshTagsStatusTracksRun checks the artist status endpoint:
// idle before the first press, queued with scope/target/totals after POST,
// plus malformed and unknown ids.
func TestArtistRefreshTagsStatusTracksRun(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)

	w := doRequest(t, env.router, "GET",
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status before press = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var idle struct {
		Scope string `json:"scope"`
		State string `json:"state"`
		Total int    `json:"total"`
		Files int    `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &idle); err != nil {
		t.Fatalf("decode idle = %v (%s)", err, w.Body.String())
	}
	if idle.State != string(tasks.ScanIdle) {
		t.Errorf("state = %q, want idle", idle.State)
	}

	id, _ := syncLinkWav(t, env.st, root, "a.wav")
	w = doRequest(t, env.router, "POST", "/api/v1/files/"+itoa(id)+"/link",
		map[string]string{"track_id": linkTestTrackID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("link = %d, want 204 (%s)", w.Code, w.Body.String())
	}
	w = doRequest(t, env.router, "POST",
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("refresh-tags = %d, want 202 (%s)", w.Code, w.Body.String())
	}

	w = doRequest(t, env.router, "GET",
		"/api/v1/artists/"+linkTestArtistID+"/refresh-tags/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status after press = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var status struct {
		Scope    string `json:"scope"`
		TargetID string `json:"target_id"`
		State    string `json:"state"`
		Releases int    `json:"releases"`
		Total    int    `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status = %v (%s)", err, w.Body.String())
	}
	if status.Scope != tasks.RefreshScopeArtist || status.TargetID != linkTestArtistID {
		t.Errorf("scope/target = %q/%q, want artist/%q", status.Scope, status.TargetID, linkTestArtistID)
	}
	if status.State != string(tasks.ScanQueued) {
		t.Errorf("state = %q, want queued", status.State)
	}
	if status.Releases != 1 || status.Total != 1 {
		t.Errorf("releases/total = %d/%d, want 1/1", status.Releases, status.Total)
	}

	w = doRequest(t, env.router, "GET",
		"/api/v1/artists/bad/refresh-tags/status", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")

	w = doRequest(t, env.router, "GET",
		"/api/v1/artists/00000000-0000-4000-8000-000000000000/refresh-tags/status", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
}

// TestReleaseGroupRefreshTagsStatusTracksRun checks the group status
// endpoint: queued with scope/target after POST, and 404 when the group
// has no saved release.
func TestReleaseGroupRefreshTagsStatusTracksRun(t *testing.T) {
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

	w = doRequest(t, env.router, "GET",
		"/api/v1/release-groups/"+linkTestGroupID+"/refresh-tags/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var status struct {
		Scope    string `json:"scope"`
		TargetID string `json:"target_id"`
		State    string `json:"state"`
		Releases int    `json:"releases"`
		Total    int    `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status = %v (%s)", err, w.Body.String())
	}
	if status.Scope != tasks.RefreshScopeReleaseGroup || status.TargetID != linkTestGroupID {
		t.Errorf("scope/target = %q/%q, want release_group/%q",
			status.Scope, status.TargetID, linkTestGroupID)
	}
	if status.State != string(tasks.ScanQueued) {
		t.Errorf("state = %q, want queued", status.State)
	}
	if status.Releases != 1 || status.Total != 1 {
		t.Errorf("releases/total = %d/%d, want 1/1", status.Releases, status.Total)
	}

	w = doRequest(t, env.router, "GET",
		"/api/v1/release-groups/bad/refresh-tags/status", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")
}

// TestRefreshTagsStatusMissingRelease answers 404 when the group has no
// saved release to refresh.
func TestRefreshTagsStatusMissingRelease(t *testing.T) {
	env := newTestEnv(t)

	w := doRequest(t, env.router, "GET",
		"/api/v1/release-groups/00000000-0000-4000-8000-000000000000/refresh-tags/status", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
}
