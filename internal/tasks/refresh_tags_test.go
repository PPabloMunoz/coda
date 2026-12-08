package tasks

import (
	"errors"
	"testing"
)

// TestBeginRefreshTagsStartsRun records a fresh queued run with totals and
// refuses to reset it while it is active.
func TestBeginRefreshTagsStartsRun(t *testing.T) {
	q := NewQueue(nil, nil)
	releases := map[string]int{"rel-a": 2, "rel-b": 3}

	status, started := q.BeginRefreshTags(RefreshScopeArtist, "artist-1", releases)
	if !started {
		t.Fatal("started = false, want true for a fresh run")
	}
	if status.State != ScanQueued {
		t.Errorf("state = %q, want queued", status.State)
	}
	if status.Scope != RefreshScopeArtist || status.TargetID != "artist-1" {
		t.Errorf("scope/target = %q/%q, want artist/artist-1", status.Scope, status.TargetID)
	}
	if status.Releases != 2 || status.Total != 5 {
		t.Errorf("releases/total = %d/%d, want 2/5", status.Releases, status.Total)
	}
	if status.QueuedAt == nil {
		t.Error("queued_at is nil, want a timestamp")
	}

	again, started := q.BeginRefreshTags(RefreshScopeArtist, "artist-1", releases)
	if started {
		t.Error("started = true, want false while the run is queued")
	}
	if again.Total != 5 {
		t.Errorf("repeat total = %d, want 5 (run untouched)", again.Total)
	}
}

// TestRefreshRunLifecycle walks a two-release run to done: start flips to
// running, progress reports done + current, and each finish folds counts
// until the last release completes the run.
func TestRefreshRunLifecycle(t *testing.T) {
	q := NewQueue(nil, nil)
	q.BeginRefreshTags(RefreshScopeReleaseGroup, "group-1", map[string]int{"rel-a": 2, "rel-b": 1})

	q.StartRelinkRelease("rel-a")
	status := q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1")
	if status.State != ScanRunning {
		t.Fatalf("state = %q, want running after first task starts", status.State)
	}
	if status.StartedAt == nil {
		t.Fatal("started_at is nil, want a timestamp")
	}

	q.RelinkProgress("rel-a", 1)
	if got := q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1").Files; got != 1 {
		t.Errorf("files = %d, want 1 during first release", got)
	}

	q.FinishRelinkRelease("rel-a", RelinkStats{Processed: 2, Relinked: 2, Moved: 1})
	status = q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1")
	if status.State != ScanRunning {
		t.Errorf("state = %q, want running with one release left", status.State)
	}
	if status.ReleasesDone != 1 || status.Files != 2 {
		t.Errorf("releases_done/files = %d/%d, want 1/2", status.ReleasesDone, status.Files)
	}
	if status.Relinked != 2 || status.Moved != 1 {
		t.Errorf("relinked/moved = %d/%d, want 2/1", status.Relinked, status.Moved)
	}

	q.StartRelinkRelease("rel-b")
	q.RelinkProgress("rel-b", 5)
	status = q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1")
	if status.Files != 3 {
		t.Errorf("files = %d, want 3 (progress clamped to recorded count)", status.Files)
	}

	q.FinishRelinkRelease("rel-b", RelinkStats{Processed: 1, Relinked: 1, Skipped: 1})
	status = q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1")
	if status.State != ScanDone {
		t.Errorf("state = %q, want done after the last release", status.State)
	}
	if status.Files != 3 || status.Total != 3 {
		t.Errorf("files/total = %d/%d, want 3/3 (reconciled)", status.Files, status.Total)
	}
	if status.ReleasesDone != 2 || status.Relinked != 3 || status.SkippedConflict != 1 {
		t.Errorf("done/releases_done=%d relinked=%d skipped=%d, want 2/3/1",
			status.ReleasesDone, status.Relinked, status.SkippedConflict)
	}
	if status.FinishedAt == nil {
		t.Error("finished_at is nil, want a timestamp")
	}
}

