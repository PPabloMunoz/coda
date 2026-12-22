package tasks

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
)

const (
	healArtistID = "12121212-3434-4565-8787-909090909090"
	healGroupID  = "abababab-cdcd-4e4e-8f8f-101010101010"
	healRelID    = "23232323-4545-4676-8989-abababababab"
	healTrackID  = "56565656-7878-4898-abab-cdcdcdcdcdcd"
	healRecID    = "90909090-bbbb-4ccc-8ddd-eeeeeeeeeeee"
)

// seedHealRelease stores one accented release under the shared heal artist
// ("Sofía Cámara") so canonical destinations fold to plain ASCII.
func seedHealRelease(t *testing.T, st *store.Store, groupID, relID, trackID, recordingID, album, title string) {
	t.Helper()
	artistName := "Sofía Cámara"
	credit := []store.CreditEntry{{ArtistID: healArtistID, Name: artistName, CreditedName: artistName}}
	if err := st.SaveDiscography(context.Background(), []store.FullReleaseParams{{
		ID: relID, Title: album, Credit: credit,
		Group: store.ReleaseGroupParams{ID: groupID, Title: album, Type: "album", Credit: credit},
		Tracks: []store.TrackParams{{
			ID: trackID, ReleaseID: relID, Disc: 1, Position: 1, Number: "1",
			Title: title, Credit: credit, RecordingID: recordingID,
		}},
	}}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
}

// syncAtPath writes a wav at path, syncs it into the store unlinked, and
// returns its row id plus stat.
func syncAtPath(t *testing.T, st *store.Store, root, path string) (int64, os.FileInfo) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir legacy dir = %v", err)
	}
	writeTestWav(t, path)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat = %v", err)
	}
	if _, err := st.SyncLocalFiles(context.Background(), []store.ScannedFile{{
		LibraryRoot: root, Path: path,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, "2024-01-01 00:00:00", store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(context.Background(), store.FileListOptions{PageOptions: store.PageOptions{Limit: 100}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	for _, f := range files {
		if f.Path == path {
			return f.ID, fi
		}
	}
	t.Fatalf("synced file %q not found", path)
	return 0, nil
}

// syncAndLinkAtPath syncs the wav at path and DB-links it to trackID at that
// exact (legacy) path, simulating a link made under the pre-fold naming.
func syncAndLinkAtPath(t *testing.T, st *store.Store, root, path, trackID string) int64 {
	t.Helper()
	id, fi := syncAtPath(t, st, root, path)
	if err := st.Link(context.Background(), id, trackID, path, fi.Size(), fi.ModTime().UnixNano()); err != nil {
		t.Fatalf("Link = %v", err)
	}
	return id
}

func TestMoveStalePathsHealsAccentedLinkedFile(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	ctx := context.Background()

	if err := st.CreateArtist(ctx, store.Artist{ID: healArtistID, Name: "Sofía Cámara"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	seedHealRelease(t, st, healGroupID, healRelID, healTrackID, healRecID, "Canción", "El Niño")

	legacy := filepath.Join(root, "Sofía_Cámara", "Canción", "01_El_Niño.wav")
	id := syncAndLinkAtPath(t, st, root, legacy, healTrackID)

	got := r.moveStalePaths(ctx)
	if got.Checked != 1 || got.Moved != 1 || got.SkippedConflict != 0 {
		t.Fatalf("moveStalePaths = %+v, want checked=1 moved=1 skipped=0", got)
	}

	want := filepath.Join(root, "Sofia_Camara", "Cancion", "01_El_Nino.wav")
	row := fileIDRow(t, st, id)
	if row.Path != want {
		t.Errorf("row path = %q, want healed %q", row.Path, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("healed file missing at %q: %v", want, err)
	}
	// The emptied legacy album and artist folders are cleaned up.
	for _, dir := range []string{filepath.Dir(legacy), filepath.Dir(filepath.Dir(legacy))} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("legacy dir %q still present (err=%v), want removed", dir, err)
		}
	}
	// Tags keep their accents — only the path folded.
	snap, err := tags.Read(ctx, want)
	if err != nil {
		t.Fatalf("tags.Read healed = %v", err)
	}
	if snap.Title != "El Niño" || snap.Album != "Canción" {
		t.Errorf("healed tags title=%q album=%q, want accents preserved", snap.Title, snap.Album)
	}

	// Settled: a second pass finds nothing to heal.
	if got := r.moveStalePaths(ctx); got.Checked != 0 || got.Moved != 0 {
		t.Errorf("second moveStalePaths = %+v, want all zero", got)
	}
}

func TestMoveStalePathsCollisionSkipped(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	ctx := context.Background()

	if err := st.CreateArtist(ctx, store.Artist{ID: healArtistID, Name: "Sofía Cámara"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	// Two releases whose canonical paths fold to the same destination.
	group2 := "cdcdcdcd-efef-4a4a-9b9b-121212121212"
	rel2 := "34343434-5656-4787-9898-bcbcbcbcbcbc"
	track2 := "67676767-8989-4bab-bcbc-dededededede"
	seedHealRelease(t, st, healGroupID, healRelID, healTrackID, healRecID, "Canción", "Sí")
	seedHealRelease(t, st, group2, rel2, track2, "12121212-0000-4000-8000-121212121212", "Cancion", "Sí")

	legacyDir := filepath.Join(root, "Sofía_Cámara", "Canción")
	pathA := filepath.Join(legacyDir, "a.wav")
	pathB := filepath.Join(legacyDir, "b.wav")
	idA := syncAndLinkAtPath(t, st, root, pathA, healTrackID)
	idB := syncAndLinkAtPath(t, st, root, pathB, track2)

	got := r.moveStalePaths(ctx)
	if got.Checked != 2 || got.Moved != 1 || got.SkippedConflict != 1 {
		t.Fatalf("moveStalePaths = %+v, want checked=2 moved=1 skipped=1", got)
	}

	dst := filepath.Join(root, "Sofia_Camara", "Cancion", "01_Si.wav")
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("winner file missing at %q: %v", dst, err)
	}
	rows := map[int64]store.LocalFile{idA: fileIDRow(t, st, idA), idB: fileIDRow(t, st, idB)}
	legacyPaths := map[int64]string{idA: pathA, idB: pathB}
	var winners int
	for id, row := range rows {
		if row.Path == dst {
			winners++
			continue
		}
		if row.Path != legacyPaths[id] {
			t.Errorf("loser row path = %q, want untouched legacy %q", row.Path, legacyPaths[id])
		}
		if _, err := os.Stat(legacyPaths[id]); err != nil {
			t.Errorf("loser file missing at legacy path %q: %v", legacyPaths[id], err)
		}
	}
	if winners != 1 {
		t.Errorf("winners at destination = %d, want exactly 1", winners)
	}
	// The legacy folder still holds the loser, so cleanup keeps it.
	if _, err := os.Stat(legacyDir); err != nil {
		t.Errorf("legacy dir with loser removed: %v, want kept", err)
	}
}

func TestRemoveEmptyParentsUpTo(t *testing.T) {
	t.Run("removes emptied chain but not root", func(t *testing.T) {
		root := t.TempDir()
		deep := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := removeEmptyParentsUpTo(root, filepath.Join(deep, "song.wav")); err != nil {
			t.Fatalf("removeEmptyParentsUpTo = %v", err)
		}
		if _, err := os.Stat(deep); !os.IsNotExist(err) {
			t.Errorf("deep dir still present (err=%v), want removed", err)
		}
		if _, err := os.Stat(filepath.Join(root, "a")); !os.IsNotExist(err) {
			t.Errorf("parent dir still present (err=%v), want removed", err)
		}
		if _, err := os.Stat(root); err != nil {
			t.Errorf("root removed (err=%v), want kept", err)
		}
	})

	t.Run("partial climb stops at non-empty dir", func(t *testing.T) {
		root := t.TempDir()
		deep := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "a", "sidecar.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := removeEmptyParentsUpTo(root, filepath.Join(deep, "song.wav")); err != nil {
			t.Fatalf("removeEmptyParentsUpTo = %v", err)
		}
		if _, err := os.Stat(deep); !os.IsNotExist(err) {
			t.Errorf("empty deep dir still present (err=%v), want removed", err)
		}
		if _, err := os.Stat(filepath.Join(root, "a")); err != nil {
			t.Errorf("non-empty parent removed (err=%v), want kept", err)
		}
	})

	t.Run("non-empty leaf keeps everything", func(t *testing.T) {
		root := t.TempDir()
		deep := filepath.Join(root, "a", "b")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(deep, "other.wav"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := removeEmptyParentsUpTo(root, filepath.Join(deep, "song.wav")); err != nil {
			t.Fatalf("removeEmptyParentsUpTo = %v", err)
		}
		if _, err := os.Stat(deep); err != nil {
			t.Errorf("non-empty dir removed (err=%v), want kept", err)
		}
	})

	t.Run("file directly under root is a no-op", func(t *testing.T) {
		root := t.TempDir()
		if err := removeEmptyParentsUpTo(root, filepath.Join(root, "song.wav")); err != nil {
			t.Fatalf("removeEmptyParentsUpTo = %v", err)
		}
		if _, err := os.Stat(root); err != nil {
			t.Errorf("root removed (err=%v), want kept", err)
		}
	})

	t.Run("outside root is a no-op", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "root")
		outside := filepath.Join(t.TempDir(), "other")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := removeEmptyParentsUpTo(root, filepath.Join(outside, "song.wav")); err != nil {
			t.Fatalf("removeEmptyParentsUpTo = %v", err)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("outside dir removed (err=%v), want kept", err)
		}
	})
}

func TestNormalizeUnlinkedPathsRenamesInPlace(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	ctx := context.Background()

	// Unlinked files in a legacy accented tree (structure preserved, names
	// folded), including one whose own filename is already plain.
	legacyDir := filepath.Join(root, "Música", "Álbum")
	legacyA := filepath.Join(legacyDir, "El Niño.wav")
	legacyB := filepath.Join(legacyDir, "plain.wav")
	idA, _ := syncAtPath(t, st, root, legacyA)
	idB, _ := syncAtPath(t, st, root, legacyB)

	// A linked file at an accented path is the heal pass's job, not this
	// one's: it must stay put here.
	if err := st.CreateArtist(ctx, store.Artist{ID: healArtistID, Name: "Sofía Cámara"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	seedHealRelease(t, st, healGroupID, healRelID, healTrackID, healRecID, "Canción", "El Niño")
	linkedLegacy := filepath.Join(root, "Sofía_Cámara", "Canción", "01_El_Niño.wav")
	linkedID := syncAndLinkAtPath(t, st, root, linkedLegacy, healTrackID)

	got := r.normalizeUnlinkedPaths(ctx)
	if got.Checked != 2 || got.Moved != 2 || got.SkippedConflict != 0 {
		t.Fatalf("normalizeUnlinkedPaths = %+v, want checked=2 moved=2 skipped=0", got)
	}

	wantA := filepath.Join(root, "Musica", "Album", "El_Nino.wav")
	wantB := filepath.Join(root, "Musica", "Album", "plain.wav")
	for id, want := range map[int64]string{idA: wantA, idB: wantB} {
		row := fileIDRow(t, st, id)
		if row.Path != want {
			t.Errorf("row %d path = %q, want normalized %q", id, row.Path, want)
		}
		if row.TrackID != nil {
			t.Errorf("row %d track = %q, want still unlinked", id, *row.TrackID)
		}
		if _, err := os.Stat(want); err != nil {
			t.Errorf("normalized file missing at %q: %v", want, err)
		}
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Errorf("legacy album dir still present (err=%v), want removed", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Música")); !os.IsNotExist(err) {
		t.Errorf("legacy artist dir still present (err=%v), want removed", err)
	}

	// The linked file was not this pass's business.
	if row := fileIDRow(t, st, linkedID); row.Path != linkedLegacy {
		t.Errorf("linked row path = %q, want untouched legacy %q", row.Path, linkedLegacy)
	}

	// Settled: a second pass finds nothing to normalize.
	if got := r.normalizeUnlinkedPaths(ctx); got.Checked != 0 || got.Moved != 0 {
		t.Errorf("second normalizeUnlinkedPaths = %+v, want all zero", got)
	}
}

func TestNormalizeUnlinkedPathsCollisionSkipped(t *testing.T) {
	root := t.TempDir()
	r, st := newEmbedRunner(t, root)
	ctx := context.Background()

	// The plain-named file already occupies the folded destination, so the
	// accented one cannot move (no-replace) and stays untouched.
	plain := filepath.Join(root, "Album", "El_Nino.wav")
	accented := filepath.Join(root, "Album", "El Niño.wav")
	plainID, _ := syncAtPath(t, st, root, plain)
	accentedID, _ := syncAtPath(t, st, root, accented)

	got := r.normalizeUnlinkedPaths(ctx)
	if got.Checked != 1 || got.Moved != 0 || got.SkippedConflict != 1 {
		t.Fatalf("normalizeUnlinkedPaths = %+v, want checked=1 moved=0 skipped=1", got)
	}
	if row := fileIDRow(t, st, accentedID); row.Path != accented {
		t.Errorf("blocked row path = %q, want untouched %q", row.Path, accented)
	}
	if _, err := os.Stat(accented); err != nil {
		t.Errorf("blocked file missing at %q: %v", accented, err)
	}
	if row := fileIDRow(t, st, plainID); row.Path != plain {
		t.Errorf("occupant row path = %q, want %q", row.Path, plain)
	}
}
