package config

import (
	"testing"
	"time"
)

func TestAutolinkWorkersDefaultsAndValidation(t *testing.T) {
	// Zero defaults to DefaultAutolinkWorkers.
	conf := Config{Port: 8687, Roots: []string{}}
	if err := validateConfig(&conf); err != nil {
		t.Fatalf("validateConfig zero workers = %v, want default", err)
	}
	if conf.AutolinkWorkers != DefaultAutolinkWorkers {
		t.Errorf("AutolinkWorkers = %d, want %d (default)", conf.AutolinkWorkers, DefaultAutolinkWorkers)
	}

	for _, n := range []int{-1, 0 - 5, 9, 100} {
		if n == 0 {
			continue
		}
		conf = Config{Port: 8687, Roots: []string{}, AutolinkWorkers: n}
		if err := validateConfig(&conf); err == nil {
			t.Errorf("workers=%d = nil, want error", n)
		}
	}

	// Boundaries are kept.
	for _, n := range []int{1, MaxAutolinkWorkers} {
		conf = Config{Port: 8687, Roots: []string{}, AutolinkWorkers: n}
		if err := validateConfig(&conf); err != nil {
			t.Fatalf("validateConfig %d = %v, want nil", n, err)
		}
		if conf.AutolinkWorkers != n {
			t.Errorf("AutolinkWorkers = %d, want %d", conf.AutolinkWorkers, n)
		}
	}
}

func TestAutolinkWorkersEnvOverride(t *testing.T) {
	t.Setenv("CODA_AUTOLINK_WORKERS", "4")
	conf := Config{Port: 8687}
	if err := applyEnvOverrides(&conf); err != nil {
		t.Fatalf("applyEnvOverrides = %v", err)
	}
	if conf.AutolinkWorkers != 4 {
		t.Errorf("AutolinkWorkers = %d, want 4 from env", conf.AutolinkWorkers)
	}

	t.Setenv("CODA_AUTOLINK_WORKERS", "bogus")
	conf = Config{Port: 8687}
	if err := applyEnvOverrides(&conf); err == nil {
		t.Error("bogus CODA_AUTOLINK_WORKERS = nil, want error")
	}

	// Out-of-range env surfaces at validation, not at override time.
	t.Setenv("CODA_AUTOLINK_WORKERS", "99")
	conf = Config{Port: 8687}
	if err := applyEnvOverrides(&conf); err != nil {
		t.Fatalf("applyEnvOverrides 99 = %v, want nil (validation rejects)", err)
	}
	if err := validateConfig(&conf); err == nil {
		t.Error("workers=99 validate = nil, want error")
	}

	// Empty env keeps file value, missing file value defaults.
	t.Setenv("CODA_AUTOLINK_WORKERS", "")
	conf = Config{Port: 8687, AutolinkWorkers: 3}
	if err := applyEnvOverrides(&conf); err != nil {
		t.Fatalf("applyEnvOverrides empty = %v", err)
	}
	if conf.AutolinkWorkers != 3 {
		t.Errorf("AutolinkWorkers = %d, want file value 3", conf.AutolinkWorkers)
	}
	conf = Config{Port: 8687}
	if err := applyEnvOverrides(&conf); err != nil {
		t.Fatalf("applyEnvOverrides missing = %v", err)
	}
	if conf.AutolinkWorkers != DefaultAutolinkWorkers {
		t.Errorf("AutolinkWorkers = %d, want default %d", conf.AutolinkWorkers, DefaultAutolinkWorkers)
	}

	// ScanTimeout default still applies alongside the new field.
	conf = Config{Port: 8687}
	if err := applyEnvOverrides(&conf); err != nil {
		t.Fatalf("applyEnvOverrides = %v", err)
	}
	if conf.ScanTimeout != DefaultScanTimeout {
		t.Errorf("ScanTimeout = %s, want default %s", conf.ScanTimeout, DefaultScanTimeout)
	}
	var _ = time.Minute
}
