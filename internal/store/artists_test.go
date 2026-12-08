package store

import (
	"path/filepath"
	"testing"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

func TestAddRootDirs(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st := newStoreAt(t, dbPath, root)
	if got := st.RootPaths(); len(got) != 1 || got[0] != root {
		t.Fatalf("RootPaths = %v, want [%q]", got, root)
	}
	var active int
	if err := st.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, root).Scan(&active); err != nil {
		t.Fatalf("query root = %v", err)
	}
	if active != 1 {
		t.Errorf("active = %d, want 1", active)
	}

	// Reopen same DB with no roots: row stays but is deactivated.
	st2 := newStoreAt(t, dbPath)
	var active2 int
	if err := st2.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, root).Scan(&active2); err != nil {
		t.Fatalf("query root after empty = %v", err)
	}
	if active2 != 0 {
		t.Errorf("active after empty = %d, want 0", active2)
	}
}

func TestAddRootDirsReplaces(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	_ = newStoreAt(t, dbPath, rootA)
	st2 := newStoreAt(t, dbPath, rootB)

	// The removed root is soft-deactivated, keeping its rows and links
	// for a future re-add.
	var active int
	if err := st2.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, rootA).Scan(&active); err != nil {
		t.Fatalf("query old root = %v", err)
	}
	if active != 0 {
		t.Errorf("old root active = %d, want 0 (soft-deactivated)", active)
	}
	if err := st2.db.QueryRow(`SELECT active FROM roots WHERE path = ?`, rootB).Scan(&active); err != nil {
		t.Fatalf("query new root = %v", err)
	}
	if active != 1 {
		t.Errorf("new root active = %d, want 1", active)
	}
}

// TestAddRootDirsSoftDeleteKeepsFiles checks the full soft-delete story:
// removing a root keeps its file rows and links, hides them from lists,
// stats and single GETs, and re-adding the root restores everything.
func TestAddRootDirsSoftDeleteKeepsFiles(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st1 := newStoreAt(t, dbPath, rootA, rootB)
	var rootAID int64
	if err := st1.db.QueryRow(`SELECT id FROM roots WHERE path = ?`, rootA).Scan(&rootAID); err != nil {
		t.Fatalf("query root = %v", err)
	}
	insertFile(t, st1, rootAID, rootA+"/a.mp3", nil)

	st2 := newStoreAt(t, dbPath, rootB) // rootA removed from config

	var n int
	if err := st2.db.QueryRow(`SELECT COUNT(*) FROM local_files WHERE path = ?`, rootA+"/a.mp3").Scan(&n); err != nil || n != 1 {
		t.Fatalf("file row survived = %d rows, %v; want 1", n, err)
	}

	files, total, err := st2.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 20}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	if total != 0 || len(files) != 0 {
		t.Errorf("ListFiles after root removal = %d items, want 0 (hidden)", total)
	}

	stats, err := st2.GetLocalFilesStats(ctx())
	if err != nil {
		t.Fatalf("GetLocalFilesStats = %v", err)
	}
	if stats.Total != 0 || stats.Unlinked != 0 {
		t.Errorf("stats after root removal = %+v, want zeros (hidden)", stats)
	}

	if _, err := st2.GetFile(ctx(), 1, false); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("GetFile of hidden file err = %v, want NOT_FOUND", err)
	}

	// Re-adding the root reactivates it; the row (and any link) is intact.
	st3 := newStoreAt(t, dbPath, rootA, rootB)
	files, total, err = st3.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 20}})
	if err != nil {
		t.Fatalf("ListFiles after re-add = %v", err)
	}
	if total != 1 || len(files) != 1 || files[0].Path != rootA+"/a.mp3" {
		t.Errorf("ListFiles after re-add = %d items %+v, want the restored file", total, files)
	}
}

func TestCreateAndGetArtist(t *testing.T) {
	st := newTestStore(t)
	if err := st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	got, err := st.GetArtistByID(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if got.Name != "Test Artist" || got.Active != 1 || got.InLibrary != 1 {
		t.Errorf("got %+v", got)
	}

	if _, err := st.GetArtistByID(ctx(), "00000000-0000-4000-8000-000000000000"); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("missing artist err = %v, want NOT_FOUND", err)
	}
}

