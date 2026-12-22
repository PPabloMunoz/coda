package store

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync/atomic"
	"testing"

	apperrors "github.com/ppablomunoz/coda/internal/errors"
	"github.com/ppablomunoz/coda/internal/tags"
	"github.com/ppablomunoz/coda/internal/utils"
)

var errTestRead = errors.New("test tag read failure")

// stubSyncProperties makes the properties pass return usable quality so
// settled-file assertions behave as they did pre-quality (a real read on
// the tests' dummy files would report zeros and never settle).
func stubSyncProperties(t testing.TB) {
	t.Helper()
	prev := syncReadProperties
	syncReadProperties = func(context.Context, string) (tags.AudioProperties, error) {
		return tags.AudioProperties{
			Format:     "mpeg",
			BitRate:    256,
			SampleRate: 44100,
			Channels:   2,
			BitDepth:   16,
			DurationMs: 1234,
		}, nil
	}
	t.Cleanup(func() { syncReadProperties = prev })
}

func itoa(i int) string { return strconv.Itoa(i) }

func testBenchLog() utils.Logger { return utils.NewWithWriter(io.Discard) }

// TestSyncIncrementalSkipsTagReads is the #46 regression: a settled rescan
// must not re-read tags. The first sync reads once to store evidence; the
// second sync with identical size+mtime skips the parse entirely.
func TestSyncIncrementalSkipsTagReads(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	calls := atomic.Int32{}
	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		calls.Add(1)
		return &tags.Snapshot{MBReleaseTrackID: testTrackID}, nil
	}
	defer func() { syncReadTags = prev }()

	files := []ScannedFile{
		{LibraryRoot: root, Path: root + "/a.mp3", SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3"},
		{LibraryRoot: root, Path: root + "/b.mp3", SizeBytes: 200, MtimeNs: 2000, FormatHint: "mp3"},
	}
	stats, err := st.SyncLocalFiles(ctx(), files, "2024-06-01 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("first SyncLocalFiles = %v", err)
	}
	if calls.Load() != 2 || stats.TagReads != 2 {
		t.Fatalf("first sync reads = %d/%d, want 2/2 (evidence stored once)", calls.Load(), stats.TagReads)
	}

	// Second scan, identical stat: no tag reads, all unchanged.
	calls.Store(0)
	stats2, err := st.SyncLocalFiles(ctx(), files, "2024-06-02 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("second SyncLocalFiles = %v", err)
	}
	if calls.Load() != 0 || stats2.TagReads != 0 {
		t.Errorf("settled rescan reads = %d/%d, want 0/0", calls.Load(), stats2.TagReads)
	}
	if stats2.Unchanged != 2 {
		t.Errorf("Unchanged = %d, want 2", stats2.Unchanged)
	}
	if len(stats2.Failed) != 0 {
		t.Errorf("Failed = %v, want empty", stats2.Failed)
	}

	// A changed file re-reads exactly once.
	calls.Store(0)
	files[0].SizeBytes = 101
	stats3, err := st.SyncLocalFiles(ctx(), files, "2024-06-03 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("changed SyncLocalFiles = %v", err)
	}
	if calls.Load() != 1 || stats3.TagReads != 1 {
		t.Errorf("changed sync reads = %d/%d, want 1/1", calls.Load(), stats3.TagReads)
	}
	if stats3.Unchanged != 1 {
		t.Errorf("Unchanged = %d, want 1 (only the settled file)", stats3.Unchanged)
	}
}

// TestSyncFailedReadRetries ensures a tag failure clears tags_read_at so the
// next scan retries even when size+mtime match.
func TestSyncFailedReadRetries(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	defer func() { syncReadTags = prev }()
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return nil, errTestRead
	}

	f := ScannedFile{LibraryRoot: root, Path: root + "/x.mp3", SizeBytes: 10, MtimeNs: 5, FormatHint: "mp3"}
	stats, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-01 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	if len(stats.Failed) != 1 {
		t.Fatalf("Failed = %v, want 1", stats.Failed)
	}

	// Same stat, but tags_read_at is NULL so it must retry (and fail again).
	stats2, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-02 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("retry SyncLocalFiles = %v", err)
	}
	if len(stats2.Failed) != 1 || stats2.TagReads != 1 {
		t.Errorf("retry Failed=%v TagReads=%d, want 1 failed with 1 read (no skip)", stats2.Failed, stats2.TagReads)
	}
}