// TestRefreshTagsStatusIdle reports idle for targets with no run, and a
// finished run restarts fresh on the next press.
func TestRefreshTagsStatusIdle(t *testing.T) {
	q := NewQueue(nil, nil)
	status := q.RefreshTagsStatus(RefreshScopeArtist, "nobody")
	if status.State != ScanIdle {
		t.Errorf("state = %q, want idle", status.State)
	}

	q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 1})
	q.StartRelinkRelease("rel-a")
	q.FinishRelinkRelease("rel-a", RelinkStats{Processed: 1, Relinked: 1})
	if got := q.RefreshTagsStatus(RefreshScopeArtist, "artist-1").State; got != ScanDone {
		t.Fatalf("state = %q, want done", got)
	}

	restarted, started := q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 1})
	if !started {
		t.Error("started = false, want true for a press after done")
	}
	if restarted.State != ScanQueued || restarted.ReleasesDone != 0 || restarted.Files != 0 {
		t.Errorf("restarted = %+v, want fresh queued run", restarted)
	}
}

// TestRefreshRunsAreIndependent keeps two overlapping runs (artist + group
// sharing a release) from disturbing each other.
func TestRefreshRunsAreIndependent(t *testing.T) {
	q := NewQueue(nil, nil)
	q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 2, "rel-b": 1})
	q.BeginRefreshTags(RefreshScopeReleaseGroup, "group-1", map[string]int{"rel-b": 1})

	q.StartRelinkRelease("rel-b")
	q.FinishRelinkRelease("rel-b", RelinkStats{Processed: 1, Relinked: 1})

	if got := q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1").State; got != ScanDone {
		t.Errorf("group state = %q, want done", got)
	}
	artist := q.RefreshTagsStatus(RefreshScopeArtist, "artist-1")
	if artist.State != ScanQueued && artist.State != ScanRunning {
		t.Errorf("artist state = %q, want still active", artist.State)
	}
	if artist.ReleasesDone != 1 || artist.Files != 1 {
		t.Errorf("artist releases_done/files = %d/%d, want 1/1", artist.ReleasesDone, artist.Files)
	}
}

// TestBeginRefreshTagsEmptyIsDone records a terminal done run for an empty
// release map: there is no task that could finish a queued run, so a queued
// placeholder would dedupe every later press forever.
func TestBeginRefreshTagsEmptyIsDone(t *testing.T) {
	q := NewQueue(nil, nil)
	status, started := q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{})
	if !started {
		t.Fatal("started = false, want true for the first press")
	}
	if status.State != ScanDone {
		t.Errorf("state = %q, want done for an empty run", status.State)
	}
	if status.Releases != 0 || status.Total != 0 || status.Files != 0 {
		t.Errorf("releases/total/files = %d/%d/%d, want 0/0/0",
			status.Releases, status.Total, status.Files)
	}
	if status.FinishedAt == nil {
		t.Error("finished_at is nil, want a timestamp")
	}

	restarted, started := q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 1})
	if !started {
		t.Error("started = false, want true for a press after the empty run")
	}
	if restarted.State != ScanQueued || restarted.Total != 1 {
		t.Errorf("restarted = %+v, want fresh queued run", restarted)
	}
}

// TestFailRelinkReleaseMarksFailed closes a single-release run as failed
// with the task-level error instead of leaving it running forever.
func TestFailRelinkReleaseMarksFailed(t *testing.T) {
	q := NewQueue(nil, nil)
	q.BeginRefreshTags(RefreshScopeReleaseGroup, "group-1", map[string]int{"rel-a": 2})
	q.StartRelinkRelease("rel-a")

	q.FailRelinkRelease("rel-a", RelinkStats{Processed: 1, Relinked: 1}, errors.New("timed out"))
	status := q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1")
	if status.State != ScanFailed {
		t.Fatalf("state = %q, want failed", status.State)
	}
	if status.Error == "" {
		t.Error("error is empty, want the timeout message")
	}
	if status.Files != 2 || status.Total != 2 {
		t.Errorf("files/total = %d/%d, want 2/2 (reconciled)", status.Files, status.Total)
	}
	if status.Relinked != 1 {
		t.Errorf("relinked = %d, want 1 (partial stats folded)", status.Relinked)
	}
	if status.FinishedAt == nil {
		t.Error("finished_at is nil, want a timestamp")
	}

	restarted, started := q.BeginRefreshTags(RefreshScopeReleaseGroup, "group-1", map[string]int{"rel-a": 2})
	if !started {
		t.Error("started = false, want true for a press after failure")
	}
	if restarted.State != ScanQueued || restarted.Error != "" {
		t.Errorf("restarted = %+v, want fresh queued run without error", restarted)
	}
}

