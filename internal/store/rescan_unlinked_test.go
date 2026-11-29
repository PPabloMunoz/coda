package store

import (
	"sync/atomic"
	"testing"

	"github.com/ppablomunoz/coda/internal/tags"
)

// TestSyncFileChunkForceTagRead guards the targeted unlinked rescan: a forced
// chunk parses tags even when size+mtime match the stored snapshot, and
// overwrites the evidence the incremental scan would have kept.
func TestSyncFileChunkForceTagRead(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	var mb atomic.Value
	mb.Store(testTrackID)
	prev := syncReadTags
	syncReadTags = func(string) (*tags.Snapshot, error) {
		return &tags.Snapshot{MBReleaseTrackID: mb.Load().(string)}, nil
	}
	defer func() { syncReadTags = prev }()

	files := []ScannedFile{
		{LibraryRoot: root, Path: root + "/a.mp3", SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3"},
		{LibraryRoot: root, Path: root + "/b.mp3", SizeBytes: 200, MtimeNs: 2000, FormatHint: "mp3"},
	}
	if _, err := st.SyncLocalFiles(ctx(), files, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("seed SyncLocalFiles = %v", err)
	}
	rootIDs, _, err := st.LoadSyncState(ctx())
	if err != nil {
		t.Fatalf("LoadSyncState = %v", err)
	}

	settled, err := st.SyncFileChunk(ctx(), files, "2024-06-02 00:00:00", rootIDs, SyncChunkOptions{})
	if err != nil {
		t.Fatalf("settled SyncFileChunk = %v", err)
	}
	if settled.TagReads != 0 || settled.Unchanged != len(files) {
		t.Errorf("settled reads=%d unchanged=%d, want 0/%d", settled.TagReads, settled.Unchanged, len(files))
	}

	changed := "aaaaaaaa-1111-4111-8111-111111111111"
	mb.Store(changed)
	forced, err := st.SyncFileChunk(ctx(), files, "2024-06-03 00:00:00", rootIDs, SyncChunkOptions{ForceTagRead: true})
	if err != nil {
		t.Fatalf("forced SyncFileChunk = %v", err)
	}
	if forced.TagReads != len(files) || forced.Unchanged != 0 {
		t.Errorf("forced reads=%d unchanged=%d, want %d/0", forced.TagReads, forced.Unchanged, len(files))
	}
	var stored string
	if err := st.db.QueryRow(
		"SELECT mb_track_id FROM local_files WHERE path = ?", files[0].Path,
	).Scan(&stored); err != nil {
		t.Fatalf("read stored mb = %v", err)
	}
	if stored != changed {
		t.Errorf("stored mb = %q, want %q (forced read overwrites evidence)", stored, changed)
	}
}

// TestListUnlinkedFilesForRescan covers the id-cursor paging the targeted
// rescan uses: only unlinked rows under active roots, ordered by id.
func TestListUnlinkedFilesForRescan(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	rootID := testRootID(t, st)

	first := insertFile(t, st, rootID, root+"/first.mp3", nil)
	second := insertFile(t, st, rootID, root+"/second.mp3", nil)
	if err := st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	linked := testTrackID
	insertFile(t, st, rootID, root+"/linked.mp3", &linked)

	page, err := st.ListUnlinkedFilesForRescan(ctx(), 0, 1)
	if err != nil {
		t.Fatalf("first page = %v", err)
	}
	if len(page) != 1 || page[0].ID != first {
		t.Fatalf("first page = %+v, want row %d", page, first)
	}
	if page[0].RootPath != root || page[0].Path != root+"/first.mp3" || page[0].FormatHint != "mp3" {
		t.Errorf("page row = %+v, want root/path/format filled", page[0])
	}

	page, err = st.ListUnlinkedFilesForRescan(ctx(), first, 10)
	if err != nil {
		t.Fatalf("second page = %v", err)
	}
	if len(page) != 1 || page[0].ID != second {
		t.Fatalf("second page = %+v, want only row %d (linked row excluded)", page, second)
	}

	if _, err := st.db.Exec("UPDATE roots SET active = 0 WHERE id = ?", rootID); err != nil {
		t.Fatalf("deactivate root = %v", err)
	}
	page, err = st.ListUnlinkedFilesForRescan(ctx(), 0, 10)
	if err != nil {
		t.Fatalf("inactive page = %v", err)
	}
	if len(page) != 0 {
		t.Errorf("inactive root page = %+v, want none", page)
	}
}

// TestListUnlinkedAutoLinkCandidatesExcludesLinked guards the scoped
// auto-link pass: only unlinked rows are candidates, even when a linked row
// carries the same stored MBID.
func TestListUnlinkedAutoLinkCandidatesExcludesLinked(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	rootID := testRootID(t, st)

	if err := st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	unlinked := insertFile(t, st, rootID, root+"/unlinked.mp3", nil)
	linkedID := testTrackID
	linked := insertFile(t, st, rootID, root+"/linked.mp3", &linkedID)
	if _, err := st.db.Exec(
		"UPDATE local_files SET mb_track_id = ? WHERE id IN (?, ?)",
		testTrackID, unlinked, linked,
	); err != nil {
		t.Fatalf("set mb evidence = %v", err)
	}

	cands, err := st.ListUnlinkedAutoLinkCandidates(ctx(), 0, 10)
	if err != nil {
		t.Fatalf("ListUnlinkedAutoLinkCandidates = %v", err)
	}
	if len(cands) != 1 || cands[0].ID != unlinked || cands[0].MbTrackID != testTrackID {
		t.Errorf("candidates = %+v, want only unlinked row %d", cands, unlinked)
	}
}