func TestListArtistsFiltering(t *testing.T) {
	st := newTestStore(t)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "The Beatles"})
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistB, Name: "Pink Floyd"})

	artists, total, err := st.ListArtists(ctx(), ArtistListOptions{PageOptions: PageOptions{Limit: 20}})
	if err != nil {
		t.Fatalf("ListArtists = %v", err)
	}
	if total != 2 || len(artists) != 2 {
		t.Fatalf("total = %d len = %d, want 2", total, len(artists))
	}

	// Query filter (case-insensitive).
	artists, total, err = st.ListArtists(ctx(), ArtistListOptions{
		SearchOptions: SearchOptions{Query: "beatles"},
		PageOptions:   PageOptions{Limit: 20},
	})
	if err != nil {
		t.Fatalf("ListArtists query = %v", err)
	}
	if total != 1 || artists[0].Name != "The Beatles" {
		t.Errorf("query got total=%d %+v", total, artists)
	}

	// Diacritics-insensitive via unaccent.
	_ = st.CreateArtist(ctx(), Artist{ID: "bbbbbbbb-cccc-4ddd-aeee-ffffffffffff", Name: "Beyoncé"})
	_, total, err = st.ListArtists(ctx(), ArtistListOptions{
		SearchOptions: SearchOptions{Query: "beyonce"},
		PageOptions:   PageOptions{Limit: 20},
	})
	if err != nil {
		t.Fatalf("ListArtists unaccent = %v", err)
	}
	if total != 1 {
		t.Errorf("unaccent query total = %d, want 1", total)
	}
}

func TestDeleteArtist(t *testing.T) {
	st := newTestStore(t)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	pruned, err := st.DeleteArtist(ctx(), testArtistID, false)
	if err != nil {
		t.Fatalf("DeleteArtist = %v", err)
	}
	_ = pruned

	if _, err := st.GetArtistByID(ctx(), testArtistID); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("deleted artist visible: %v", err)
	}
	if _, err := st.GetRelease(ctx(), testRelID, false); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("release should cascade-delete: %v", err)
	}

	if _, err := st.DeleteArtist(ctx(), testArtistID, false); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("second delete = %v, want NOT_FOUND", err)
	}
	if _, err := st.DeleteArtist(ctx(), "00000000-0000-4000-8000-000000000000", false); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("missing delete = %v, want NOT_FOUND", err)
	}
}

func TestPruneOrphanCollaborators(t *testing.T) {
	st := newTestStore(t)
	// Library artist + collaborator-only artist sharing a release.
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Main"})
	p := testRelease(testTrackID, testRelID, testGroupID)
	p.Group.Credit = []CreditEntry{
		{ArtistID: testArtistID, Name: "Main", CreditedName: "Main"},
		{ArtistID: testArtistB, Name: "Guest", CreditedName: "Guest", JoinPhrase: " feat. "},
	}
	p.Credit = p.Group.Credit
	p.Tracks[0].Credit = p.Group.Credit
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{p}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	// Collaborator is in_library=0; pruning with tracks present keeps them.
	if n, err := st.PruneOrphanCollaborators(ctx()); err != nil || n != 0 {
		t.Errorf("prune with tracks = %d, %v; want 0, nil", n, err)
	}

	// Delete the library artist cascades the release; guest becomes trackless.
	if _, err := st.DeleteArtist(ctx(), testArtistID, false); err != nil {
		t.Fatalf("DeleteArtist = %v", err)
	}
}

func TestDeleteArtistKeepsSharedGroups(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		st := newTestStore(t)
		_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Main"})
		_ = st.CreateArtist(ctx(), Artist{ID: testArtistB, Name: "Other"})
		shared := testRelease(testTrackID, testRelID, testGroupID)
		shared.Group.Credit = []CreditEntry{
			{ArtistID: testArtistID, Name: "Main", CreditedName: "Main"},
			{ArtistID: testArtistB, Name: "Other", CreditedName: "Other", JoinPhrase: " & "},
		}
		shared.Credit = shared.Group.Credit
		shared.Tracks[0].Credit = shared.Group.Credit
		solo := testRelease(testTrackID2, testRelID2, testGroupEP)
		solo.Group.Title = "Solo Group"
		solo.Title = "Solo Release"
		if err := st.SaveDiscography(ctx(), []FullReleaseParams{shared, solo}); err != nil {
			t.Fatalf("permanent=%v SaveDiscography = %v", permanent, err)
		}

		if _, err := st.DeleteArtist(ctx(), testArtistID, permanent); err != nil {
			t.Fatalf("permanent=%v DeleteArtist = %v", permanent, err)
		}

		if got, err := st.GetReleaseGroup(ctx(), testGroupID); err != nil {
			t.Errorf("permanent=%v shared group gone: %v", permanent, err)
		} else if len(got.Credit) != 2 {
			t.Errorf("permanent=%v shared credit = %+v, want both artists", permanent, got.Credit)
		}
		groups, _, err := st.ListReleaseGroups(ctx(), ReleaseGroupListOptions{
			PageOptions: PageOptions{Limit: 20},
			ArtistID:    testArtistB,
		})
		if err != nil {
			t.Fatalf("permanent=%v ListReleaseGroups = %v", permanent, err)
		}
		found := false
		for _, g := range groups {
			if g.ID == testGroupID {
				found = true
			}
		}
		if !found {
			t.Errorf("permanent=%v shared group missing from other artist groups=%+v", permanent, groups)
		}

		if _, err := st.GetReleaseGroup(ctx(), testGroupEP); err == nil {
			t.Errorf("permanent=%v solo group should be deleted", permanent)
		}
	}
}