// TestAutoLinkCandidatesAfterImport is the #46 acceptance: files with
// unresolved MBIDs become candidates once the track is imported.
func TestAutoLinkCandidatesAfterImport(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{MBReleaseTrackID: testTrackID}, nil
	}
	defer func() { syncReadTags = prev }()

	f := ScannedFile{LibraryRoot: root, Path: root + "/song.mp3", SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3"}
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	// No track yet: no candidate.
	cands, err := st.ListAutoLinkCandidates(ctx(), 0, 100)
	if err != nil {
		t.Fatalf("ListAutoLinkCandidates = %v", err)
	}
	if len(cands) != 0 {
		t.Fatalf("candidates before import = %v, want none", cands)
	}

	// Import the track: the same file becomes a candidate without re-reading tags.
	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	cands, err = st.ListAutoLinkCandidates(ctx(), 0, 100)
	if err != nil {
		t.Fatalf("ListAutoLinkCandidates after import = %v", err)
	}
	if len(cands) != 1 || cands[0].MbTrackID != testTrackID {
		t.Fatalf("candidates after import = %+v, want 1 with %q", cands, testTrackID)
	}
}

// TestListLinkedPathCandidates covers the stale-path heal pass paging:
// only linked rows under active roots surface, with track and paths, and
// the id cursor advances past them.
func TestListLinkedPathCandidates(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{MBReleaseTrackID: testTrackID}, nil
	}
	defer func() { syncReadTags = prev }()

	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	linked := ScannedFile{LibraryRoot: root, Path: root + "/Sofía_Cámara/Canción/01_El_Niño.wav", SizeBytes: 100, MtimeNs: 1000, FormatHint: "wav"}
	unlinked := ScannedFile{LibraryRoot: root, Path: root + "/other.wav", SizeBytes: 100, MtimeNs: 1000, FormatHint: "wav"}
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{linked, unlinked}, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 100}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	var linkedID int64
	for _, f := range files {
		if f.Path == linked.Path {
			linkedID = f.ID
		}
	}
	if linkedID == 0 {
		t.Fatal("linked seed file not found after sync")
	}
	if err := st.Link(ctx(), linkedID, testTrackID, linked.Path, linked.SizeBytes, linked.MtimeNs); err != nil {
		t.Fatalf("Link = %v", err)
	}

	cands, err := st.ListLinkedPathCandidates(ctx(), 0, 100)
	if err != nil {
		t.Fatalf("ListLinkedPathCandidates = %v", err)
	}
	if len(cands) != 1 {
		t.Fatalf("candidates = %+v, want only the linked row", cands)
	}
	if cands[0].ID != linkedID || cands[0].TrackID != testTrackID ||
		cands[0].RootPath != root || cands[0].Path != linked.Path {
		t.Errorf("candidate = %+v, want id=%d track=%q root=%q path=%q",
			cands[0], linkedID, testTrackID, root, linked.Path)
	}

	// The cursor advances past the linked row.
	cands, err = st.ListLinkedPathCandidates(ctx(), linkedID, 100)
	if err != nil {
		t.Fatalf("ListLinkedPathCandidates after cursor = %v", err)
	}
	if len(cands) != 0 {
		t.Errorf("candidates after cursor = %+v, want none", cands)
	}
}

