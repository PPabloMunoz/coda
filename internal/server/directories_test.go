package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func browseEnv(t *testing.T) (*testEnv, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	fake := &fakeSettingsApplier{}
	env, _ := newSettingsEnv(t, fake)
	return env, home
}

func decodeBrowse(t *testing.T, w *httptest.ResponseRecorder) browseResponse {
	t.Helper()
	var resp browseResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode browse = %v (body %q)", err, w.Body.String())
	}
	return resp
}

func TestBrowseFoldersListsDirsOnly(t *testing.T) {
	env, home := browseEnv(t)
	for _, dir := range []string{"Beta", "alpha", ".hidden", "Music"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "song.mp3"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "alpha"), filepath.Join(home, "linked")); err != nil {
		t.Fatal(err)
	}

	w := doRequest(t, env.router, "GET", "/api/v1/fs/browse", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("browse = %d, want 200 (body %q)", w.Code, w.Body.String())
	}
	resp := decodeBrowse(t, w)
	wantHome := evalRoot(t, home)
	if resp.Path != wantHome {
		t.Errorf("path = %q, want home %q", resp.Path, wantHome)
	}
	if resp.Parent != filepath.Dir(wantHome) {
		t.Errorf("parent = %q, want %q", resp.Parent, filepath.Dir(wantHome))
	}
	names := []string{}
	for _, e := range resp.Entries {
		names = append(names, e.Name)
		if e.Path != filepath.Join(wantHome, e.Name) {
			t.Errorf("entry path = %q, want under %q", e.Path, wantHome)
		}
	}
	want := []string{"alpha", "Beta", "Music"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("entries = %v, want %v (dirs only, hidden+symlinks skipped, sorted)", names, want)
	}
	if resp.Truncated {
		t.Error("truncated = true, want false")
	}

	foundHome, foundMusic := false, false
	for _, b := range resp.Bookmarks {
		if b.Path == wantHome {
			foundHome = true
		}
		if b.Label == "Music" && b.Path == filepath.Join(wantHome, "Music") {
			foundMusic = true
		}
	}
	if !foundHome || !foundMusic {
		t.Errorf("bookmarks = %+v, want Home and Music present", resp.Bookmarks)
	}
}

func TestBrowseFoldersPathParamAndErrors(t *testing.T) {
	env, home := browseEnv(t)
	sub := filepath.Join(home, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(home, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := doRequest(t, env.router, "GET", "/api/v1/fs/browse?path="+sub, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("browse sub = %d (body %q)", w.Code, w.Body.String())
	}
	resp := decodeBrowse(t, w)
	if resp.Parent != evalRoot(t, home) {
		t.Errorf("sub parent = %q, want %q", resp.Parent, evalRoot(t, home))
	}

	cases := []struct{ path, want string }{
		{"relative/path", "absolute path"},
		{file, "not a folder"},
		{filepath.Join(home, "missing"), "not a folder"},
	}
	for _, tc := range cases {
		w := doRequest(t, env.router, "GET", "/api/v1/fs/browse?path="+tc.path, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("browse %q = %d, want 400 (body %q)", tc.path, w.Code, w.Body.String())
			continue
		}
		if !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("browse %q error %q missing %q", tc.path, w.Body.String(), tc.want)
		}
	}
}

func TestBrowseFoldersTruncates(t *testing.T) {
	env, home := browseEnv(t)
	for i := 0; i < maxBrowseEntries+5; i++ {
		if err := os.Mkdir(filepath.Join(home, fmt.Sprintf("dir%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w := doRequest(t, env.router, "GET", "/api/v1/fs/browse", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("browse = %d (body %q)", w.Code, w.Body.String())
	}
	resp := decodeBrowse(t, w)
	if len(resp.Entries) != maxBrowseEntries || !resp.Truncated {
		t.Errorf("entries = %d truncated=%v, want %d/true", len(resp.Entries), resp.Truncated, maxBrowseEntries)
	}
}

func TestBrowseRouteAbsentWithoutDeps(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/fs/browse", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("browse without settings deps = %d, want 404", w.Code)
	}
}
