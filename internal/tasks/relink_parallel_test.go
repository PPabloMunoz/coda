package tasks

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/ppablomunoz/coda/internal/tags"
)

// linkMultiTrackRelease syncs n bare WAVs and links each to its track,
// returning the file ids in track order.
func linkMultiTrackRelease(t *testing.T, r *Runner, root string, trackIDs []string) []int64 {
	t.Helper()
	ctx := context.Background()
	ids := make([]int64, 0, len(trackIDs))
	for i, tid := range trackIDs {
		id, _ := syncWavFile(t, r.st, root, fmt.Sprintf("song-%02d.wav", i))
		if _, _, err := LinkFile(ctx, r.st, r.coverDir, id, tid); err != nil {
			t.Fatalf("LinkFile %d = %v", id, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestRelinkReleaseParallelRewritesAllFiles(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	releaseID, trackIDs := seedMultiTrackRelease(t, st, 6)
	ids := linkMultiTrackRelease(t, r, root, trackIDs)
	ctx := context.Background()

	// Wipe the link tags on disk so the relink has visible work; the DB
	// links stay so force=true rewrites them back.
	for _, id := range ids {
		if err := tags.ClearTags(context.Background(), fileIDRow(t, st, id).Path); err != nil {
			t.Fatalf("ClearTags %d = %v", id, err)
		}
	}

	var mu sync.Mutex
	var progress []int
	r.SetAutolinkWorkers(4)
	stats := r.relinkRelease(ctx, releaseID, func(processed int) {
		mu.Lock()
		progress = append(progress, processed)
		mu.Unlock()
	})

	if stats.Processed != len(trackIDs) || stats.Relinked != len(trackIDs) {
		t.Errorf("stats = %+v, want processed=%d relinked=%d", stats, len(trackIDs), len(trackIDs))
	}
	if stats.Failed != 0 || stats.Skipped != 0 {
		t.Errorf("failed/skipped = %d/%d, want 0/0", stats.Failed, stats.Skipped)
	}
	for i, id := range ids {
		got, err := tags.Read(context.Background(), fileIDRow(t, st, id).Path)
		if err != nil {
			t.Fatalf("Read %d = %v", id, err)
		}
		if got.MBReleaseTrackID != trackIDs[i] {
			t.Errorf("file %d MBReleaseTrackID = %q, want %q", id, got.MBReleaseTrackID, trackIDs[i])
		}
	}
	// Progress is strictly increasing and ends at the file count.
	for i := 1; i < len(progress); i++ {
		if progress[i] <= progress[i-1] {
			t.Fatalf("progress not increasing: %v", progress)
		}
	}
	if len(progress) == 0 || progress[len(progress)-1] != len(trackIDs) {
		t.Errorf("progress = %v, want ending at %d", progress, len(trackIDs))
	}
}

func TestRelinkReleaseSerialPathStillWorks(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	releaseID, trackIDs := seedMultiTrackRelease(t, st, 3)
	ids := linkMultiTrackRelease(t, r, root, trackIDs)
	ctx := context.Background()

	for _, id := range ids {
		if err := tags.ClearTags(context.Background(), fileIDRow(t, st, id).Path); err != nil {
			t.Fatalf("ClearTags %d = %v", id, err)
		}
	}

	r.SetAutolinkWorkers(1)
	stats := r.relinkRelease(ctx, releaseID, nil)
	if stats.Processed != 3 || stats.Relinked != 3 {
		t.Errorf("serial stats = %+v, want processed=3 relinked=3", stats)
	}
}

func TestRelinkReleaseCancelledContext(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	releaseID, trackIDs := seedMultiTrackRelease(t, st, 2)
	linkMultiTrackRelease(t, r, root, trackIDs)

	r.SetAutolinkWorkers(4)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stats := r.relinkRelease(ctx, releaseID, nil)
	if stats.Processed != 0 || stats.Relinked != 0 {
		t.Errorf("cancelled stats = %+v, want zero work", stats)
	}
}
