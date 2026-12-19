package store

import (
	"context"
	"testing"

	"github.com/ppablomunoz/coda/internal/tags"
)

// TestSyncStoresTagReleaseMBIDs covers the tag evidence the Unlinked page
// uses to offer a tag-driven release switch. A failed read keeps the old
// evidence while clearing tags_read_at to force a retry.
func TestSyncStoresTagReleaseMBIDs(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{
			MBReleaseTrackID: testTrackID,
			MBReleaseGroupID: testGroupID,
			MBAlbumID:        testRelID,
		}, nil
	}
	defer func() { syncReadTags = prev }()

	f := ScannedFile{
		LibraryRoot: root, Path: root + "/tagged.mp3",
		SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3",
	}
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}

	files, total, err := st.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 20}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	if total != 1 || len(files) != 1 {
		t.Fatalf("files = %d/%d, want 1", len(files), total)
	}
	got := files[0]
	if got.MBReleaseGroupID == nil || *got.MBReleaseGroupID != testGroupID {
		t.Errorf("MBReleaseGroupID = %v, want %q", got.MBReleaseGroupID, testGroupID)
	}
	if got.MBReleaseID == nil || *got.MBReleaseID != testRelID {
		t.Errorf("MBReleaseID = %v, want %q", got.MBReleaseID, testRelID)
	}

	// A failed read on a changed file must preserve the old evidence.
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return nil, errTestRead
	}
	f.SizeBytes++
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-02 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("retry SyncLocalFiles = %v", err)
	}
	reloaded, err := st.GetFile(ctx(), got.ID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if reloaded.MBReleaseGroupID == nil || *reloaded.MBReleaseGroupID != testGroupID {
		t.Errorf("after failed read MBReleaseGroupID = %v, want %q", reloaded.MBReleaseGroupID, testGroupID)
	}
	if reloaded.MBReleaseID == nil || *reloaded.MBReleaseID != testRelID {
		t.Errorf("after failed read MBReleaseID = %v, want %q", reloaded.MBReleaseID, testRelID)
	}
}

func TestSyncIgnoresInvalidTagReleaseMBIDs(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{
			MBReleaseGroupID: "not-a-uuid",
			MBAlbumID:        "also-not-a-uuid",
		}, nil
	}
	defer func() { syncReadTags = prev }()

	f := ScannedFile{
		LibraryRoot: root, Path: root + "/bad-tags.mp3",
		SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3",
	}
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 20}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1", len(files))
	}
	if files[0].MBReleaseGroupID != nil || files[0].MBReleaseID != nil {
		t.Errorf("invalid MBIDs stored: group=%v release=%v",
			files[0].MBReleaseGroupID, files[0].MBReleaseID)
	}
}

// TestLinkUnlinkTagReleaseEvidence keeps the stored evidence in sync with
// the tags Coda writes and clears.
func TestLinkUnlinkTagReleaseEvidence(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	rootID := testRootID(t, st)
	path := root + "/song.mp3"
	id := insertFile(t, st, rootID, path, nil)

	if err := st.Link(ctx(), id, testTrackID, path, 100, 123); err != nil {
		t.Fatalf("Link = %v", err)
	}
	got, err := st.GetFile(ctx(), id, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if got.MBReleaseGroupID == nil || *got.MBReleaseGroupID != testGroupID {
		t.Errorf("after link MBReleaseGroupID = %v, want %q", got.MBReleaseGroupID, testGroupID)
	}
	if got.MBReleaseID == nil || *got.MBReleaseID != testRelID {
		t.Errorf("after link MBReleaseID = %v, want %q", got.MBReleaseID, testRelID)
	}

	if err := st.Unlink(ctx(), id); err != nil {
		t.Fatalf("Unlink = %v", err)
	}
	got, err = st.GetFile(ctx(), id, false)
	if err != nil {
		t.Fatalf("GetFile after unlink = %v", err)
	}
	if got.MBReleaseGroupID != nil || got.MBReleaseID != nil {
		t.Errorf("after unlink evidence = %v/%v, want nil",
			got.MBReleaseGroupID, got.MBReleaseID)
	}
}
