package store

import (
	"testing"
)

// insertSizedFile inserts a linked local file with an explicit size;
// insertFile hardcodes 100 bytes, which cannot distinguish summed files.
func insertSizedFile(t *testing.T, st *Store, rootID int64, path string, size int64, trackID *string) {
	t.Helper()
	if _, err := st.db.Exec(
		`INSERT INTO local_files (root_id, path, size_bytes, mtime_ns, format_hint, scanned_at, track_id)
		 VALUES (?, ?, ?, 123, 'mp3', '2024-01-01 00:00:00', ?)`,
		rootID, path, size, trackID,
	); err != nil {
		t.Fatalf("insert sized file %s = %v", path, err)
	}
}

func rootIDByPath(t *testing.T, st *Store, path string) int64 {
	t.Helper()
	var id int64
	if err := st.db.QueryRow(`SELECT id FROM roots WHERE path = ?`, path).Scan(&id); err != nil {
		t.Fatalf("root id for %s = %v", path, err)
	}
	return id
}

func strPtr(s string) *string { return &s }

// seedTwoPrimaryReleases saves one track each in two primary groups
// (testGroupID, testGroupEP) for testArtistID.
func seedTwoPrimaryReleases(t *testing.T, st *Store) {
	t.Helper()
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	second := testRelease(testTrackID2, testRelID2, testGroupEP)
	second.Title = "Second Release"
	second.Group.Title = "Second Group"
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{
		testRelease(testTrackID, testRelID, testGroupID),
		second,
	}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
}

func TestGetArtistTrackStatsSizeBytes(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	seedTwoPrimaryReleases(t, st)
	rootID := rootIDByPath(t, st, root)

	// Two files on one track count both (mirrors the release-group page).
	insertSizedFile(t, st, rootID, root+"/a.mp3", 1000, strPtr(testTrackID))
	insertSizedFile(t, st, rootID, root+"/b.mp3", 500, strPtr(testTrackID))
	insertSizedFile(t, st, rootID, root+"/c.mp3", 250, strPtr(testTrackID2))

	stats, err := st.GetArtistTrackStats(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistTrackStats = %v", err)
	}
	if stats.TrackCount != 2 || stats.LinkedTrackCount != 2 {
		t.Errorf("stats = %+v, want track/linked 2/2", stats)
	}
	if stats.SizeBytes != 1750 {
		t.Errorf("size_bytes = %d, want 1750", stats.SizeBytes)
	}
}

func TestGetArtistTrackStatsSizeExcludesSkippedGroup(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	seedTwoPrimaryReleases(t, st)
	rootID := rootIDByPath(t, st, root)

	insertSizedFile(t, st, rootID, root+"/a.mp3", 1000, strPtr(testTrackID))
	insertSizedFile(t, st, rootID, root+"/c.mp3", 700, strPtr(testTrackID2))
	if _, err := st.db.Exec(`UPDATE release_groups SET active = 0 WHERE id = ?`, testGroupEP); err != nil {
		t.Fatalf("skip group = %v", err)
	}

	stats, err := st.GetArtistTrackStats(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistTrackStats = %v", err)
	}
	if stats.TrackCount != 1 || stats.LinkedTrackCount != 1 || stats.SizeBytes != 1000 {
		t.Errorf("stats = %+v, want 1/1 tracks and 1000 bytes (skipped group excluded)", stats)
	}
}

func TestGetArtistTrackStatsSizeExcludesInactiveRoot(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	st := newTestStore(t, rootA, rootB)
	seedTwoPrimaryReleases(t, st)

	insertSizedFile(t, st, rootIDByPath(t, st, rootA), rootA+"/a.mp3", 1000, strPtr(testTrackID))
	insertSizedFile(t, st, rootIDByPath(t, st, rootB), rootB+"/c.mp3", 2000, strPtr(testTrackID2))
	// Removing a root from config soft-deactivates it (see AddRootDirs).
	if _, err := st.db.Exec(`UPDATE roots SET active = 0 WHERE path = ?`, rootB); err != nil {
		t.Fatalf("deactivate root = %v", err)
	}

	stats, err := st.GetArtistTrackStats(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistTrackStats = %v", err)
	}
	if stats.TrackCount != 2 || stats.LinkedTrackCount != 1 || stats.SizeBytes != 1000 {
		t.Errorf("stats = %+v, want 2/1 tracks and 1000 bytes (inactive root hidden)", stats)
	}
}

func TestGetArtistTrackStatsSizeExcludesGuestCredit(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Main"})
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistB, Name: "Guest"})

	guest := testRelease(testTrackID, testRelID, testGroupID)
	guest.Credit = []CreditEntry{
		{ArtistID: testArtistID, Name: "Main", CreditedName: "Main"},
		{ArtistID: testArtistB, Name: "Guest", CreditedName: "Guest", JoinPhrase: " feat. "},
	}
	guest.Group.Credit = guest.Credit
	guest.Tracks[0].Credit = guest.Credit
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{guest}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	insertSizedFile(t, st, rootIDByPath(t, st, root), root+"/a.mp3", 900, strPtr(testTrackID))

	stats, err := st.GetArtistTrackStats(ctx(), testArtistB)
	if err != nil {
		t.Fatalf("GetArtistTrackStats(guest) = %v", err)
	}
	if stats.TrackCount != 0 || stats.LinkedTrackCount != 0 || stats.SizeBytes != 0 {
		t.Errorf("guest stats = %+v, want zeros (guest appearances excluded)", stats)
	}
}

func TestGetArtistTrackStatsSizeZeroWithoutLinks(t *testing.T) {
	st := newTestStore(t)
	seedTwoPrimaryReleases(t, st)

	stats, err := st.GetArtistTrackStats(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistTrackStats = %v", err)
	}
	if stats.TrackCount != 2 || stats.LinkedTrackCount != 0 || stats.SizeBytes != 0 {
		t.Errorf("stats = %+v, want 2/0 tracks and 0 bytes", stats)
	}
}
