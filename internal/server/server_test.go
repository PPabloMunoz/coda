package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/ppablomunoz/coda/internal/artwork"
	"github.com/ppablomunoz/coda/internal/musicbrainz"
	"github.com/ppablomunoz/coda/internal/store"
	"github.com/ppablomunoz/coda/internal/tasks"
	"github.com/ppablomunoz/coda/internal/utils"
)

func init() { gin.SetMode(gin.TestMode) }

type testEnv struct {
	router   *gin.Engine
	st       *store.Store
	queue    *tasks.Queue
	mbSrv    *httptest.Server
	mbMux    *http.ServeMux
	coverDir string
	dbPath   string
}

func newTestEnv(t *testing.T, roots ...string) *testEnv {
	t.Helper()
	return newTestEnvWithArt(t, nil, roots...)
}

func newTestEnvWithArt(t *testing.T, art *artwork.Fetcher, roots ...string) *testEnv {
	t.Helper()
	return newTestEnvWithArtAndOptions(t, art, Options{}, roots...)
}

func newTestEnvWithArtAndOptions(t *testing.T, art *artwork.Fetcher, opts Options, roots ...string) *testEnv {
	t.Helper()
	log := utils.NewWithWriter(io.Discard)
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.NewStore(dbPath, roots, log)
	if err != nil {
		t.Fatalf("NewStore = %v", err)
	}
	t.Cleanup(st.Close)
	if len(roots) > 0 {
		if err := st.AddRootDirs(context.Background()); err != nil {
			t.Fatalf("AddRootDirs = %v", err)
		}
	}
	q := tasks.NewQueue(log, st)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	mb, err := musicbrainz.New(musicbrainz.Config{UserAgent: "coda-test", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("mb New = %v", err)
	}
	coverDir := t.TempDir()
	router := NewHandler(log, st, mb, q, art, coverDir, opts)
	return &testEnv{router: router, st: st, queue: q, mbSrv: srv, mbMux: mux, coverDir: coverDir, dbPath: dbPath}
}

func doRequest(t *testing.T, router *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal = %v", err)
		}
		rdr = bytes.NewReader(buf)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Host = "localhost"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

func TestHealth(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/health", nil)
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Errorf("health = %d %q", w.Code, w.Body.String())
	}
}

func TestPostScan(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "POST", "/api/v1/scan", nil)
	if w.Code != http.StatusAccepted {
		t.Errorf("scan = %d, want 202", w.Code)
	}

	w = doRequest(t, env.router, "POST", "/api/v1/scan?force_prune=true", nil)
	if w.Code != http.StatusAccepted {
		t.Errorf("force scan = %d, want 202", w.Code)
	}

	w = doRequest(t, env.router, "POST", "/api/v1/scan?force_prune=maybe", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad force_prune = %d, want 400", w.Code)
	}
}

func TestGetScanStatus(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/scan/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var idle struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &idle); err != nil {
		t.Fatalf("decode idle = %v", err)
	}
	if idle.State != "idle" {
		t.Errorf("state = %q, want idle", idle.State)
	}

	w = doRequest(t, env.router, "POST", "/api/v1/scan", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("scan = %d, want 202", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/scan/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status after enqueue = %d, want 200", w.Code)
	}
	var queued struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil {
		t.Fatalf("decode queued = %v", err)
	}
	if queued.State != "queued" {
		t.Errorf("state = %q, want queued", queued.State)
	}
}

func TestPostScanUnlinked(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/scan/unlinked/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var idle struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &idle); err != nil {
		t.Fatalf("decode idle = %v", err)
	}
	if idle.State != "idle" {
		t.Errorf("state = %q, want idle", idle.State)
	}

	w = doRequest(t, env.router, "POST", "/api/v1/scan/unlinked", nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("rescan = %d, want 202", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/scan/unlinked/status", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status after enqueue = %d, want 200", w.Code)
	}
	var queued struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &queued); err != nil {
		t.Fatalf("decode queued = %v", err)
	}
	if queued.State != "queued" {
		t.Errorf("state = %q, want queued", queued.State)
	}
}

