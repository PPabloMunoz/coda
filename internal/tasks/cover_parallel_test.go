package tasks

import (
	"bytes"
	"context"
	"testing"

	"go.senan.xyz/taglib"

	"github.com/ppablomunoz/coda/internal/artwork"
)

func TestEmbedReleaseCoverParallelTouchesAllFiles(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	releaseID, trackIDs := seedMultiTrackRelease(t, st, 4)
	linkMultiTrackRelease(t, r, root, trackIDs)
	ctx := context.Background()

	coverArt := testJPEG(t, 21)
	if err := SaveCover(ctx, st, r.coverDir, releaseID, &artwork.Result{
		Bytes: coverArt, MIME: "image/jpeg", Source: artwork.SourceUpload,
	}); err != nil {
		t.Fatalf("SaveCover = %v", err)
	}

	r.SetAutolinkWorkers(4)
	r.embedReleaseCover(ctx, releaseID)

	files, err := st.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		t.Fatalf("ListFilesByRelease = %v", err)
	}
	if len(files) != len(trackIDs) {
		t.Fatalf("files = %d, want %d", len(files), len(trackIDs))
	}
	for _, f := range files {
		got, err := taglib.ReadImage(f.Path)
		if err != nil {
			t.Fatalf("ReadImage %d = %v", f.ID, err)
		}
		if !bytes.Equal(got, coverArt) {
			t.Errorf("file %d embedded bytes differ (%d vs %d bytes)", f.ID, len(got), len(coverArt))
		}
	}
}

func TestClearReleaseCoverParallelClearsAllFiles(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	releaseID, trackIDs := seedMultiTrackRelease(t, st, 4)
	linkMultiTrackRelease(t, r, root, trackIDs)
	ctx := context.Background()

	coverArt := testJPEG(t, 22)
	if err := SaveCover(ctx, st, r.coverDir, releaseID, &artwork.Result{
		Bytes: coverArt, MIME: "image/jpeg", Source: artwork.SourceUpload,
	}); err != nil {
		t.Fatalf("SaveCover = %v", err)
	}
	r.SetAutolinkWorkers(4)
	r.embedReleaseCover(ctx, releaseID)

	if err := st.MarkCoverRemoved(ctx, releaseID); err != nil {
		t.Fatalf("MarkCoverRemoved = %v", err)
	}
	r.clearReleaseCover(ctx, releaseID)

	files, err := st.ListFilesByRelease(ctx, releaseID)
	if err != nil {
		t.Fatalf("ListFilesByRelease = %v", err)
	}
	for _, f := range files {
		got, err := taglib.ReadImage(f.Path)
		if err != nil {
			t.Fatalf("ReadImage %d = %v", f.ID, err)
		}
		if len(got) != 0 {
			t.Errorf("file %d embedded bytes after clear = %d, want 0", f.ID, len(got))
		}
	}
	// The tombstone survives the file wipe so GETs stay 404.
	if row, err := st.GetCover(ctx, releaseID); err != nil || !row.Removed {
		t.Errorf("tombstone after clear = %+v, %v; want kept", row, err)
	}
}

func TestEmbedReleaseCoverCancelledContext(t *testing.T) {
	root := t.TempDir()
	r, _ := newEmbedRunner(t, root)
	r.SetAutolinkWorkers(4)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// Unknown release with a canceled context: no work, no panic.
	r.embedReleaseCover(ctx, "00000000-0000-4000-8000-000000000000")
	r.clearReleaseCover(ctx, "00000000-0000-4000-8000-000000000000")
}