// TestUnlinkedPathCandidatesAndUpdateFilePath covers the normalize pass
// store surface: unlinked paging excludes linked rows, UpdateFilePath
// records a rename (keeping the row unlinked), and a path clash is
// ErrAlreadyExists.
func TestUnlinkedPathCandidatesAndUpdateFilePath(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{MBReleaseTrackID: testTrackID}, nil
	}
	defer func() { syncReadTags = prev }()

	_ = st.CreateArtist(ctx(), Artist{ID: testArtistID, Name: "Test Artist"})
	if err := st.SaveDiscography(ctx(), []FullReleaseParams{testRelease(testTrackID, testRelID, testGroupID)}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}

	legacy := ScannedFile{LibraryRoot: root, Path: root + "/Sofía/Canción.wav", SizeBytes: 100, MtimeNs: 1000, FormatHint: "wav"}
	other := ScannedFile{LibraryRoot: root, Path: root + "/other.wav", SizeBytes: 100, MtimeNs: 1000, FormatHint: "wav"}
	if _, err := st.SyncLocalFiles(ctx(), []ScannedFile{legacy, other}, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(ctx(), FileListOptions{PageOptions: PageOptions{Limit: 100}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	ids := map[string]int64{}
	for _, f := range files {
		ids[f.Path] = f.ID
	}
	if ids[legacy.Path] == 0 || ids[other.Path] == 0 {
		t.Fatalf("seeded ids = %v, want both files", ids)
	}
	// Link the other file: it must leave the unlinked candidate set.
	if err := st.Link(ctx(), ids[other.Path], testTrackID, other.Path, other.SizeBytes, other.MtimeNs); err != nil {
		t.Fatalf("Link = %v", err)
	}

	cands, err := st.ListUnlinkedPathCandidates(ctx(), 0, 100)
	if err != nil {
		t.Fatalf("ListUnlinkedPathCandidates = %v", err)
	}
	if len(cands) != 1 || cands[0].ID != ids[legacy.Path] || cands[0].RootPath != root || cands[0].Path != legacy.Path {
		t.Fatalf("candidates = %+v, want only the unlinked legacy row", cands)
	}

	// Renaming onto the linked file's path clashes.
	err = st.UpdateFilePath(ctx(), ids[legacy.Path], other.Path, legacy.SizeBytes, legacy.MtimeNs)
	if !apperrors.Is(err, apperrors.ErrAlreadyExists) {
		t.Fatalf("UpdateFilePath clash = %v, want ALREADY_EXISTS", err)
	}

	renamed := root + "/Sofia/Cancion.wav"
	if err := st.UpdateFilePath(ctx(), ids[legacy.Path], renamed, legacy.SizeBytes, legacy.MtimeNs+5); err != nil {
		t.Fatalf("UpdateFilePath = %v", err)
	}
	row, err := st.GetFile(ctx(), ids[legacy.Path], false)
	if err != nil {
		t.Fatalf("GetFile after rename = %v", err)
	}
	if row.Path != renamed {
		t.Errorf("row path = %q, want %q", row.Path, renamed)
	}
	if row.TrackID != nil {
		t.Errorf("row track = %q, want still unlinked", *row.TrackID)
	}
	if row.MtimeNs != legacy.MtimeNs+5 {
		t.Errorf("row mtime = %d, want %d", row.MtimeNs, legacy.MtimeNs+5)
	}
}

// TestSyncBatchedUpsert covers >1 chunk (500) to prove multi-row upserts
// handle large libraries without per-row statements.
func TestSyncBatchedUpsert(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	prev := syncReadTags
	stubSyncProperties(t)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{}, nil
	}
	defer func() { syncReadTags = prev }()

	const n = 1200
	files := make([]ScannedFile, 0, n)
	for i := 0; i < n; i++ {
		files = append(files, ScannedFile{
			LibraryRoot: root,
			Path:        root + "/f" + itoa(i) + ".mp3",
			SizeBytes:   int64(100 + i), MtimeNs: int64(1000 + i), FormatHint: "mp3",
		})
	}
	stats, err := st.SyncLocalFiles(ctx(), files, "2024-06-01 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("SyncLocalFiles batched = %v", err)
	}
	if stats.Upserted != n || stats.TagReads != n {
		t.Errorf("batched Upserted=%d TagReads=%d, want %d/%d", stats.Upserted, stats.TagReads, n, n)
	}
	// Settled rescan of the whole batch reads nothing.
	stats2, err := st.SyncLocalFiles(ctx(), files, "2024-06-02 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("rescan batched = %v", err)
	}
	if stats2.TagReads != 0 || stats2.Unchanged != n {
		t.Errorf("rescan TagReads=%d Unchanged=%d, want 0/%d", stats2.TagReads, stats2.Unchanged, n)
	}
}

func BenchmarkSyncSettled(b *testing.B) {
	root := b.TempDir()
	log := testBenchLog()
	st, err := NewStore(root+"/bench.db", []string{root}, log)
	if err != nil {
		b.Fatalf("NewStore = %v", err)
	}
	b.Cleanup(st.Close)
	if err := st.AddRootDirs(ctx()); err != nil {
		b.Fatalf("AddRootDirs = %v", err)
	}
	prev := syncReadTags
	stubSyncProperties(b)
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		return &tags.Snapshot{}, nil
	}
	defer func() { syncReadTags = prev }()

	const n = 2000
	files := make([]ScannedFile, 0, n)
	for i := 0; i < n; i++ {
		files = append(files, ScannedFile{
			LibraryRoot: root,
			Path:        root + "/f" + itoa(i) + ".mp3",
			SizeBytes:   int64(100 + i), MtimeNs: int64(1000 + i), FormatHint: "mp3",
		})
	}
	if _, err := st.SyncLocalFiles(ctx(), files, "2024-06-01 00:00:00", SyncOptions{}); err != nil {
		b.Fatalf("seed SyncLocalFiles = %v", err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.SyncLocalFiles(ctx(), files, "2024-06-02 00:00:00", SyncOptions{}); err != nil {
			b.Fatalf("SyncLocalFiles = %v", err)
		}
	}
}

// TestSyncStoresAudioQuality covers the persisted encoding properties:
// a read-OK sync stores them on the row, and a row whose quality was
// zeroed (as every row is before the audio_quality migration) re-reads
// once to backfill even though its tags are settled.
func TestSyncStoresAudioQuality(t *testing.T) {
	root := t.TempDir()
	st := newTestStore(t, root)

	calls := atomic.Int32{}
	prev := syncReadTags
	syncReadTags = func(_ context.Context, path string) (*tags.Snapshot, error) {
		calls.Add(1)
		return &tags.Snapshot{}, nil
	}
	defer func() { syncReadTags = prev }()
	stubSyncProperties(t)

	f := ScannedFile{LibraryRoot: root, Path: root + "/song.mp3", SizeBytes: 100, MtimeNs: 1000, FormatHint: "mp3"}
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
	got := files[0]
	if got.BitrateKbps != 256 || got.SampleRate != 44100 || got.Channels != 2 || got.BitDepth != 16 || got.DurationMs != 1234 {
		t.Errorf("quality = %d kbps/%d Hz/ch%d/depth%d/%d ms, want stubbed 256/44100/2/16/1234",
			got.BitrateKbps, got.SampleRate, got.Channels, got.BitDepth, got.DurationMs)
	}

	// Simulate a pre-migration row: settled tags, zeroed quality. The
	// next sync must re-read (not settle) and backfill.
	if _, err := st.db.Exec(`UPDATE local_files SET bitrate_kbps=0, sample_rate=0, channels=0, bit_depth=0, duration_ms=0`); err != nil {
		t.Fatalf("zero quality = %v", err)
	}
	calls.Store(0)
	stats, err := st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-02 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("backfill SyncLocalFiles = %v", err)
	}
	if calls.Load() != 1 || stats.TagReads != 1 {
		t.Errorf("backfill reads = %d/%d, want 1/1 (missing quality must not settle)", calls.Load(), stats.TagReads)
	}
	reloaded, err := st.GetFile(ctx(), got.ID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if reloaded.BitrateKbps != 256 || reloaded.SampleRate != 44100 || reloaded.DurationMs != 1234 {
		t.Errorf("backfilled quality = %d/%d/%d, want 256/44100/1234",
			reloaded.BitrateKbps, reloaded.SampleRate, reloaded.DurationMs)
	}

	// Settled again now that quality is present.
	calls.Store(0)
	stats, err = st.SyncLocalFiles(ctx(), []ScannedFile{f}, "2024-06-03 00:00:00", SyncOptions{})
	if err != nil {
		t.Fatalf("settled SyncLocalFiles = %v", err)
	}
	if calls.Load() != 0 || stats.Unchanged != 1 {
		t.Errorf("settled reads=%d unchanged=%d, want 0/1", calls.Load(), stats.Unchanged)
	}
}
