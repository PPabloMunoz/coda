package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfigFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestWriteConfigFilePreservesComments(t *testing.T) {
	root := t.TempDir()
	path := writeConfigFile(t, fmt.Sprintf(`# yaml-language-server: $schema=https://example.com/schema.json
# Coda configuration.

# host docs: empty means all interfaces.
host: ""
# port docs.
port: 8687
# roots docs.
roots:
  - %s
scan_timeout: 10m
autolink_workers: 2
`, root))

	err := WriteConfigFile(path, Config{
		Host:            "127.0.0.1",
		Port:            9999,
		Roots:           []string{root},
		AllowedHosts:    []string{"coda.lan"},
		ScanTimeout:     15 * time.Minute,
		AutolinkWorkers: 4,
	})
	if err != nil {
		t.Fatalf("WriteConfigFile = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# yaml-language-server: $schema=https://example.com/schema.json",
		"# Coda configuration.",
		"# host docs: empty means all interfaces.",
		"# port docs.",
		"# roots docs.",
		`host: 127.0.0.1`,
		"port: 9999",
		"scan_timeout: 15m",
		"autolink_workers: 4",
		"coda.lan",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("written config missing %q\n---\n%s", want, data)
		}
	}

	conf, _, err := LoadFileConfig(nil, path)
	if err != nil {
		t.Fatalf("LoadFileConfig after write = %v", err)
	}
	if conf.Port != 9999 || conf.Host != "127.0.0.1" || conf.ScanTimeout != 15*time.Minute || conf.AutolinkWorkers != 4 {
		t.Errorf("reloaded config = %+v, want written values", conf)
	}

	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 0600 preserved", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

func TestWriteConfigFileAppendsMissingKeysAndEmptyRoots(t *testing.T) {
	path := writeConfigFile(t, "port: 8687\nroots: []\n")

	if err := WriteConfigFile(path, Config{
		Port:            8687,
		Roots:           []string{},
		AllowedHosts:    []string{"nas.local"},
		ScanTimeout:     DefaultScanTimeout,
		AutolinkWorkers: DefaultAutolinkWorkers,
	}); err != nil {
		t.Fatalf("WriteConfigFile = %v", err)
	}

	conf, _, err := LoadFileConfig(nil, path)
	if err != nil {
		t.Fatalf("LoadFileConfig = %v", err)
	}
	if len(conf.Roots) != 0 {
		t.Errorf("roots = %v, want empty", conf.Roots)
	}
	if len(conf.AllowedHosts) != 1 || conf.AllowedHosts[0] != "nas.local" {
		t.Errorf("allowed_hosts = %v, want [nas.local]", conf.AllowedHosts)
	}
	if conf.ScanTimeout != DefaultScanTimeout || conf.AutolinkWorkers != DefaultAutolinkWorkers {
		t.Errorf("defaults not materialized: %+v", conf)
	}
}

func TestWriteConfigFileRejectsInvalidWithoutWriting(t *testing.T) {
	path := writeConfigFile(t, "port: 8687\nroots: []\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	err = WriteConfigFile(path, Config{Port: 9999, Roots: []string{"relative/path"}, ScanTimeout: time.Minute, AutolinkWorkers: 2})
	if err == nil {
		t.Fatal("WriteConfigFile(relative root) = nil, want error")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("file changed on rejected write:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("CODA_HOST", "")
	t.Setenv("CODA_PORT", "9999")
	t.Setenv("CODA_ROOTS", "")
	t.Setenv("CODA_SCAN_TIMEOUT", "15m")

	got := EnvOverrides()
	if got["port"] != "CODA_PORT" || got["scan_timeout"] != "CODA_SCAN_TIMEOUT" {
		t.Errorf("EnvOverrides = %v, want port + scan_timeout only", got)
	}
	if _, ok := got["host"]; ok {
		t.Errorf("empty CODA_HOST must not override: %v", got)
	}
	if _, ok := got["roots"]; ok {
		t.Errorf("empty CODA_ROOTS must not override: %v", got)
	}
}

func TestEffectiveConfigAppliesEnv(t *testing.T) {
	fileRoot := t.TempDir()
	envRoot := t.TempDir()
	t.Setenv("CODA_ROOTS", envRoot)

	file := &Config{Port: 8687, Roots: []string{fileRoot}}
	eff, err := EffectiveConfig(file)
	if err != nil {
		t.Fatalf("EffectiveConfig = %v", err)
	}
	wantFile, _ := filepath.EvalSymlinks(fileRoot)
	wantEnv, _ := filepath.EvalSymlinks(envRoot)
	if len(eff.Roots) != 1 || eff.Roots[0] != wantEnv {
		t.Errorf("effective roots = %v, want [%q]", eff.Roots, wantEnv)
	}
	if len(file.Roots) != 1 || file.Roots[0] != fileRoot {
		t.Errorf("file config mutated: %v", file.Roots)
	}
	_ = wantFile
	if eff.ScanTimeout != DefaultScanTimeout {
		t.Errorf("effective scan_timeout = %s, want default", eff.ScanTimeout)
	}
}