func TestParseLimitAndOffset(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/artists?limit=0", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("limit=0 = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/artists?limit=abc", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("limit=abc = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/artists?offset=-1", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("offset=-1 = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/artists?limit=5&offset=0", nil)
	if w.Code != http.StatusOK {
		t.Errorf("valid = %d, want 200", w.Code)
	}
}

func TestRequireHelpers(t *testing.T) {
	if _, err := requireMBID("not-a-uuid"); err == nil {
		t.Error("bad MBID = nil")
	}
	if _, err := requireLocalFileID("0"); err == nil {
		t.Error("file id 0 = nil")
	}
	if _, err := requireLocalFileID("abc"); err == nil {
		t.Error("file id abc = nil")
	}
	if s, err := requireOptionalMBID(""); err != nil || s != "" {
		t.Errorf("optional empty = %q, %v", s, err)
	}
	if _, err := requireOptionalMBID("bad"); err == nil {
		t.Error("optional bad = nil")
	}
	if b, err := parseOptionalBool(""); err != nil || b != nil {
		t.Errorf("optional bool empty = %v, %v", b, err)
	}
	if _, err := parseOptionalBool("maybe"); err == nil {
		t.Error("optional bool maybe = nil")
	}
}

func TestHttpStatusFor(t *testing.T) {
	cases := map[string]int{
		"NOT_FOUND": 404, "UNAUTHORIZED": 401, "FORBIDDEN": 403,
		"ALREADY_EXISTS": 409, "INVALID_INPUT": 400, "INVALID_ID": 400,
		"PAYLOAD_TOO_LARGE": 413, "INVALID_HOST": 421,
		"MUSICBRAINZ_FAILED": 502, "UNKNOWN": 500, "": 500,
	}
	for code, want := range cases {
		if got := httpStatusFor(code); got != want {
			t.Errorf("%q = %d, want %d", code, got, want)
		}
	}
}

func TestGetArtistErrors(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/artists/not-uuid", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/artists/d5b32d03-2aaf-4baf-ba5d-3721d095b833", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing = %d, want 404", w.Code)
	}
}

func TestSearchMusicBrainzValidation(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/musicbrainz/artists?q=a", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("short q = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/musicbrainz/artists?q=ab&limit=99", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad limit = %d, want 400", w.Code)
	}
}

func TestSearchMusicBrainzSuccess(t *testing.T) {
	env := newTestEnv(t)
	env.mbMux.HandleFunc("/artist", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"artists": []any{map[string]any{"id": "1", "name": "Beatles", "score": 100}},
		})
	})
	w := doRequest(t, env.router, "GET", "/api/v1/musicbrainz/artists?q=beatles", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("search = %d %s", w.Code, w.Body.String())
	}
	var resp Response[[]musicbrainz.ArtistSearchResult]
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode = %v", err)
	}
	if resp.Total != 1 {
		t.Errorf("total = %d, want 1", resp.Total)
	}
}

func TestGetReleaseGroupsValidation(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/release-groups?type=bogus", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad type = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/release-groups?primary=true", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("primary w/o artist = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/release-groups?artist=bad", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad artist = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/release-groups?limit=5", nil)
	if w.Code != http.StatusOK {
		t.Errorf("valid = %d, want 200", w.Code)
	}
}

func TestGetReleasesValidation(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/releases", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing group = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/releases?group=d5b32d03-2aaf-4baf-ba5d-3721d095b833", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing = %d, want 404", w.Code)
	}
}

func TestGetLocalFilesValidation(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/files?linked=maybe", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad linked = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/files/abc", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/files/999", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing = %d, want 404", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/files?limit=5", nil)
	if w.Code != http.StatusOK {
		t.Errorf("valid = %d, want 200", w.Code)
	}
}

// TestPostLinkRejectsInvalidTrackID guards the link handler's report of a
// bad track_id: it must answer 400 with a JSON error, never an empty 200.
func TestPostLinkRejectsInvalidTrackID(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "POST", "/api/v1/files/1/link",
		map[string]string{"track_id": "not-a-uuid"})
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad track_id = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "INVALID_ID") {
		t.Errorf("body = %q, want an INVALID_ID error object", w.Body.String())
	}
}

func TestLibraryStatsEmpty(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/stats", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stats = %d", w.Code)
	}
}

