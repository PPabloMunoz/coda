package tasks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ppablomunoz/coda/internal/config"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
)

func TestSetAutolinkWorkersClamps(t *testing.T) {
	r, _, _ := newTestRunner(t)
	if got := r.autolinkWorkersOrDefault(); got != config.DefaultAutolinkWorkers {
		t.Errorf("default workers = %d, want %d", got, config.DefaultAutolinkWorkers)
	}
	r.SetAutolinkWorkers(4)
	if got := r.autolinkWorkersOrDefault(); got != 4 {
		t.Errorf("workers = %d, want 4", got)
	}
	// Non-positive keeps the current value.
	r.SetAutolinkWorkers(0)
	if got := r.autolinkWorkersOrDefault(); got != 4 {
		t.Errorf("workers after 0 = %d, want 4 (unchanged)", got)
	}
	r.SetAutolinkWorkers(-3)
	if got := r.autolinkWorkersOrDefault(); got != 4 {
		t.Errorf("workers after -3 = %d, want 4 (unchanged)", got)
	}
	// Over the max clamps.
	r.SetAutolinkWorkers(100)
	if got := r.autolinkWorkersOrDefault(); got != config.MaxAutolinkWorkers {
		t.Errorf("workers after 100 = %d, want %d (clamped)", got, config.MaxAutolinkWorkers)
	}
}

// seedMultiTrackRelease saves one release with n tracks and returns their IDs.
func seedMultiTrackRelease(t *testing.T, st *store.Store, n int) (releaseID string, trackIDs []string) {
	t.Helper()
	artistID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	groupID := "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	releaseID = "cccccccc-dddd-4eee-8fff-111111111111"
	if err := st.CreateArtist(context.Background(), store.Artist{ID: artistID, Name: "Parallel Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	credit := []store.CreditEntry{{ArtistID: artistID, Name: "Parallel Artist", CreditedName: "Parallel Artist"}}
	tracks := make([]store.TrackParams, 0, n)
	trackIDs = make([]string, 0, n)
	for i := range n {
		id := fmt.Sprintf("dddddddd-eeee-4fff-8000-%012d", i+1)
		trackIDs = append(trackIDs, id)
		tracks = append(tracks, store.TrackParams{
			ID: id, ReleaseID: releaseID, Disc: 1, Position: i + 1, Number: fmt.Sprint(i + 1),
			Title: fmt.Sprintf("Track %d", i+1), Credit: credit,
			RecordingID: fmt.Sprintf("eeeeeeee-ffff-4000-8000-%012d", i+1),
		})
	}
	if err := st.SaveDiscography(context.Background(), []store.FullReleaseParams{{
		ID: releaseID, Title: "Parallel Release", Credit: credit,
		Group:  store.ReleaseGroupParams{ID: groupID, Title: "Parallel Group", Type: "album", Credit: credit},
		Tracks: tracks,
	}}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	return releaseID, trackIDs
}

// syncTaggedWav writes a WAV tagged with mbTrackID and syncs it into the store.
func syncTaggedWav(t *testing.T, st *store.Store, root, name, mbTrackID string) {
	t.Helper()
	path := filepath.Join(root, name)
	writeTestWav(t, path)
	if err := tags.WriteTags(context.Background(), path, tags.ToMap(&tags.Snapshot{
		Title: name, Album: "Parallel Release", ArtistRaw: "Parallel Artist",
		TrackNumber: 1, DiscNumber: 1, MBReleaseTrackID: mbTrackID,
	})); err != nil {
		t.Fatalf("WriteTags %s = %v", name, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SyncLocalFiles(context.Background(), []store.ScannedFile{{
		LibraryRoot: root, Path: path,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, "2024-01-01 00:00:00", store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles %s = %v", name, err)
	}
}

func TestAutoLinkMovesParallelLinksDistinctFiles(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 8)
	for i, id := range trackIDs {
		syncTaggedWav(t, st, root, fmt.Sprintf("song-%02d.wav", i), id)
	}
	if cands, err := st.ListAutoLinkCandidates(context.Background(), 0, 100); err != nil {
		t.Fatalf("candidates = %v", err)
	} else if len(cands) != len(trackIDs) {
		t.Fatalf("candidates = %d, want %d", len(cands), len(trackIDs))
	}

	r.SetAutolinkWorkers(4)
	stats := r.autoLinkMoves(context.Background())
	if stats.Checked != len(trackIDs) || stats.Linked != len(trackIDs) {
		t.Errorf("parallel stats = %+v, want checked=%d linked=%d", stats, len(trackIDs), len(trackIDs))
	}
	if stats.SkippedConflict != 0 {
		t.Errorf("skipped = %d, want 0 (distinct destinations)", stats.SkippedConflict)
	}
	if cands, err := st.ListAutoLinkCandidates(context.Background(), 0, 100); err != nil {
		t.Fatalf("candidates after = %v", err)
	} else if len(cands) != 0 {
		t.Errorf("candidates after link = %d, want 0", len(cands))
	}
}

func TestAutoLinkMovesParallelSameDestinationConflict(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 1)
	syncTaggedWav(t, st, root, "a.wav", trackIDs[0])
	syncTaggedWav(t, st, root, "b.wav", trackIDs[0])

	r.SetAutolinkWorkers(4)
	stats := r.autoLinkMoves(context.Background())
	if stats.Checked != 2 {
		t.Errorf("checked = %d, want 2", stats.Checked)
	}
	if stats.Linked != 1 || stats.SkippedConflict != 1 {
		t.Errorf("stats = %+v, want exactly 1 linked + 1 skipped", stats)
	}
}

func TestAutoLinkMovesParallelCancelledContext(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 2)
	for i, id := range trackIDs {
		syncTaggedWav(t, st, root, fmt.Sprintf("song-%02d.wav", i), id)
	}
	r.SetAutolinkWorkers(4)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stats := r.autoLinkMoves(ctx)
	if stats.Checked != 0 || stats.Linked != 0 {
		t.Errorf("cancelled stats = %+v, want zero work", stats)
	}
}

func TestAutoLinkMovesSerialPathStillWorks(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	_, trackIDs := seedMultiTrackRelease(t, st, 3)
	for i, id := range trackIDs {
		syncTaggedWav(t, st, root, fmt.Sprintf("song-%02d.wav", i), id)
	}
	r.SetAutolinkWorkers(1)
	stats := r.autoLinkMoves(context.Background())
	if stats.Checked != 3 || stats.Linked != 3 {
		t.Errorf("serial stats = %+v, want checked=3 linked=3", stats)
	}
}
