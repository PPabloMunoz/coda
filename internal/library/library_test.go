package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func collectScan(t *testing.T, roots []string) []File {
	t.Helper()
	var got []File
	if _, err := Scan(context.Background(), roots, func(f File) error {
		got = append(got, f)
		return nil
	}); err != nil {
		t.Fatalf("Scan = %v, want nil", err)
	}
	return got
}

func TestScanFindsSupportedFormats(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "song.mp3"))
	writeFile(t, filepath.Join(root, "song.FLAC"))
	writeFile(t, filepath.Join(root, "notes.txt"))
	writeFile(t, filepath.Join(root, "sub", "track.ogg"))

	got := collectScan(t, []string{root})
	if len(got) != 3 {
		t.Fatalf("found %d files, want 3: %v", len(got), got)
	}
	for _, f := range got {
		if f.LibraryRoot != root {
			t.Errorf("LibraryRoot = %q, want %q", f.LibraryRoot, root)
		}
		if f.SizeBytes == 0 {
			t.Errorf("SizeBytes = 0 for %q", f.Path)
		}
		if f.FormatHint == "" {
			t.Errorf("FormatHint empty for %q", f.Path)
		}
	}
}

func TestScanSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real.mp3")
	writeFile(t, real)
	link := filepath.Join(root, "link.mp3")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	got := collectScan(t, []string{root})
	if len(got) != 1 {
		t.Fatalf("found %d files, want 1 (symlink skipped): %v", len(got), got)
	}
	if got[0].Path != real {
		t.Errorf("Path = %q, want %q", got[0].Path, real)
	}
}

func TestScanSkipsHiddenFilesAndDirs(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "song.mp3"))
	writeFile(t, filepath.Join(root, ".hidden.mp3"))
	writeFile(t, filepath.Join(root, ".coda-tag-abc123.mp3"))
	writeFile(t, filepath.Join(root, ".hidden-dir", "inner.mp3"))
	writeFile(t, filepath.Join(root, "sub", "track.ogg"))
	writeFile(t, filepath.Join(root, "sub", ".coda-tag-xyz.wav"))

	got := collectScan(t, []string{root})
	if len(got) != 2 {
		t.Fatalf("found %d files, want 2 (hidden skipped): %v", len(got), got)
	}
	for _, f := range got {
		if strings.HasPrefix(filepath.Base(f.Path), ".") {
			t.Errorf("hidden file indexed: %q", f.Path)
		}
		if strings.Contains(f.Path, ".hidden-dir") {
			t.Errorf("file under hidden dir indexed: %q", f.Path)
		}
	}
}

// A root whose own name starts with "." is still scanned; only entries
// below the root are subject to the hidden skip.
func TestScanDotRootStillScanned(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".library")
	writeFile(t, filepath.Join(root, "song.mp3"))
	writeFile(t, filepath.Join(root, ".coda-tag-abc.mp3"))

	got := collectScan(t, []string{root})
	if len(got) != 1 {
		t.Fatalf("found %d files, want 1 (dot root scanned, temp skipped): %v", len(got), got)
	}
	if want := filepath.Join(root, "song.mp3"); got[0].Path != want {
		t.Errorf("Path = %q, want %q", got[0].Path, want)
	}
}

func TestScanEmptyRoots(t *testing.T) {
	called := false
	if _, err := Scan(context.Background(), nil, func(File) error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("Scan(nil) = %v, want nil", err)
	}
	if called {
		t.Error("callback called with no roots, want no calls")
	}
}

func TestScanContextCancel(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.mp3"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Scan(ctx, []string{root}, func(File) error { return nil })
	if err == nil {
		t.Error("Scan(cancelled) = nil, want context error")
	}
}

func TestScanReportsCompleteRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.mp3"))
	writeFile(t, filepath.Join(root, "sub", "b.flac"))

	statuses, err := Scan(context.Background(), []string{root}, func(File) error { return nil })
	if err != nil {
		t.Fatalf("Scan = %v", err)
	}
	if len(statuses) != 1 {
		t.Fatalf("statuses = %v, want 1 entry", statuses)
	}
	if !statuses[0].Walked {
		t.Errorf("Walked = false, want true")
	}
	if statuses[0].WalkErr != nil {
		t.Errorf("WalkErr = %v, want nil", statuses[0].WalkErr)
	}
	if statuses[0].Files != 2 {
		t.Errorf("Files = %d, want 2", statuses[0].Files)
	}
}

