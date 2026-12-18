package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ppablomunoz/coda/internal/config"
)

type fakeSettingsApplier struct {
	roots      []string
	timeout    time.Duration
	workers    int
	scanCount  int
	appliedErr error
}

func (f *fakeSettingsApplier) RootPaths() []string {
	return append([]string(nil), f.roots...)
}

func (f *fakeSettingsApplier) SetRoots(_ context.Context, roots []string) error {
	if f.appliedErr != nil {
		return f.appliedErr
	}
	f.roots = append([]string(nil), roots...)
	return nil
}

func (f *fakeSettingsApplier) SetScanTimeout(d time.Duration) { f.timeout = d }

func (f *fakeSettingsApplier) SetAutolinkWorkers(n int) { f.workers = n }

func (f *fakeSettingsApplier) EnqueueScan(bool) { f.scanCount++ }

func newSettingsEnv(t *testing.T, fake *fakeSettingsApplier, roots ...string) (*testEnv, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	rootList := ""
	if len(roots) > 0 {
		rootList = "roots:\n  - " + roots[0] + "\n"
	} else {
		rootList = "roots: []\n"
	}
	body := "host: \"\"\nport: 8687\n" + rootList + "scan_timeout: 10m\nautolink_workers: 2\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	fake.roots = append([]string(nil), roots...)
	env := newTestEnvWithArtAndOptions(t, nil, Options{
		ListenPort:      8687,
		ConfigPath:      path,
		SettingsApplier: fake,
	}, roots...)
	return env, path
}

func decodeSettings(t *testing.T, w *httptest.ResponseRecorder) settingsSnapshot {
	t.Helper()
	var snap settingsSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode settings = %v (body %q)", err, w.Body.String())
	}
	return snap
}

