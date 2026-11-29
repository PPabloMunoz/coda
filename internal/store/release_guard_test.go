package store

import (
	"testing"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

// TestReleaseHasLinkedFiles covers the pre-check used by the file-driven
// release switch.
func TestReleaseHasLinkedFiles(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	rootID := testRootID(t, st)

	linked, err := st.ReleaseHasLinkedFiles(ctx(), testRelID)
	if err != nil {
		t.Fatalf("ReleaseHasLinkedFiles = %v", err)
	}
	if linked {
		t.Error("ReleaseHasLinkedFiles = true, want false before any link")
	}

	insertFile(t, st, rootID, root+"/one.mp3", strptr(testTrackID))
	linked, err = st.ReleaseHasLinkedFiles(ctx(), testRelID)
	if err != nil {
		t.Fatalf("ReleaseHasLinkedFiles after link = %v", err)
	}
	if !linked {
		t.Error("ReleaseHasLinkedFiles = false, want true with a linked file")
	}
}

// TestReplaceReleaseIfNoLinkedFilesRefusesLinks proves the guarded switch
// leaves both the outgoing release and its links untouched.
func TestReplaceReleaseIfNoLinkedFilesRefusesLinks(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	rootID := testRootID(t, st)
	fileID := insertFile(t, st, rootID, root+"/one.mp3", strptr(testTrackID))

	replacement := testRelease(testTrackID2, testRelID2, testGroupID)
	err := st.ReplaceReleaseIfNoLinkedFiles(ctx(), testGroupID, replacement)
	if !apperrors.Is(err, apperrors.ErrAlreadyExists) {
		t.Fatalf("guarded replace err = %v, want ALREADY_EXISTS", err)
	}
	if _, err := st.GetRelease(ctx(), testRelID, false); err != nil {
		t.Errorf("outgoing release missing after refused switch: %v", err)
	}
	got, err := st.GetFile(ctx(), fileID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if got.TrackID == nil || *got.TrackID != testTrackID {
		t.Errorf("file link = %v, want %q (untouched)", got.TrackID, testTrackID)
	}

	// Without links the same guarded switch succeeds.
	if err := st.Unlink(ctx(), fileID); err != nil {
		t.Fatalf("Unlink = %v", err)
	}
	if err := st.ReplaceReleaseIfNoLinkedFiles(ctx(), testGroupID, replacement); err != nil {
		t.Fatalf("guarded replace without links = %v", err)
	}
	if _, err := st.GetRelease(ctx(), testRelID2, false); err != nil {
		t.Errorf("new release missing after guarded switch: %v", err)
	}
}