func TestScanMissingRootIncomplete(t *testing.T) {
	good := t.TempDir()
	writeFile(t, filepath.Join(good, "a.mp3"))
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	var got []File
	statuses, err := Scan(context.Background(), []string{missing, good}, func(f File) error {
		got = append(got, f)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan = %v, want nil (missing root must not abort)", err)
	}
	if len(statuses) != 2 {
		t.Fatalf("statuses = %v, want 2 entries", statuses)
	}
	if statuses[0].Walked {
		t.Error("missing root Walked = true, want false")
	}
	if statuses[0].WalkErr == nil {
		t.Error("missing root WalkErr = nil, want an error")
	}
	if statuses[0].Files != 0 {
		t.Errorf("missing root Files = %d, want 0", statuses[0].Files)
	}
	if !statuses[1].Walked || statuses[1].Files != 1 {
		t.Errorf("good root status = %+v, want Walked with 1 file", statuses[1])
	}
	if len(got) != 1 {
		t.Errorf("files = %d, want 1 (good root still scanned)", len(got))
	}
}

// TestScanMultipleRoots walks several roots concurrently: every file is
// reported exactly once, the callback is safe to call from multiple
// goroutines, and statuses come back in rootPaths order.
func TestScanMultipleRoots(t *testing.T) {
	var roots []string
	wantFiles := 0
	for range 3 {
		root := t.TempDir()
		for j := range 5 {
			writeFile(t, filepath.Join(root, filepath.Base(root), "f"+string(rune('a'+j))+".mp3"))
			wantFiles++
		}
		roots = append(roots, root)
	}

	var calls atomic.Int64
	statuses, err := Scan(context.Background(), roots, func(f File) error {
		calls.Add(1)
		return nil
	})
	if err != nil {
		t.Fatalf("Scan = %v, want nil", err)
	}
	if got := calls.Load(); got != int64(wantFiles) {
		t.Errorf("callback calls = %d, want %d", got, wantFiles)
	}
	if len(statuses) != len(roots) {
		t.Fatalf("statuses = %d entries, want %d", len(statuses), len(roots))
	}
	for i, root := range roots {
		if statuses[i].Root != root {
			t.Errorf("statuses[%d].Root = %q, want %q (order preserved)", i, statuses[i].Root, root)
		}
		if !statuses[i].Walked || statuses[i].Files != wantFiles/len(roots) {
			t.Errorf("statuses[%d] = %+v, want Walked with %d files", i, statuses[i], wantFiles/len(roots))
		}
	}
}

// TestScanCallbackErrorAborts scans until the callback fails, then
// cancels the remaining walks and returns the error.
func TestScanCallbackErrorAborts(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.mp3"))
	writeFile(t, filepath.Join(root, "b.mp3"))
	wantErr := errors.New("boom")

	_, err := Scan(context.Background(), []string{root}, func(f File) error {
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("Scan err = %v, want wrap of %v", err, wantErr)
	}
}

func TestScanUnreadableSubdirIncomplete(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "top.mp3"))
	sub := filepath.Join(root, "locked")
	writeFile(t, filepath.Join(sub, "hidden.mp3"))
	if err := os.Chmod(sub, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(sub, 0o755) }()

	// Root running with elevated privileges can still read through
	// 0o000; skip rather than assert a platform-dependent failure.
	if _, err := os.ReadDir(sub); err == nil {
		t.Skip("unreadable dir still readable (likely running as root), skipping")
	}

	statuses, err := Scan(context.Background(), []string{root}, func(File) error { return nil })
	if err != nil {
		t.Fatalf("Scan = %v, want nil", err)
	}
	if len(statuses) != 1 {
		t.Fatalf("statuses = %v, want 1 entry", statuses)
	}
	if statuses[0].Walked {
		t.Error("Walked = true, want false for unreadable subdir")
	}
	if statuses[0].WalkErr == nil {
		t.Error("WalkErr = nil, want an error for unreadable subdir")
	}
}