// TestFailRelinkReleasePartialKeepsRunningThenFails keeps a multi-release
// run active after one release fails and ends it failed once the rest
// finish, so partial progress still reports while the failure survives.
func TestFailRelinkReleasePartialKeepsRunningThenFails(t *testing.T) {
	q := NewQueue(nil, nil)
	q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 2, "rel-b": 1})
	q.StartRelinkRelease("rel-a")

	q.FailRelinkRelease("rel-a", RelinkStats{Processed: 2, Relinked: 1}, errors.New("timed out"))
	status := q.RefreshTagsStatus(RefreshScopeArtist, "artist-1")
	if status.State != ScanRunning {
		t.Fatalf("state = %q, want running with one release left", status.State)
	}
	if status.Error == "" {
		t.Fatal("error is empty, want the timeout message recorded")
	}
	if status.ReleasesDone != 1 || status.Files != 2 {
		t.Fatalf("releases_done/files = %d/%d, want 1/2", status.ReleasesDone, status.Files)
	}

	q.StartRelinkRelease("rel-b")
	q.FinishRelinkRelease("rel-b", RelinkStats{Processed: 1, Relinked: 1})
	status = q.RefreshTagsStatus(RefreshScopeArtist, "artist-1")
	if status.State != ScanFailed {
		t.Errorf("state = %q, want failed after finishing with a recorded error", status.State)
	}
	if status.Error == "" {
		t.Error("error is empty, want the timeout message to survive")
	}
	if status.Files != 3 || status.Total != 3 {
		t.Errorf("files/total = %d/%d, want 3/3 (reconciled)", status.Files, status.Total)
	}
}

// TestFailRelinkReleaseIsIndependent fails only the runs waiting on the
// release: a group run ends failed while the overlapping artist run stays
// active until its remaining release finishes (as failed, carrying the
// recorded error).
func TestFailRelinkReleaseIsIndependent(t *testing.T) {
	q := NewQueue(nil, nil)
	q.BeginRefreshTags(RefreshScopeArtist, "artist-1", map[string]int{"rel-a": 2, "rel-b": 1})
	q.BeginRefreshTags(RefreshScopeReleaseGroup, "group-1", map[string]int{"rel-b": 1})

	q.StartRelinkRelease("rel-b")
	q.FailRelinkRelease("rel-b", RelinkStats{Processed: 1}, errors.New("timed out"))

	if got := q.RefreshTagsStatus(RefreshScopeReleaseGroup, "group-1").State; got != ScanFailed {
		t.Errorf("group state = %q, want failed", got)
	}
	artist := q.RefreshTagsStatus(RefreshScopeArtist, "artist-1")
	if artist.State != ScanQueued && artist.State != ScanRunning {
		t.Fatalf("artist state = %q, want still active", artist.State)
	}
	if artist.ReleasesDone != 1 || artist.Files != 1 {
		t.Fatalf("artist releases_done/files = %d/%d, want 1/1", artist.ReleasesDone, artist.Files)
	}

	q.StartRelinkRelease("rel-a")
	q.FinishRelinkRelease("rel-a", RelinkStats{Processed: 2, Relinked: 2})
	artist = q.RefreshTagsStatus(RefreshScopeArtist, "artist-1")
	if artist.State != ScanFailed {
		t.Errorf("artist state = %q, want failed after finishing with a recorded error", artist.State)
	}
}
