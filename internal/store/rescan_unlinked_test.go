package store

import (
	"testing"
)

// TestCountUnlinkedFilesForRescan covers the upfront count the targeted
// rescan reports progress against: unlinked rows under active roots only.
func TestCountUnlinkedFilesForRescan(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	rootID := testRootID(t, st)

	insertFile(t, st, rootID, root+"/first.mp3", nil)
	insertFile(t, st, rootID, root+"/second.mp3", nil)
	linked := testTrackID
	insertFile(t, st, rootID, root+"/linked.mp3", &linked)

	total, err := st.CountUnlinkedFilesForRescan(ctx())
	if err != nil {
		t.Fatalf("CountUnlinkedFilesForRescan = %v", err)
	}
	if total != 2 {
		t.Errorf("total = %d, want 2 (linked row excluded)", total)
	}

	if _, err := st.db.Exec("UPDATE roots SET active = 0 WHERE id = ?", rootID); err != nil {
		t.Fatalf("deactivate root = %v", err)
	}
	total, err = st.CountUnlinkedFilesForRescan(ctx())
	if err != nil {
		t.Fatalf("CountUnlinkedFilesForRescan inactive = %v", err)
	}
	if total != 0 {
		t.Errorf("inactive total = %d, want 0", total)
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
