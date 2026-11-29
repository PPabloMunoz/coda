package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
)

func TestEnqueueRescanUnlinkedDedupAndStatus(t *testing.T) {
	q := NewQueue(nil, nil)
	q.EnqueueRescanUnlinked()
	q.EnqueueRescanUnlinked()
	q.mu.Lock()
	n := 0
	for _, item := range q.items {
		if item.Key == TaskRescanUnlinked {
			n++
		}
	}
	q.mu.Unlock()
	if n != 1 {
		t.Fatalf("rescan tasks = %d, want 1", n)
	}
	if got := q.UnlinkedRescanStatus(); got.State != ScanQueued {
		t.Fatalf("state = %q, want queued", got.State)
	}

	if _, ok := q.pop(); !ok {
		t.Fatal("pop rescan task = false, want true")
	}
	q.markUnlinkedRescanRunning()
	if got := q.UnlinkedRescanStatus(); got.State != ScanRunning || got.StartedAt == nil {
		t.Fatalf("running state = %+v, want running with start time", got)
	}

	q.markUnlinkedRescanDone(UnlinkedRescanResult{
		Files: 4, TagReads: 3, Linked: 2, Moved: 1, SkippedConflict: 1,
		Missing: 1, Failed: []string{"/music/bad.mp3"},
	}, time.Second)
	got := q.UnlinkedRescanStatus()
	if got.State != ScanDone || got.Files != 4 || got.TagReads != 3 {
		t.Errorf("done status = %+v, want done 4 files / 3 reads", got)
	}
	if got.Linked != 2 || got.Moved != 1 || got.SkippedConflict != 1 || got.Missing != 1 {
		t.Errorf("done counters = %+v, want 2/1/1/1", got)
	}
	if got.FailedCount != 1 || len(got.FailedFiles) != 1 || got.FailedFiles[0] != "/music/bad.mp3" {
		t.Errorf("failed files = %d %v, want one path", got.FailedCount, got.FailedFiles)
	}

	q.markUnlinkedRescanFailed(errors.New("boom"), 500*time.Millisecond)
	got = q.UnlinkedRescanStatus()
	if got.State != ScanFailed || got.Error != "boom" {
		t.Fatalf("failed status = %+v, want failed with boom", got)
	}
	if got.Files != 0 || got.Linked != 0 || got.FailedCount != 0 || got.FailedFiles != nil {
		t.Errorf("failed counters = %+v, want zeroed", got)
	}
}

// TestRescanUnlinkedRelinksAndReportsMissing is the targeted-rescan
// acceptance: an unlinked file whose on-disk tags name a known track is
// re-read, linked, and moved; an untagged file stays unlinked; a row whose
// path is gone is counted as missing and kept for a full scan.
func TestRescanUnlinkedRelinksAndReportsMissing(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 1)
	ctx := context.Background()

	taggedPath := filepath.Join(root, "tagged.wav")
	syncTaggedWav(t, st, root, "tagged.wav", trackIDs[0])

	untaggedPath := filepath.Join(root, "untagged.wav")
	writeTestWav(t, untaggedPath)
	if err := tags.WriteTags(untaggedPath, tags.ToMap(&tags.Snapshot{Title: "Untagged"})); err != nil {
		t.Fatalf("WriteTags untagged = %v", err)
	}
	fi, err := os.Stat(untaggedPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncLocalFiles(ctx, []store.ScannedFile{{
		LibraryRoot: root, Path: untaggedPath,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, "2024-01-01 00:00:00", store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles untagged = %v", err)
	}

	missingPath := filepath.Join(root, "missing.wav")
	if _, err := st.SyncLocalFiles(ctx, []store.ScannedFile{{
		LibraryRoot: root, Path: missingPath, SizeBytes: 1, MtimeNs: 1, FormatHint: "wav",
	}}, "2024-01-01 00:00:00", store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles missing = %v", err)
	}

	rows, err := st.ListUnlinkedFilesForRescan(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListUnlinkedFilesForRescan = %v", err)
	}
	ids := make(map[string]int64, len(rows))
	for _, row := range rows {
		ids[row.Path] = row.ID
	}
	if len(ids) != 3 {
		t.Fatalf("unlinked rows = %v, want 3", ids)
	}

	r.rescanUnlinked(ctx)

	status := r.queue.UnlinkedRescanStatus()
	if status.State != ScanDone {
		t.Fatalf("state = %q, want done", status.State)
	}
	if status.Files != 3 || status.TagReads != 2 {
		t.Errorf("files/read = %d/%d, want 3/2", status.Files, status.TagReads)
	}
	if status.Linked != 1 || status.Moved != 1 || status.SkippedConflict != 0 {
		t.Errorf("link counters = %+v, want exactly 1 linked + 1 moved", status)
	}
	if status.Missing != 1 || status.FailedCount != 0 {
		t.Errorf("missing/failed = %d/%d, want 1/0", status.Missing, status.FailedCount)
	}
	if status.DurationMs <= 0 {
		t.Errorf("duration = %d, want positive", status.DurationMs)
	}

	tagged, err := st.GetFile(ctx, ids[taggedPath], false)
	if err != nil {
		t.Fatalf("GetFile tagged = %v", err)
	}
	if tagged.TrackID == nil || *tagged.TrackID != trackIDs[0] {
		t.Errorf("tagged track = %v, want %q", tagged.TrackID, trackIDs[0])
	}
	if tagged.Path == taggedPath {
		t.Error("tagged file not moved to its canonical path")
	}
	if _, err := os.Stat(tagged.Path); err != nil {
		t.Errorf("linked file at %q: %v", tagged.Path, err)
	}

	untagged, err := st.GetFile(ctx, ids[untaggedPath], false)
	if err != nil {
		t.Fatalf("GetFile untagged = %v", err)
	}
	if untagged.TrackID != nil {
		t.Errorf("untagged track = %v, want nil", untagged.TrackID)
	}

	// The missing row survives so the next full scan can prune it or pick
	// the file up at its new path.
	if _, err := st.GetFile(ctx, ids[missingPath], false); err != nil {
		t.Errorf("missing row = %v, want kept", err)
	}
}
