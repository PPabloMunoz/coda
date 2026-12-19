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

	q.setUnlinkedRescanProgress(3, 10, UnlinkedRescanPhaseReading)
	if got := q.UnlinkedRescanStatus(); got.Phase != UnlinkedRescanPhaseReading || got.Files != 3 || got.Total != 10 {
		t.Fatalf("progress = %+v, want reading 3/10", got)
	}
	q.setUnlinkedRescanProgress(10, 10, UnlinkedRescanPhaseLinking)
	if got := q.UnlinkedRescanStatus(); got.Phase != UnlinkedRescanPhaseLinking || got.Files != 10 {
		t.Fatalf("progress = %+v, want linking 10/10", got)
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
	if got.Files != 0 || got.Total != 0 || got.Phase != "" || got.Linked != 0 || got.FailedCount != 0 || got.FailedFiles != nil {
		t.Errorf("failed counters = %+v, want zeroed", got)
	}
}

// TestRescanUnlinkedRelinksAndReportsMissing is the targeted-rescan
// acceptance: an unlinked file whose stored tag evidence names a known track
// links without any tag re-read (settled files skip the parse); an untagged
// file stays unlinked; a row whose path is gone is counted as missing and
// kept for a full scan. A repeat run then examines the leftovers but parses
// no tags.
func TestRescanUnlinkedRelinksAndReportsMissing(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 1)
	ctx := context.Background()

	taggedPath := filepath.Join(root, "tagged.wav")
	syncTaggedWav(t, st, root, "tagged.wav", trackIDs[0])

	untaggedPath := filepath.Join(root, "untagged.wav")
	writeTestWav(t, untaggedPath)
	if err := tags.WriteTags(context.Background(), untaggedPath, tags.ToMap(&tags.Snapshot{Title: "Untagged"})); err != nil {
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
	if status.Files != 3 || status.Total != 3 {
		t.Errorf("files/total = %d/%d, want 3/3", status.Files, status.Total)
	}
	if status.TagReads != 0 {
		t.Errorf("tag reads = %d, want 0 (settled files skip the parse)", status.TagReads)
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

	// A repeat run examines the two leftovers (untagged + missing) but
	// parses no tags: the pass is incremental.
	r.rescanUnlinked(ctx)
	rerun := r.queue.UnlinkedRescanStatus()
	if rerun.State != ScanDone {
		t.Fatalf("rerun state = %q, want done", rerun.State)
	}
	if rerun.Files != 2 || rerun.Total != 2 {
		t.Errorf("rerun files/total = %d/%d, want 2/2", rerun.Files, rerun.Total)
	}
	if rerun.TagReads != 0 || rerun.Linked != 0 || rerun.Missing != 1 {
		t.Errorf("rerun reads/linked/missing = %d/%d/%d, want 0/0/1",
			rerun.TagReads, rerun.Linked, rerun.Missing)
	}
}

// TestRescanUnlinkedRereadsExternallyRetaggedFile covers the reason the
// targeted pass re-stats and syncs: a file tagged outside Coda after the
// last scan changed on disk, so its tags are re-read and the new MBID links.
func TestRescanUnlinkedRereadsExternallyRetaggedFile(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 1)
	ctx := context.Background()

	path := filepath.Join(root, "retagged.wav")
	writeTestWav(t, path)
	if err := tags.WriteTags(context.Background(), path, tags.ToMap(&tags.Snapshot{Title: "Before"})); err != nil {
		t.Fatalf("WriteTags before = %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncLocalFiles(ctx, []store.ScannedFile{{
		LibraryRoot: root, Path: path,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, "2024-01-01 00:00:00", store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}

	// Tag the file outside Coda with a longer title so the on-disk stat
	// changes even on coarse filesystems.
	if err := tags.WriteTags(context.Background(), path, tags.ToMap(&tags.Snapshot{
		Title: "Retagged with a much longer title so the file grows",
		Album: "Parallel Release", ArtistRaw: "Parallel Artist",
		TrackNumber: 1, DiscNumber: 1, MBReleaseTrackID: trackIDs[0],
	})); err != nil {
		t.Fatalf("WriteTags after = %v", err)
	}

	rows, err := st.ListUnlinkedFilesForRescan(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListUnlinkedFilesForRescan = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("unlinked rows = %d, want 1", len(rows))
	}
	fileID := rows[0].ID

	r.rescanUnlinked(ctx)

	status := r.queue.UnlinkedRescanStatus()
	if status.State != ScanDone {
		t.Fatalf("state = %q, want done", status.State)
	}
	if status.Files != 1 || status.TagReads != 1 {
		t.Errorf("files/reads = %d/%d, want 1/1 (changed file re-read)", status.Files, status.TagReads)
	}
	if status.Linked != 1 || status.Moved != 1 {
		t.Errorf("link counters = %+v, want 1 linked + 1 moved", status)
	}

	row, err := st.GetFile(ctx, fileID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if row.TrackID == nil || *row.TrackID != trackIDs[0] {
		t.Errorf("track = %v, want %q", row.TrackID, trackIDs[0])
	}
	files, err := st.ListUnlinkedFilesForRescan(ctx, 0, 10)
	if err != nil {
		t.Fatalf("ListUnlinkedFilesForRescan after = %v", err)
	}
	if len(files) != 0 {
		t.Errorf("unlinked rows after = %d, want 0 (file linked)", len(files))
	}
}
