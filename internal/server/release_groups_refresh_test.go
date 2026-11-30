package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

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
