package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tags"
	"github.com/ppablomunoz/coda/internal/utils"
)

const (
	linkTestArtistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
	linkTestGroupID  = "11111111-2222-4333-8444-555555555555"
	linkTestRelID    = "33333333-4444-4555-b666-777777777777"
	linkTestTrackID  = "55555555-6666-4777-b888-999999999999"

	switchTestRelID   = "88888888-9999-4aaa-bbbb-cccccccccccc"
	switchTestTrackID = "99999999-aaaa-4bbb-8ccc-dddddddddddd"
	switchTestRecID   = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
)

func writeLinkWav(t *testing.T, path string) {
	t.Helper()

	const sampleRate = 44100
	const samples = sampleRate / 10
	data := make([]byte, samples*2)

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	sizes := make([]byte, 4)
	binary.LittleEndian.PutUint32(sizes, uint32(36+len(data)))
	buf.Write(sizes)
	buf.WriteString("WAVE")

	buf.WriteString("fmt ")
	binary.LittleEndian.PutUint32(sizes, 16)
	buf.Write(sizes)
	meta := make([]byte, 16)
	binary.LittleEndian.PutUint16(meta[0:], 1)
	binary.LittleEndian.PutUint16(meta[2:], 1)
	binary.LittleEndian.PutUint32(meta[4:], sampleRate)
	binary.LittleEndian.PutUint32(meta[8:], sampleRate*2)
	binary.LittleEndian.PutUint16(meta[12:], 2)
	binary.LittleEndian.PutUint16(meta[14:], 16)
	buf.Write(meta)

	buf.WriteString("data")
	binary.LittleEndian.PutUint32(sizes, uint32(len(data)))
	buf.Write(sizes)
	buf.Write(data)

	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write wav: %v", err)
	}
}

func seedLinkRelease(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	if err := st.CreateArtist(ctx, store.Artist{ID: linkTestArtistID, Name: "Link Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	credit := []store.CreditEntry{{ArtistID: linkTestArtistID, Name: "Link Artist", CreditedName: "Link Artist"}}
	if err := st.SaveDiscography(ctx, []store.FullReleaseParams{{
		ID: linkTestRelID, Title: "Link Release", Credit: credit,
		Group: store.ReleaseGroupParams{ID: linkTestGroupID, Title: "Link Group", Type: "album", Credit: credit},
		Tracks: []store.TrackParams{{
			ID: linkTestTrackID, ReleaseID: linkTestRelID,
			Disc: 1, Position: 1, Number: "1", Title: "Link Track",
			Credit:      credit,
			RecordingID: "77777777-8888-4999-baaa-bbbbbbbbbbbb",
		}},
	}}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
}

// mockSwitchRelease serves the tagged release from MusicBrainz. Status is a
// parameter so the any-status policy is covered by the same fixture.
func mockSwitchRelease(env *testEnv, status string) {
	env.mbMux.HandleFunc("/release/"+switchTestRelID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Release{
			ID: switchTestRelID, Title: "Tagged Release", Status: status,
			ReleaseGroup: musicbrainz.ReleaseGroup{
				ID: linkTestGroupID, Title: "Link Group", PrimaryType: "Album",
			},
			Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
				ID: switchTestTrackID, Position: 1, Number: "1", Title: "Tagged Track",
				Recording: musicbrainz.RecordingRef{ID: switchTestRecID},
			}}}},
		})
	})
}