func TestTargetPath(t *testing.T) {
	root := t.TempDir()

	got, err := Target{Root: root, Artist: "The Beatles", Album: "Abbey Road", Title: "Come Together", Disc: 1, Track: 1, Ext: "mp3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want := filepath.Join(root, "The_Beatles", "Abbey_Road", "01_Come_Together.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestTargetPathMultiDisc(t *testing.T) {
	root := t.TempDir()

	got, err := Target{Root: root, Artist: "The Beatles", Album: "Anthology", Title: "Come Together", Disc: 2, Track: 1, TotalDiscs: 3, Ext: "mp3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want := filepath.Join(root, "The_Beatles", "Anthology", "02-01_Come_Together.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}

	// Disc 1 of a multi-disc release keeps the prefix to avoid collisions
	// across discs in the same album folder.
	got, err = Target{Root: root, Artist: "A", Album: "B", Title: "C", Disc: 1, Track: 2, TotalDiscs: 2, Ext: "mp3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want = filepath.Join(root, "A", "B", "01-02_C.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestTargetPathErrors(t *testing.T) {
	root := t.TempDir()
	base := Target{Root: root, Artist: "A", Album: "B", Title: "C", Disc: 1, Track: 1, Ext: "mp3"}

	cases := []struct {
		name   string
		mutate func(*Target)
	}{
		{"empty root", func(t *Target) { t.Root = "" }},
		{"relative root", func(t *Target) { t.Root = "relative" }},
		{"empty artist", func(t *Target) { t.Artist = "   " }},
		{"empty album", func(t *Target) { t.Album = "" }},
		{"empty title", func(t *Target) { t.Title = "" }},
		{"disc zero", func(t *Target) { t.Disc = 0 }},
		{"track zero", func(t *Target) { t.Track = 0 }},
		{"empty ext", func(t *Target) { t.Ext = "" }},
		{"unsupported ext", func(t *Target) { t.Ext = "txt" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tg := base
			tc.mutate(&tg)
			if _, err := tg.Path(); err == nil {
				t.Errorf("Path() = nil, want error for %s", tc.name)
			}
		})
	}
}

func TestTargetPathPunctuationOnlyTitle(t *testing.T) {
	root := t.TempDir()
	got, err := Target{Root: root, Artist: "Tate McRae", Album: "i used to think i could fly", Title: "?", Disc: 1, Track: 1, Ext: "mp3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want := filepath.Join(root, "Tate_McRae", "i_used_to_think_i_could_fly", "01__.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestTargetPathExtensionNormalized(t *testing.T) {
	root := t.TempDir()
	got, err := Target{Root: root, Artist: "A", Album: "B", Title: "C", Disc: 1, Track: 2, Ext: ".MP3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want := filepath.Join(root, "A", "B", "02_C.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestTargetPathDiacriticsFolded(t *testing.T) {
	root := t.TempDir()
	got, err := Target{Root: root, Artist: "Sofía Cámara", Album: "Canción", Title: "El Niño", Disc: 1, Track: 1, Ext: "mp3"}.Path()
	if err != nil {
		t.Fatalf("Path() = %v, want nil", err)
	}
	want := filepath.Join(root, "Sofia_Camara", "Cancion", "01_El_Nino.mp3")
	if got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

func TestNeedsNormalization(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"canonical plain", filepath.Join(root, "The_Beatles", "Abbey_Road", "01_Come_Together.mp3"), false},
		{"accented artist dir", filepath.Join(root, "Sofía_Cámara", "Cancion", "01_El_Nino.mp3"), true},
		{"accented album dir", filepath.Join(root, "Sofia_Camara", "Canción", "01_El_Nino.mp3"), true},
		{"accented filename only", filepath.Join(root, "Sofia_Camara", "Cancion", "01_El_Niño.mp3"), true},
		{"legacy spaces", filepath.Join(root, "The Beatles", "Abbey Road", "01_Come Together.mp3"), true},
		{"deeper nesting plain", filepath.Join(root, "Rock", "The_Beatles", "Abbey_Road", "01_Come_Together.mp3"), false},
		{"root itself", root, false},
		{"outside root", filepath.Join(t.TempDir(), "Sofía", "song.mp3"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NeedsNormalization(root, tc.path); got != tc.want {
				t.Errorf("NeedsNormalization(%q) = %t, want %t", tc.path, got, tc.want)
			}
		})
	}

	// An accented root never triggers folding by itself: only the segments
	// below it are compared.
	accentedRoot := filepath.Join(t.TempDir(), "Música")
	plain := filepath.Join(accentedRoot, "A", "B", "01_C.mp3")
	if NeedsNormalization(accentedRoot, plain) {
		t.Errorf("NeedsNormalization with accented root = true, want false for plain segments")
	}

	// A canonical filename segment (track prefix + 100-byte title + ext)
	// exceeds the 100-byte segment cap but is already normalized.
	longTitle := filepath.Join(root, "A", "B", "01_"+strings.Repeat("a", 100)+".mp3")
	if NeedsNormalization(root, longTitle) {
		t.Errorf("NeedsNormalization(long canonical filename) = true, want false (no re-truncation)")
	}
}

func TestNormalizedPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "music")

	got, changed := NormalizedPath(root, filepath.Join(root, "Sofía_Cámara", "Canción", "El Niño.wav"))
	want := filepath.Join(root, "Sofia_Camara", "Cancion", "El_Nino.wav")
	if !changed || got != want {
		t.Errorf("NormalizedPath(accented) = %q, %t; want %q, true", got, changed, want)
	}

	plain := filepath.Join(root, "A_B", "C_D", "01_E_F.mp3")
	got, changed = NormalizedPath(root, plain)
	if changed || got != plain {
		t.Errorf("NormalizedPath(plain) = %q, %t; want unchanged, false", got, changed)
	}

	outside := filepath.Join(t.TempDir(), "Sofía", "song.mp3")
	got, changed = NormalizedPath(root, outside)
	if changed || got != outside {
		t.Errorf("NormalizedPath(outside) = %q, %t; want unchanged, false", got, changed)
	}
}