func evalRoot(t *testing.T, root string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSettingsGetAndPutAppliesLive(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	fake := &fakeSettingsApplier{}
	env, path := newSettingsEnv(t, fake, root)

	w := doRequest(t, env.router, "GET", "/api/v1/settings", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings = %d, want 200 (body %q)", w.Code, w.Body.String())
	}
	snap := decodeSettings(t, w)
	if snap.Path != path {
		t.Errorf("path = %q, want %q", snap.Path, path)
	}
	if snap.File.Port != 8687 || snap.File.ScanTimeout != "10m0s" {
		t.Errorf("file = %+v, want port 8687 / 10m0s", snap.File)
	}
	if len(snap.Effective.Roots) != 1 || snap.Effective.Roots[0] != evalRoot(t, root) {
		t.Errorf("effective roots = %v, want [%q]", snap.Effective.Roots, evalRoot(t, root))
	}
	if len(snap.RestartRequired) != 0 {
		t.Errorf("restart_required = %v, want []", snap.RestartRequired)
	}

	// Host allowlist must reject coda.lan before the PUT...
	req := httptest.NewRequest("GET", "/api/v1/settings", nil)
	req.Host = "coda.lan"
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("host coda.lan before PUT = %d, want 421", rec.Code)
	}

	w = doRequest(t, env.router, "PUT", "/api/v1/settings", map[string]any{
		"host":             "",
		"port":             9999,
		"roots":            []string{other},
		"allowed_hosts":    []string{"coda.lan"},
		"scan_timeout":     "15m",
		"autolink_workers": 4,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d, want 200 (body %q)", w.Code, w.Body.String())
	}
	snap = decodeSettings(t, w)
	if len(snap.RestartRequired) != 1 || snap.RestartRequired[0] != "port" {
		t.Errorf("restart_required = %v, want [port]", snap.RestartRequired)
	}
	if snap.File.Port != 9999 || snap.File.ScanTimeout != "15m0s" {
		t.Errorf("file after PUT = %+v, want port 9999 / 15m0s", snap.File)
	}
	if len(fake.roots) != 1 || fake.roots[0] != evalRoot(t, other) {
		t.Errorf("applied roots = %v, want [%q]", fake.roots, evalRoot(t, other))
	}
	if fake.timeout != 15*time.Minute || fake.workers != 4 {
		t.Errorf("applied timeout/workers = %s/%d, want 15m/4", fake.timeout, fake.workers)
	}
	if fake.scanCount != 1 {
		t.Errorf("scan enqueues = %d, want 1 after roots change", fake.scanCount)
	}

	// ...and accept it after the PUT swaps the allowlist live.
	req = httptest.NewRequest("GET", "/api/v1/settings", nil)
	req.Host = "coda.lan"
	rec = httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("host coda.lan after PUT = %d, want 200", rec.Code)
	}

	// The file on disk carries the new values (restart would pick them up).
	fileCfg, _, err := config.LoadFileConfig(nil, path)
	if err != nil {
		t.Fatalf("LoadFileConfig = %v", err)
	}
	if fileCfg.Port != 9999 || fileCfg.AutolinkWorkers != 4 {
		t.Errorf("file cfg = %+v, want port 9999 / workers 4", fileCfg)
	}

	// Re-PUT with unchanged roots must not enqueue another scan.
	w = doRequest(t, env.router, "PUT", "/api/v1/settings", map[string]any{
		"host":             "",
		"port":             9999,
		"roots":            []string{other},
		"allowed_hosts":    []string{"coda.lan"},
		"scan_timeout":     "15m",
		"autolink_workers": 4,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("second PUT = %d (body %q)", w.Code, w.Body.String())
	}
	if fake.scanCount != 1 {
		t.Errorf("scan enqueues after no-change PUT = %d, want still 1", fake.scanCount)
	}
}

func TestSettingsPutValidationErrors(t *testing.T) {
	root := t.TempDir()
	fake := &fakeSettingsApplier{}
	env, path := newSettingsEnv(t, fake, root)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		body map[string]any
		want string
	}{
		{
			name: "relative root",
			body: map[string]any{
				"host": "", "port": 8687, "roots": []string{"relative/path"},
				"allowed_hosts": []string{}, "scan_timeout": "10m", "autolink_workers": 2,
			},
			want: "absolute path",
		},
		{
			name: "bad scan timeout",
			body: map[string]any{
				"host": "", "port": 8687, "roots": []string{root},
				"allowed_hosts": []string{}, "scan_timeout": "bogus", "autolink_workers": 2,
			},
			want: "scan_timeout",
		},
		{
			name: "port out of range",
			body: map[string]any{
				"host": "", "port": 70000, "roots": []string{root},
				"allowed_hosts": []string{}, "scan_timeout": "10m", "autolink_workers": 2,
			},
			want: "port must be between",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doRequest(t, env.router, "PUT", "/api/v1/settings", tc.body)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("PUT = %d, want 400 (body %q)", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("error body %q missing %q", w.Body.String(), tc.want)
			}
		})
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("config file changed after rejected PUTs:\n%s", after)
	}
	if fake.scanCount != 0 {
		t.Errorf("scan enqueued on rejected PUT: %d", fake.scanCount)
	}
}

func TestSettingsEnvOverrideVisible(t *testing.T) {
	fileRoot := t.TempDir()
	envRoot := t.TempDir()
	t.Setenv("CODA_ROOTS", envRoot)
	fake := &fakeSettingsApplier{}
	env, _ := newSettingsEnv(t, fake, fileRoot)

	w := doRequest(t, env.router, "GET", "/api/v1/settings", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings = %d (body %q)", w.Code, w.Body.String())
	}
	snap := decodeSettings(t, w)
	if snap.EnvOverrides["roots"] != "CODA_ROOTS" {
		t.Errorf("env_overrides = %v, want roots=CODA_ROOTS", snap.EnvOverrides)
	}
	if len(snap.File.Roots) != 1 || snap.File.Roots[0] != evalRoot(t, fileRoot) {
		t.Errorf("file roots = %v, want [%q]", snap.File.Roots, evalRoot(t, fileRoot))
	}
	if len(snap.Effective.Roots) != 1 || snap.Effective.Roots[0] != evalRoot(t, envRoot) {
		t.Errorf("effective roots = %v, want [%q]", snap.Effective.Roots, evalRoot(t, envRoot))
	}
}

func TestSettingsRoutesAbsentWithoutDeps(t *testing.T) {
	env := newTestEnv(t)
	w := doRequest(t, env.router, "GET", "/api/v1/settings", nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("GET settings without deps = %d, want 404", w.Code)
	}
}