func syncLinkWav(t *testing.T, st *store.Store, root, name string) (int64, string) {
	t.Helper()
	path := filepath.Join(root, name)
	writeLinkWav(t, path)
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat = %v", err)
	}
	if _, err := st.SyncLocalFiles(context.Background(), []store.ScannedFile{{
		LibraryRoot: root, Path: path,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, time.Now().UTC().Format(time.RFC3339), store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(context.Background(), store.FileListOptions{PageOptions: store.PageOptions{Limit: 100}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	for _, f := range files {
		if f.Path == path {
			return f.ID, f.Path
		}
	}
	t.Fatalf("synced file %q not found", path)
	return 0, ""
}

// syncTaggedWav creates a WAV with the given MusicBrainz tags and scans it,
// so the handler under test reads the same evidence the Unlinked page shows.
func syncTaggedWav(t *testing.T, st *store.Store, root, name string, snap tags.Snapshot) (int64, string) {
	t.Helper()
	path := filepath.Join(root, name)
	writeLinkWav(t, path)
	if err := tags.WriteTags(context.Background(), path, tags.ToMap(&snap)); err != nil {
		t.Fatalf("WriteTags = %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat = %v", err)
	}
	if _, err := st.SyncLocalFiles(context.Background(), []store.ScannedFile{{
		LibraryRoot: root, Path: path,
		SizeBytes: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), FormatHint: "wav",
	}}, time.Now().UTC().Format(time.RFC3339), store.SyncOptions{}); err != nil {
		t.Fatalf("SyncLocalFiles = %v", err)
	}
	files, _, err := st.ListFiles(context.Background(), store.FileListOptions{PageOptions: store.PageOptions{Limit: 100}})
	if err != nil {
		t.Fatalf("ListFiles = %v", err)
	}
	for _, f := range files {
		if f.Path == path {
			return f.ID, f.Path
		}
	}
	t.Fatalf("synced file %q not found", path)
	return 0, ""
}

// TestGetLocalFileIncludesAudioQuality pins the persisted encoding
// properties on the single-file response the popup renders from: the
// synced fixture WAV is mono 44.1kHz/16-bit (~705 kbps, 100ms).
func TestGetLocalFileIncludesAudioQuality(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	id, _ := syncLinkWav(t, env.st, root, "song.wav")

	w := doRequest(t, env.router, "GET", "/api/v1/files/"+itoa(id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET file = %d (body %q)", w.Code, w.Body.String())
	}
	var got struct {
		BitrateKbps int `json:"bitrate_kbps"`
		SampleRate  int `json:"sample_rate"`
		Channels    int `json:"channels"`
		BitDepth    int `json:"bit_depth"`
		DurationMs  int `json:"duration_ms"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode file = %v", err)
	}
	if got.SampleRate != 44100 || got.Channels != 1 || got.BitDepth != 16 {
		t.Errorf("quality = %d Hz/%d ch/%d-bit, want 44100/1/16",
			got.SampleRate, got.Channels, got.BitDepth)
	}
	if got.BitrateKbps < 700 || got.BitrateKbps > 710 {
		t.Errorf("bitrate_kbps = %d, want ~705", got.BitrateKbps)
	}
	if got.DurationMs < 90 || got.DurationMs > 110 {
		t.Errorf("duration_ms = %d, want ~100", got.DurationMs)
	}
}

// TestLinkConcurrentSameDestination fires two link requests for different
// files at the same track concurrently: exactly one must win with 204, the
// other must fail with 409, and no file may be lost.
func TestLinkConcurrentSameDestination(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)

	idA, pathA := syncLinkWav(t, env.st, root, "a.wav")
	idB, pathB := syncLinkWav(t, env.st, root, "b.wav")

	type outcome struct{ code int }
	outcomes := make([]outcome, 2)
	var wg sync.WaitGroup
	for i, id := range []int64{idA, idB} {
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			w := doRequest(t, env.router, "POST",
				"/api/v1/files/"+itoa(id)+"/link",
				map[string]string{"track_id": linkTestTrackID})
			outcomes[i] = outcome{w.Code}
		}(i, id)
	}
	wg.Wait()

	var ok204, conflict409 int
	for _, o := range outcomes {
		switch o.code {
		case http.StatusNoContent:
			ok204++
		case http.StatusConflict:
			conflict409++
		default:
			t.Errorf("link status = %d, want 204 or 409", o.code)
		}
	}
	if ok204 != 1 || conflict409 != 1 {
		t.Fatalf("204=%d 409=%d, want exactly one of each", ok204, conflict409)
	}

	// No lost file: the winner moved to its canonical path, the loser is
	// still at its source path with its DB row unlinked.
	rowA, err := env.st.GetFile(context.Background(), idA, false)
	if err != nil {
		t.Fatal(err)
	}
	rowB, err := env.st.GetFile(context.Background(), idB, false)
	if err != nil {
		t.Fatal(err)
	}
	var winner, loser *store.LocalFile
	var loserSrc string
	switch {
	case rowA.TrackID != nil && rowB.TrackID == nil:
		winner, loser, loserSrc = rowA, rowB, pathB
	case rowB.TrackID != nil && rowA.TrackID == nil:
		winner, loser, loserSrc = rowB, rowA, pathA
	default:
		t.Fatalf("linked states A=%v B=%v, want exactly one linked", rowA.TrackID, rowB.TrackID)
	}
	if _, err := os.Stat(winner.Path); err != nil {
		t.Errorf("winner file missing at %q: %v", winner.Path, err)
	}
	if loser.Path != loserSrc {
		t.Errorf("loser path = %q, want untouched %q", loser.Path, loserSrc)
	}
	if _, err := os.Stat(loserSrc); err != nil {
		t.Errorf("loser file missing at %q: %v", loserSrc, err)
	}
}

// TestLinkMissingEntitiesAre404 guards the shared pipeline's error mapping:
// unknown files and tracks answer 404, never 500.
func TestLinkMissingEntitiesAre404(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	id, _ := syncLinkWav(t, env.st, root, "a.wav")

	w := doRequest(t, env.router, "POST", "/api/v1/files/999999/link",
		map[string]string{"track_id": linkTestTrackID})
	if w.Code != http.StatusNotFound {
		t.Errorf("missing file = %d, want 404", w.Code)
	}

	w = doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(id)+"/link",
		map[string]string{"track_id": "00000000-0000-4000-8000-000000000000"})
	if w.Code != http.StatusNotFound {
		t.Errorf("missing track = %d, want 404", w.Code)
	}
}

// assertAPIError checks the HTTP status and the JSON "code" field of an
// error response.
func assertAPIError(t *testing.T, w *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if w.Code != wantStatus {
		t.Errorf("status = %d, want %d (body %q)", w.Code, wantStatus, w.Body.String())
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Errorf("body is not a JSON error object: %v (body %q)", err, w.Body.String())
		return
	}
	if body.Code != wantCode {
		t.Errorf("code = %q, want %q (body %q)", body.Code, wantCode, w.Body.String())
	}
}

// deactivateAllRoots soft-deactivates every root in env's database by opening
// the same DB with an empty root set, mirroring a root removed from config.
func deactivateAllRoots(t *testing.T, env *testEnv) {
	t.Helper()
	st2, err := store.NewStore(env.dbPath, nil, utils.NewWithWriter(io.Discard))
	if err != nil {
		t.Fatalf("NewStore = %v", err)
	}
	t.Cleanup(st2.Close)
	if err := st2.AddRootDirs(context.Background()); err != nil {
		t.Fatalf("AddRootDirs = %v", err)
	}
}

// TestFileActionsMissingEntitiesAre404 is the table-driven guard for issue
// #37: every file action on a missing file, and linking to an unknown
// track, must answer 404 NOT_FOUND, never 500.
func TestFileActionsMissingEntitiesAre404(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	id, _ := syncLinkWav(t, env.st, root, "a.wav")

	const unknownTrackID = "00000000-0000-4000-8000-000000000000"

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"get file", "GET", "/api/v1/files/999999", nil},
		{"suggestions", "GET", "/api/v1/files/999999/suggestions", nil},
		{"link", "POST", "/api/v1/files/999999/link", map[string]string{"track_id": linkTestTrackID}},
		{"unlink", "DELETE", "/api/v1/files/999999/link", nil},
		{"refresh", "POST", "/api/v1/files/999999/refresh", nil},
		{"delete", "DELETE", "/api/v1/files/999999", nil},
		{"link unknown track", "POST", "/api/v1/files/" + itoa(id) + "/link", map[string]string{"track_id": unknownTrackID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doRequest(t, env.router, tc.method, tc.path, tc.body)
			assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
		})
	}
}

// TestFileActionsInactiveRootAre404 removes the root from config (rows and
// links are kept but hidden) and checks every file action answers 404
// NOT_FOUND for the now-hidden file.
func TestFileActionsInactiveRootAre404(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	id, _ := syncLinkWav(t, env.st, root, "a.wav")
	deactivateAllRoots(t, env)

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"get file", "GET", "/api/v1/files/" + itoa(id), nil},
		{"suggestions", "GET", "/api/v1/files/" + itoa(id) + "/suggestions", nil},
		{"link", "POST", "/api/v1/files/" + itoa(id) + "/link", map[string]string{"track_id": linkTestTrackID}},
		{"unlink", "DELETE", "/api/v1/files/" + itoa(id) + "/link", nil},
		{"refresh", "POST", "/api/v1/files/" + itoa(id) + "/refresh", nil},
		{"delete", "DELETE", "/api/v1/files/" + itoa(id), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doRequest(t, env.router, tc.method, tc.path, tc.body)
			assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
		})
	}
}

// TestLinkOccupiedDestinationIs409 links one file to a track, then links a
// second file to the same track: the second call must fail 409
// ALREADY_EXISTS with the source file untouched.
func TestLinkOccupiedDestinationIs409(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	idA, _ := syncLinkWav(t, env.st, root, "a.wav")
	idB, pathB := syncLinkWav(t, env.st, root, "b.wav")

	// Occupy the canonical destination with the first file.
	w := doRequest(t, env.router, "POST", "/api/v1/files/"+itoa(idA)+"/link",
		map[string]string{"track_id": linkTestTrackID})
	if w.Code != http.StatusNoContent {
		t.Fatalf("first link = %d, want 204", w.Code)
	}

	w = doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(idB)+"/link",
		map[string]string{"track_id": linkTestTrackID})
	assertAPIError(t, w, http.StatusConflict, "ALREADY_EXISTS")

	// The loser is untouched at its source path with its DB row unlinked.
	rowB, err := env.st.GetFile(context.Background(), idB, false)
	if err != nil {
		t.Fatal(err)
	}
	if rowB.TrackID != nil {
		t.Errorf("loser TrackID = %v, want nil (unlinked)", *rowB.TrackID)
	}
	if rowB.Path != pathB {
		t.Errorf("loser path = %q, want untouched %q", rowB.Path, pathB)
	}
	if _, err := os.Stat(pathB); err != nil {
		t.Errorf("loser file missing at %q: %v", pathB, err)
	}
}

// TestSwitchFileReleaseHappyPath switches a group's saved release to the
// release tagged on an unlinked file and leaves the file unlinked.
func TestSwitchFileReleaseHappyPath(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)

	fileID, _ := syncTaggedWav(t, env.st, root, "tagged.wav", tags.Snapshot{
		Title:            "Tagged Track",
		MBReleaseGroupID: linkTestGroupID,
		MBAlbumID:        switchTestRelID,
		MBReleaseTrackID: switchTestTrackID,
	})
	mockSwitchRelease(env, "Official")

	w := doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(fileID)+"/switch-release", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("switch = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Changed      bool   `json:"changed"`
		ReleaseID    string `json:"release_id"`
		ReleaseTitle string `json:"release_title"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v", err)
	}
	if !body.Changed || body.ReleaseID != switchTestRelID || body.ReleaseTitle != "Tagged Release" {
		t.Errorf("response = %+v", body)
	}

	gotID, err := env.st.GetReleaseIDOfGroup(context.Background(), linkTestGroupID)
	if err != nil {
		t.Fatalf("GetReleaseIDOfGroup = %v", err)
	}
	if gotID != switchTestRelID {
		t.Errorf("saved release = %q, want %q", gotID, switchTestRelID)
	}
	if _, err := env.st.GetRelease(context.Background(), linkTestRelID, false); err == nil {
		t.Error("outgoing release still present")
	}
	row, err := env.st.GetFile(context.Background(), fileID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if row.TrackID != nil {
		t.Errorf("file track = %v, want unlinked", row.TrackID)
	}
}

// TestSwitchFileReleaseAcceptsNonOfficial confirms the tag-driven path
// accepts any release status, unlike the release-group picker.
func TestSwitchFileReleaseAcceptsNonOfficial(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	fileID, _ := syncTaggedWav(t, env.st, root, "bootleg.wav", tags.Snapshot{
		MBReleaseGroupID: linkTestGroupID,
		MBAlbumID:        switchTestRelID,
	})
	mockSwitchRelease(env, "Bootleg")

	w := doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(fileID)+"/switch-release", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("switch bootleg = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	gotID, err := env.st.GetReleaseIDOfGroup(context.Background(), linkTestGroupID)
	if err != nil {
		t.Fatalf("GetReleaseIDOfGroup = %v", err)
	}
	if gotID != switchTestRelID {
		t.Errorf("saved release = %q, want %q", gotID, switchTestRelID)
	}
}

// TestSwitchFileReleaseRefusesLinkedRelease is the strict guard: the saved
// release still has a linked file, so nothing changes.
func TestSwitchFileReleaseRefusesLinkedRelease(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)

	linkedID, linkedPath := syncLinkWav(t, env.st, root, "linked.wav")
	linked, err := env.st.GetFile(context.Background(), linkedID, false)
	if err != nil {
		t.Fatalf("GetFile linked = %v", err)
	}
	if err := env.st.Link(context.Background(), linkedID, linkTestTrackID,
		linkedPath, linked.SizeBytes, linked.MtimeNs); err != nil {
		t.Fatalf("Link = %v", err)
	}

	fileID, _ := syncTaggedWav(t, env.st, root, "tagged.wav", tags.Snapshot{
		MBReleaseGroupID: linkTestGroupID,
		MBAlbumID:        switchTestRelID,
	})
	mockSwitchRelease(env, "Official")

	w := doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(fileID)+"/switch-release", nil)
	assertAPIError(t, w, http.StatusConflict, "ALREADY_EXISTS")

	gotID, err := env.st.GetReleaseIDOfGroup(context.Background(), linkTestGroupID)
	if err != nil {
		t.Fatalf("GetReleaseIDOfGroup = %v", err)
	}
	if gotID != linkTestRelID {
		t.Errorf("saved release = %q, want unchanged %q", gotID, linkTestRelID)
	}
	row, err := env.st.GetFile(context.Background(), fileID, false)
	if err != nil {
		t.Fatalf("GetFile tagged = %v", err)
	}
	if row.TrackID != nil {
		t.Errorf("tagged file track = %v, want unlinked", row.TrackID)
	}
}

// TestSwitchFileReleaseRequiresTags rejects files without both MBIDs.
func TestSwitchFileReleaseRequiresTags(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	fileID, _ := syncLinkWav(t, env.st, root, "untagged.wav")

	w := doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(fileID)+"/switch-release", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_INPUT")
}

// TestSwitchFileReleaseMissingGroup answers 404 when the tagged group was
// never imported, and leaves the file alone.
func TestSwitchFileReleaseMissingGroup(t *testing.T) {
	const missingGroupID = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	root := t.TempDir()
	env := newTestEnv(t, root)
	fileID, _ := syncTaggedWav(t, env.st, root, "orphan.wav", tags.Snapshot{
		MBReleaseGroupID: missingGroupID,
		MBAlbumID:        switchTestRelID,
	})

	w := doRequest(t, env.router, "POST",
		"/api/v1/files/"+itoa(fileID)+"/switch-release", nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")
	row, err := env.st.GetFile(context.Background(), fileID, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if row.TrackID != nil {
		t.Errorf("file track = %v, want unlinked", row.TrackID)
	}
}

func itoa(id int64) string {
	if id == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := id < 0
	if neg {
		id = -id
	}
	for id > 0 {
		i--
		buf[i] = byte('0' + id%10)
		id /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestFileJSONTimestampsAreRFC3339 guards issue #48: scanned_at must parse
// as RFC3339 (Safari cannot parse the legacy space format) while mtime_ns
// stays a raw Unix-nanosecond integer for change detection.
func TestFileJSONTimestampsAreRFC3339(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	id, _ := syncLinkWav(t, env.st, root, "a.wav")

	w := doRequest(t, env.router, "GET", "/api/v1/files/"+itoa(id), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get file = %d, want 200", w.Code)
	}
	var body struct {
		MtimeNs   int64  `json:"mtime_ns"`
		ScannedAt string `json:"scanned_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode file = %v", err)
	}
	if body.MtimeNs <= 0 {
		t.Errorf("mtime_ns = %d, want positive UnixNano", body.MtimeNs)
	}
	if _, err := time.Parse(time.RFC3339, body.ScannedAt); err != nil {
		t.Errorf("scanned_at = %q, want RFC3339: %v", body.ScannedAt, err)
	}
}

// TestDeleteFileRequiresUnlink guards the file delete guard: a linked file
// is refused with 409 and left untouched; after unlinking the delete removes
// the file from disk and drops its row.
func TestDeleteFileRequiresUnlink(t *testing.T) {
	root := t.TempDir()
	env := newTestEnv(t, root)
	seedLinkRelease(t, env.st)
	id, path := syncLinkWav(t, env.st, root, "a.wav")
	ctx := context.Background()

	f, err := env.st.GetFile(ctx, id, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if err := env.st.Link(ctx, id, linkTestTrackID, path, f.SizeBytes, f.MtimeNs); err != nil {
		t.Fatalf("Link = %v", err)
	}

	w := doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id), nil)
	assertAPIError(t, w, http.StatusConflict, "ALREADY_EXISTS")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("linked file missing at %q: %v", path, err)
	}
	row, err := env.st.GetFile(ctx, id, false)
	if err != nil {
		t.Fatalf("GetFile after refused delete = %v", err)
	}
	if row.TrackID == nil {
		t.Error("file track = nil after refused delete, want still linked")
	}

	w = doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id)+"/link", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("unlink = %d, want 204 (%s)", w.Code, w.Body.String())
	}

	w = doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id), nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204 (%s)", w.Code, w.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("stat after delete = %v, want file gone", err)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/files/"+itoa(id), nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")

	w = doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id), nil)
	assertAPIError(t, w, http.StatusNotFound, "NOT_FOUND")

	w = doRequest(t, env.router, "DELETE", "/api/v1/files/abc", nil)
	assertAPIError(t, w, http.StatusBadRequest, "INVALID_ID")
}

// TestDeleteFileRemovesEmptyParentDir guards the folder cleanup on explicit
// delete: deleting the last file in a folder removes that folder (immediate
// parent only, never the root), while a folder holding anything else —
// another file, a stray sidecar, a subfolder — is kept untouched.
func TestDeleteFileRemovesEmptyParentDir(t *testing.T) {
	deleteOK := func(t *testing.T, env *testEnv, id int64) {
		t.Helper()
		w := doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id), nil)
		if w.Code != http.StatusNoContent {
			t.Fatalf("delete = %d, want 204 (%s)", w.Code, w.Body.String())
		}
	}
	syncIn := func(t *testing.T, env *testEnv, root, rel string) (int64, string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatalf("mkdir = %v", err)
		}
		return syncLinkWav(t, env.st, root, rel)
	}
	assertGone := func(t *testing.T, path string) {
		t.Helper()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("stat %q = %v, want gone", path, err)
		}
	}
	assertPresent := func(t *testing.T, path string) {
		t.Helper()
		if _, err := os.Stat(path); err != nil {
			t.Errorf("stat %q = %v, want present", path, err)
		}
	}

	t.Run("last file in folder removes it", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		id, path := syncIn(t, env, root, filepath.Join("album", "a.wav"))

		deleteOK(t, env, id)

		assertGone(t, path)
		assertGone(t, filepath.Join(root, "album"))
		assertPresent(t, root)
	})

	t.Run("folder stays until last file deleted", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		album := filepath.Join(root, "album")
		idA, _ := syncIn(t, env, root, filepath.Join("album", "a.wav"))
		idB, _ := syncIn(t, env, root, filepath.Join("album", "b.wav"))

		deleteOK(t, env, idA)
		assertPresent(t, album)

		deleteOK(t, env, idB)
		assertGone(t, album)
	})

	t.Run("stray entries keep folder", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		id, _ := syncIn(t, env, root, filepath.Join("album", "a.wav"))
		album := filepath.Join(root, "album")
		if err := os.WriteFile(filepath.Join(album, "notes.txt"), []byte("hi"), 0o644); err != nil {
			t.Fatalf("write stray = %v", err)
		}
		if err := os.MkdirAll(filepath.Join(album, "cd1"), 0o755); err != nil {
			t.Fatalf("mkdir stray = %v", err)
		}

		deleteOK(t, env, id)

		assertPresent(t, album)
		assertPresent(t, filepath.Join(album, "notes.txt"))
	})

	t.Run("file in root keeps root", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		id, _ := syncIn(t, env, root, "a.wav")

		deleteOK(t, env, id)

		assertPresent(t, root)
	})

	t.Run("only immediate parent removed", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		id, _ := syncIn(t, env, root, filepath.Join("artist", "album", "a.wav"))

		deleteOK(t, env, id)

		assertGone(t, filepath.Join(root, "artist", "album"))
		assertPresent(t, filepath.Join(root, "artist"))
	})

	t.Run("linked refusal leaves folder untouched", func(t *testing.T) {
		root := t.TempDir()
		env := newTestEnv(t, root)
		seedLinkRelease(t, env.st)
		id, path := syncIn(t, env, root, filepath.Join("album", "a.wav"))
		ctx := context.Background()
		f, err := env.st.GetFile(ctx, id, false)
		if err != nil {
			t.Fatalf("GetFile = %v", err)
		}
		if err := env.st.Link(ctx, id, linkTestTrackID, path, f.SizeBytes, f.MtimeNs); err != nil {
			t.Fatalf("Link = %v", err)
		}

		w := doRequest(t, env.router, "DELETE", "/api/v1/files/"+itoa(id), nil)
		assertAPIError(t, w, http.StatusConflict, "ALREADY_EXISTS")
		assertPresent(t, path)
		assertPresent(t, filepath.Join(root, "album"))
	})
}