func TestArtistURLsRoundTrip(t *testing.T) {
	st := newTestStore(t)
	art := Artist{
		ID: testArtistID, Name: "Test Artist", Active: 1, InLibrary: 1,
		URLs: []ExternalURL{
			{Type: "official homepage", URL: "https://example.com/"},
			{Type: "discogs", URL: "https://www.discogs.com/artist/1"},
		},
	}
	if err := st.CreateArtist(ctx(), art); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	got, err := st.GetArtistByID(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if len(got.URLs) != 2 || got.URLs[0].URL != "https://example.com/" || got.URLs[1].Type != "discogs" {
		t.Fatalf("urls = %+v, want ordered homepage+discogs", got.URLs)
	}

	// Refresh replaces wholesale, deduping repeats.
	art.Name = "Test Artist (renamed)"
	art.URLs = []ExternalURL{
		{Type: "wikipedia", URL: "https://en.wikipedia.org/wiki/X"},
		{Type: "wikipedia", URL: "https://en.wikipedia.org/wiki/X"},
	}
	if err := st.RefreshArtistMeta(ctx(), art); err != nil {
		t.Fatalf("RefreshArtistMeta = %v", err)
	}
	got, err = st.GetArtistByID(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if got.Name != "Test Artist (renamed)" {
		t.Errorf("name = %q, want refreshed", got.Name)
	}
	if len(got.URLs) != 1 || got.URLs[0].Type != "wikipedia" {
		t.Fatalf("urls after refresh = %+v, want single wikipedia", got.URLs)
	}

	// Empty refresh clears stored links.
	art.URLs = nil
	if err := st.RefreshArtistMeta(ctx(), art); err != nil {
		t.Fatalf("RefreshArtistMeta clear = %v", err)
	}
	got, err = st.GetArtistByID(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if got.URLs == nil || len(got.URLs) != 0 {
		t.Errorf("urls after clear = %v, want empty non-nil slice", got.URLs)
	}

	// Missing artist.
	if err := st.RefreshArtistMeta(ctx(), Artist{ID: "00000000-0000-4000-8000-000000000000"}); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("missing artist err = %v, want NOT_FOUND", err)
	}

	// Soft-deleted artist stays gone.
	if _, err := st.DeleteArtist(ctx(), testArtistID, false); err != nil {
		t.Fatalf("DeleteArtist = %v", err)
	}
	if err := st.RefreshArtistMeta(ctx(), art); !apperrors.Is(err, apperrors.ErrNotFound) {
		t.Errorf("deleted artist err = %v, want NOT_FOUND", err)
	}
}

func TestDeleteInactiveArtistsDropsURLs(t *testing.T) {
	st := newTestStore(t)
	art := Artist{
		ID: testArtistID, Name: "Test Artist", Active: 1, InLibrary: 1,
		URLs: []ExternalURL{{Type: "discogs", URL: "https://www.discogs.com/artist/1"}},
	}
	if err := st.CreateArtist(ctx(), art); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	if _, err := st.DeleteArtist(ctx(), testArtistID, false); err != nil {
		t.Fatalf("DeleteArtist = %v", err)
	}
	if _, err := st.DeleteInactiveArtists(ctx()); err != nil {
		t.Fatalf("DeleteInactiveArtists = %v", err)
	}
	// Re-adding must not resurrect orphaned links.
	if err := st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"}); err != nil {
		t.Fatalf("re-create = %v", err)
	}
	got, err := st.GetArtistByID(ctx(), testArtistID)
	if err != nil {
		t.Fatalf("GetArtistByID = %v", err)
	}
	if len(got.URLs) != 0 {
		t.Errorf("urls after hard delete + re-add = %+v, want none", got.URLs)
	}
}