func TestPostArtistFlow(t *testing.T) {
	env := newTestEnv(t)
	id := "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
	env.mbMux.HandleFunc("/artist/"+id, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Artist{ID: id, Name: "Test"})
	})

	// Invalid body.
	w := doRequest(t, env.router, "POST", "/api/v1/artists", map[string]string{"id": "bad"})
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}

	// Create → 201.
	w = doRequest(t, env.router, "POST", "/api/v1/artists", map[string]string{"id": id})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s, want 201", w.Code, w.Body.String())
	}

	// Same id again → 200 with the existing artist (refresh requeued).
	w = doRequest(t, env.router, "POST", "/api/v1/artists", map[string]string{"id": id})
	if w.Code != http.StatusOK {
		t.Errorf("dup = %d, want 200", w.Code)
	}

	// Refresh → 202.
	w = doRequest(t, env.router, "POST", "/api/v1/artists/"+id+"/refresh", nil)
	if w.Code != http.StatusAccepted {
		t.Errorf("refresh = %d, want 202", w.Code)
	}

	// Import status → 200.
	w = doRequest(t, env.router, "GET", "/api/v1/artists/"+id+"/import", nil)
	if w.Code != http.StatusOK {
		t.Errorf("import status = %d, want 200", w.Code)
	}

	// Delete → 200, then get → 404.
	w = doRequest(t, env.router, "DELETE", "/api/v1/artists/"+id, nil)
	if w.Code != http.StatusOK {
		t.Errorf("delete = %d, want 200", w.Code)
	}
	w = doRequest(t, env.router, "GET", "/api/v1/artists/"+id, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("after delete = %d, want 404", w.Code)
	}
}

func TestDeleteReleaseGroupFlow(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "DELETE", "/api/v1/release-groups/d5b32d03-2aaf-4baf-ba5d-3721d095b833", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing delete = %d, want 404", w.Code)
	}
	w = doRequest(t, env.router, "DELETE", "/api/v1/release-groups/bad", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}
}

