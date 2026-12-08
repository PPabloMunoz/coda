package tasks

import "time"

// refreshRun is one observable tag-refresh run: the public status plus the
// per-release file counts still pending and the finished files behind it.
// The serial queue runs one relink task at a time, so a single filesDone
// counter plus the live progress of the running release is enough to report
// Files as done + current.
type refreshRun struct {
	status    RefreshTagsStatus
	pending   map[string]int
	filesDone int
}

// refreshRunKey identifies a run by its page scope and target id.
func refreshRunKey(scope, targetID string) string {
	return scope + ":" + targetID
}

// BeginRefreshTags starts (or reuses) the observable run for a tag refresh.
// releases maps each release to refresh to its linked file count. A queued
// or running run is returned untouched with started=false so a repeated
// press neither resets progress nor duplicates work; otherwise a fresh
// queued run is recorded with started=true. An empty release map records a
// terminal done run: there is no task that could finish a queued run, and
// a queued placeholder would dedupe every later press forever.
func (q *Queue) BeginRefreshTags(scope, targetID string, releases map[string]int) (RefreshTagsStatus, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.refreshRuns == nil {
		q.refreshRuns = make(map[string]*refreshRun)
	}
	key := refreshRunKey(scope, targetID)
	if run, ok := q.refreshRuns[key]; ok &&
		(run.status.State == ScanQueued || run.status.State == ScanRunning) {
		return run.status, false
	}

	pending := make(map[string]int, len(releases))
	total := 0
	for releaseID, files := range releases {
		pending[releaseID] = files
		total += files
	}
	now := time.Now().UTC()
	if len(releases) == 0 {
		run := &refreshRun{
			status: RefreshTagsStatus{
				Scope:      scope,
				TargetID:   targetID,
				State:      ScanDone,
				QueuedAt:   &now,
				StartedAt:  &now,
				FinishedAt: &now,
			},
			pending: pending,
		}
		q.refreshRuns[key] = run
		return run.status, true
	}
	run := &refreshRun{
		status: RefreshTagsStatus{
			Scope:    scope,
			TargetID: targetID,
			State:    ScanQueued,
			QueuedAt: &now,
			Releases: len(releases),
			Total:    total,
		},
		pending: pending,
	}
	q.refreshRuns[key] = run
	return run.status, true
}

// RefreshTagsStatus returns the current refresh lifecycle for a scope and
// target, or idle when no run has started this session.
func (q *Queue) RefreshTagsStatus(scope, targetID string) RefreshTagsStatus {
	q.mu.Lock()
	defer q.mu.Unlock()

	if run, ok := q.refreshRuns[refreshRunKey(scope, targetID)]; ok {
		return run.status
	}
	return RefreshTagsStatus{Scope: scope, TargetID: targetID, State: ScanIdle}
}

// StartRelinkRelease flips every queued run waiting on releaseID to running
// with a start timestamp. Called by the runner as the task starts.
func (q *Queue) StartRelinkRelease(releaseID string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	now := time.Now().UTC()
	for _, run := range q.refreshRuns {
		if run.status.State != ScanQueued && run.status.State != ScanRunning {
			continue
		}
		if _, ok := run.pending[releaseID]; !ok {
			continue
		}
		if run.status.State == ScanQueued {
			run.status.State = ScanRunning
			run.status.StartedAt = &now
		}
	}
}

// RelinkProgress reports live file progress for the running release:
// finished files plus processed of the current release, clamped to its
// recorded count.
func (q *Queue) RelinkProgress(releaseID string, processed int) {
	q.mu.Lock()
	defer q.mu.Unlock()

	for _, run := range q.refreshRuns {
		if run.status.State != ScanRunning {
			continue
		}
		count, ok := run.pending[releaseID]
		if !ok {
			continue
		}
		if processed < 0 {
			processed = 0
		}
		if processed > count {
			processed = count
		}
		run.status.Files = run.filesDone + processed
	}
}

// foldRelinkStatsLocked accumulates one release's outcome into a run.
// Callers hold q.mu and update pending/filesDone around it.
func foldRelinkStatsLocked(run *refreshRun, stats RelinkStats) {
	run.status.Relinked += stats.Relinked
	run.status.Moved += stats.Moved
	run.status.SkippedConflict += stats.Skipped
	run.status.FailedCount += stats.Failed
}

// finishRefreshRunLocked stamps a run terminal: failed when it carries a
// task-level error, done otherwise. Callers hold q.mu with pending empty.
func finishRefreshRunLocked(run *refreshRun, now time.Time) {
	run.status.FinishedAt = &now
	if run.status.StartedAt != nil {
		run.status.DurationMs = now.Sub(*run.status.StartedAt).Milliseconds()
	} else if run.status.QueuedAt != nil {
		run.status.DurationMs = now.Sub(*run.status.QueuedAt).Milliseconds()
	}
	if run.status.Error != "" {
		run.status.State = ScanFailed
	} else {
		run.status.State = ScanDone
	}
}

// FinishRelinkRelease folds one release's outcome into every active run
// waiting on it. When a run's last release finishes it moves to done with a
// finish timestamp (or failed when an earlier release recorded a task-level
// error via FailRelinkRelease). Counts use the recorded file totals so a
// finished run always reconciles Files with Total.
func (q *Queue) FinishRelinkRelease(releaseID string, stats RelinkStats) {
	q.mu.Lock()
	defer q.mu.Unlock()

	now := time.Now().UTC()
	for _, run := range q.refreshRuns {
		if run.status.State != ScanQueued && run.status.State != ScanRunning {
			continue
		}
		count, ok := run.pending[releaseID]
		if !ok {
			continue
		}
		delete(run.pending, releaseID)
		run.filesDone += count
		run.status.Files = run.filesDone
		run.status.ReleasesDone++
		foldRelinkStatsLocked(run, stats)
		if len(run.pending) == 0 {
			finishRefreshRunLocked(run, now)
		}
	}
}

// FailRelinkRelease folds one release's partial outcome into every active
// run waiting on it and marks runs with nothing left pending as failed with
// the task-level error. Runs still waiting on other releases stay active
// with the error recorded, so the run ends failed once the rest finish.
// A task-level failure (e.g. the relink timeout) must always close the run:
// otherwise the status stays queued/running forever after its task left the
// queue and the refresh button spins over an empty queue.
func (q *Queue) FailRelinkRelease(releaseID string, stats RelinkStats, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	msg := ""
	if err != nil {
		msg = err.Error()
	}
	now := time.Now().UTC()
	for _, run := range q.refreshRuns {
		if run.status.State != ScanQueued && run.status.State != ScanRunning {
			continue
		}
		count, ok := run.pending[releaseID]
		if !ok {
			continue
		}
		delete(run.pending, releaseID)
		run.filesDone += count
		run.status.Files = run.filesDone
		run.status.ReleasesDone++
		foldRelinkStatsLocked(run, stats)
		if msg != "" {
			run.status.Error = msg
		}
		if len(run.pending) == 0 {
			finishRefreshRunLocked(run, now)
		}
	}
}