func TestListGroupReleases(t *testing.T) {
	groupID := "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
	env := newTestEnv(t)
	env.mbMux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("release-group") != groupID {
			t.Errorf("release-group = %q, want %q", q.Get("release-group"), groupID)
		}
		if q.Get("status") != "official" {
			t.Errorf("status = %q, want official", q.Get("status"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 2,
			"releases": []musicbrainz.Release{
				{ID: "11111111-1111-4111-8111-111111111111", Title: "T", Status: "Official",
					Date: "2007-04-16", Country: "GB",
					Media: []musicbrainz.Medium{{Position: 1, Format: "CD", TrackCount: 16}}},
				{ID: "22222222-2222-4222-8222-222222222222", Title: "T", Status: "Official",
					Date: "2016-09-02", Country: "XW", Disambiguation: "remaster",
					Media: []musicbrainz.Medium{{Position: 1, Format: "Digital Media", TrackCount: 16}}},
			},
		})
	})
	w := doRequest(t, env.router, "GET", "/api/v1/release-groups/"+groupID+"/releases", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var body struct {
		Total int                          `json:"total"`
		Items []musicbrainz.ReleaseSummary `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode = %v", err)
	}
	if body.Total != 2 || len(body.Items) != 2 {
		t.Fatalf("total/items = %d/%d, want 2/2", body.Total, len(body.Items))
	}
	if body.Items[0].Country != "GB" || body.Items[0].TrackCount != 16 {
		t.Errorf("first = %+v, want GB/16 tracks", body.Items[0])
	}
	if body.Items[1].Disambiguation != "remaster" {
		t.Errorf("second = %+v, want remaster disambiguation", body.Items[1])
	}

	w = doRequest(t, env.router, "GET", "/api/v1/release-groups/bad/releases", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}

	env2 := newTestEnv(t)
	env2.mbMux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	w = doRequest(t, env2.router, "GET", "/api/v1/release-groups/"+groupID+"/releases", nil)
	if w.Code != http.StatusBadGateway {
		t.Errorf("mb failure = %d, want 502", w.Code)
	}
}

func TestReplaceReleaseValidation(t *testing.T) {
	groupID := "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
	otherRelease := "11111111-1111-1111-1111-111111111111"
	env := newTestEnv(t)
	env.mbMux.HandleFunc("/release/"+otherRelease, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Release{
			ID: otherRelease, Title: "Other", Status: "Official",
			ReleaseGroup: musicbrainz.ReleaseGroup{ID: "22222222-2222-2222-2222-222222222222"},
		})
	})
	w := doRequest(t, env.router, "PUT", "/api/v1/release-groups/"+groupID+"/update",
		map[string]string{"new_release_id": otherRelease})
	if w.Code != http.StatusBadRequest {
		t.Errorf("cross-group = %d, want 400", w.Code)
	}

	badMB := "33333333-3333-3333-3333-333333333333"
	env.mbMux.HandleFunc("/release/"+badMB, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	w = doRequest(t, env.router, "PUT", "/api/v1/release-groups/"+groupID+"/update",
		map[string]string{"new_release_id": badMB})
	if w.Code != http.StatusBadGateway {
		t.Errorf("mb failure = %d, want 502", w.Code)
	}
}

func TestReplaceReleaseKeepsLinks(t *testing.T) {
	const (
		groupID    = "11111111-2222-4333-8444-555555555555"
		oldRelID   = "33333333-4444-4555-b666-777777777777"
		oldTrackID = "55555555-6666-4777-b888-999999999999"
		newRelID   = "44444444-5555-4666-b777-888888888888"
		newTrackID = "66666666-7777-4888-b999-aaaaaaaaaaaa"
		recShared  = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
	)
	root := t.TempDir()
	env := newTestEnv(t, root)
	ctx := context.Background()

	credit := []store.CreditEntry{{ArtistID: "d5b32d03-2aaf-4baf-ba5d-3721d095b833", Name: "Artist", CreditedName: "Artist"}}
	if err := env.st.CreateArtist(ctx, store.Artist{ID: "d5b32d03-2aaf-4baf-ba5d-3721d095b833", Name: "Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	if err := env.st.SaveDiscography(ctx, []store.FullReleaseParams{{
		ID: oldRelID, Title: "Release", Credit: credit,
		Group: store.ReleaseGroupParams{ID: groupID, Title: "Group", Type: "album", Credit: credit},
		Tracks: []store.TrackParams{{
			ID: oldTrackID, ReleaseID: oldRelID, Disc: 1, Position: 1,
			Number: "1", Title: "Track", Credit: credit, RecordingID: recShared,
		}},
	}}); err != nil {
		t.Fatalf("SaveDiscography = %v", err)
	}
	id, path := syncLinkWav(t, env.st, root, "song.wav")
	f, err := env.st.GetFile(ctx, id, false)
	if err != nil {
		t.Fatalf("GetFile = %v", err)
	}
	if err := env.st.Link(ctx, id, oldTrackID, path, f.SizeBytes, f.MtimeNs); err != nil {
		t.Fatalf("Link = %v", err)
	}

	env.mbMux.HandleFunc("/release/"+newRelID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Release{
			ID: newRelID, Title: "Release", Status: "Official",
			ReleaseGroup: musicbrainz.ReleaseGroup{ID: groupID, Title: "Group", PrimaryType: "Album"},
			Media: []musicbrainz.Medium{{Position: 1, Tracks: []musicbrainz.ReleaseTrack{{
				ID: newTrackID, Position: 1, Number: "1", Title: "Track",
				Recording: musicbrainz.RecordingRef{ID: recShared},
			}}}},
		})
	})
	w := doRequest(t, env.router, "PUT", "/api/v1/release-groups/"+groupID+"/update",
		map[string]string{"new_release_id": newRelID})
	if w.Code != http.StatusOK {
		t.Fatalf("switch = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	got, err := env.st.GetFile(ctx, id, false)
	if err != nil {
		t.Fatalf("GetFile after = %v", err)
	}
	if got.TrackID == nil || *got.TrackID != newTrackID {
		t.Errorf("after switch track = %v, want %q", got.TrackID, newTrackID)
	}
	if _, err := env.st.GetRelease(ctx, oldRelID, false); err == nil {
		t.Error("old release still present, want it replaced")
	}
}

func TestPostReleaseGroup(t *testing.T) {
	const (
		artistID = "d5b32d03-2aaf-4baf-ba5d-3721d095b833"
		groupID  = "11111111-2222-4333-8444-555555555555"
		relID    = "33333333-4444-4555-b666-777777777777"
		trackID  = "55555555-6666-4777-b888-999999999999"
		recID    = "77777777-8888-4999-baaa-bbbbbbbbbbbb"
	)
	env := newTestEnv(t)
	if err := env.st.CreateArtist(context.Background(), store.Artist{ID: artistID, Name: "Artist"}); err != nil {
		t.Fatalf("CreateArtist = %v", err)
	}
	credit := []musicbrainz.ArtistCredit{{Name: "Artist", Artist: musicbrainz.Artist{ID: artistID, Name: "Artist"}}}
	env.mbMux.HandleFunc("/release-group/"+groupID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.ReleaseGroup{
			ID: groupID, Title: "Group", PrimaryType: "Album", ArtistCredit: credit,
		})
	})
	env.mbMux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"release-count": 1,
			"releases": []musicbrainz.Release{
				{ID: relID, Title: "Group", Status: "Bootleg", Date: "2020",
					Media: []musicbrainz.Medium{{Position: 1, Format: "CD", TrackCount: 1}}},
			},
		})
	})
	env.mbMux.HandleFunc("/release/"+relID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.Release{
			ID: relID, Title: "Group", Status: "Bootleg", Date: "2020",
			ArtistCredit: credit,
			ReleaseGroup: musicbrainz.ReleaseGroup{ID: groupID, Title: "Group", PrimaryType: "Album", ArtistCredit: credit},
			Media: []musicbrainz.Medium{{Position: 1, Format: "CD", Tracks: []musicbrainz.ReleaseTrack{{
				ID: trackID, Position: 1, Number: "1", Title: "Track",
				Recording: musicbrainz.RecordingRef{ID: recID},
			}}}},
		})
	})

	w := doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": "bad"})
	if w.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", w.Code)
	}

	// Non-official status is accepted.
	w = doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": groupID})
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d, want 201 (%s)", w.Code, w.Body.String())
	}
	if _, err := env.st.GetRelease(context.Background(), relID, false); err != nil {
		t.Fatalf("release not saved: %v", err)
	}

	// Same group again returns the stored row without calling MusicBrainz again.
	w = doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": groupID})
	if w.Code != http.StatusOK {
		t.Errorf("dup = %d, want 200", w.Code)
	}

	// Permanently deleted groups stay gone with 403.
	w = doRequest(t, env.router, "DELETE", "/api/v1/release-groups/"+groupID+"?permanent=true", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("permanent delete = %d", w.Code)
	}
	w = doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": groupID})
	if w.Code != http.StatusForbidden {
		t.Errorf("tombstoned = %d, want 403", w.Code)
	}
}

func TestPostReleaseGroupRequiresLibraryArtist(t *testing.T) {
	const (
		outsiderArtist = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
		outsiderGroup  = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
	)
	env := newTestEnv(t)
	credit := []musicbrainz.ArtistCredit{{Name: "Outsider", Artist: musicbrainz.Artist{ID: outsiderArtist, Name: "Outsider"}}}
	env.mbMux.HandleFunc("/release-group/"+outsiderGroup, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(musicbrainz.ReleaseGroup{
			ID: outsiderGroup, Title: "Outsider Group", PrimaryType: "Single", ArtistCredit: credit,
		})
	})
	w := doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": outsiderGroup})
	if w.Code != http.StatusBadRequest {
		t.Errorf("outsider artist = %d, want 400", w.Code)
	}
}

func TestPostReleaseGroupNotFound(t *testing.T) {
	const missingGroup = "cccccccc-dddd-4eee-8fff-000000000000"
	env := newTestEnv(t)
	// MusicBrainz 404 on the group lookup surfaces as 404.
	env.mbMux.HandleFunc("/release-group/"+missingGroup, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	w := doRequest(t, env.router, "POST", "/api/v1/release-groups", map[string]string{"id": missingGroup})
	if w.Code != http.StatusNotFound {
		t.Errorf("missing group = %d, want 404", w.Code)
	}
}
