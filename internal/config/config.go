// Package config loads server port and library roots from config.yaml, with CODA_CONFIG/CODA_DB_PATH overrides and per-OS defaults.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/ppablomunoz/coda/internal/utils"
)

type Config struct {
	// Host is the interface to listen on. Empty means all interfaces
	// (previous behavior); "127.0.0.1" restricts to loopback.
	Host  string   `yaml:"host"`
	Port  int      `yaml:"port"`
	Roots []string `yaml:"roots"`
	// AllowedHosts lists extra bare hostnames/IPs accepted by the HTTP
	// Host allowlist. Localhost and any IP literal are always allowed,
	// as is the concrete Host above; anything else must be listed here
	// (reverse proxies, mDNS names, Docker hostnames).
	AllowedHosts []string `yaml:"allowed_hosts"`
	// ScanTimeout bounds the whole library scan (walk + sync + auto-link
	// + prune). Zero means the default (10m); it is defaulted on load.
	ScanTimeout time.Duration `yaml:"scan_timeout"`
	// AutolinkWorkers bounds parallel file rewrites in the scan auto-link
	// pass, the tag refresh (relink) tasks, and the cover embed/clear
	// tasks. Zero means the default (2); it is defaulted on load and
	// clamped to 1-8. Higher values overlap slow-filesystem copies at the
	// cost of page cache and NAS load; the SQLite connection still
	// serializes the short DB queries.
	AutolinkWorkers int `yaml:"autolink_workers"`
}

const (
	ConfigName = "config.yaml"
)

// DefaultScanTimeout is the scan bound when scan_timeout is omitted.
const DefaultScanTimeout = 10 * time.Minute

// DefaultAutolinkWorkers is the file-rewrite parallelism when
// autolink_workers is omitted. Two workers overlap slow-filesystem copies
// while keeping transient WASM and page-cache pressure bounded.
const DefaultAutolinkWorkers = 2

// MaxAutolinkWorkers caps autolink_workers: beyond this the NAS and the
// single SQLite connection serialize anyway, so more workers only add
// memory pressure.
const MaxAutolinkWorkers = 8

var DefaultConfig = Config{Host: "", Port: 8687, Roots: []string{}, ScanTimeout: DefaultScanTimeout, AutolinkWorkers: DefaultAutolinkWorkers}

// defaultConfigTemplate is the config.yaml written on first run. It
// decodes (strictly) to DefaultConfig — a test keeps the two in sync —
// and carries per-key guidance plus a yaml-language-server schema
// directive so editors validate and complete the file. The schema
// itself is editor aid only; Go validation stays authoritative.
const defaultConfigTemplate = `# yaml-language-server: $schema=https://raw.githubusercontent.com/PPabloMunoz/coda/main/config.schema.json
# Coda configuration. CODA_* environment variables override this file
# (see coda --help); validate with: coda --check-config

# host: empty = all interfaces. Set to 127.0.0.1 to listen on loopback
# only — recommended when Coda is not behind a reverse proxy. Bare
# hostname or IP; the port belongs in port/CODA_PORT.
host: ""
# port: 1-65535.
port: 8687

# roots: absolute paths to existing music directories, one per line.
# Point at real directories: symlinked roots are resolved, but files
# behind symlinks inside a root are skipped.
roots: []

# allowed_hosts: extra Host names accepted besides localhost, IP
# literals, and the host above (reverse proxies, mDNS names, Docker
# hostnames). Ports are ignored when matching.
#allowed_hosts:
#  - coda.example.com

# scan_timeout: bounds the whole library scan (walk + sync + auto-link
# + prune) as a Go duration. Increase for large or slow (network)
# libraries.
scan_timeout: 10m

# autolink_workers: how many files the auto-link pass, tag refresh and
# cover embed/clear tasks rewrite in parallel (1-8; 1 is fully serial).
# Higher values overlap slow-filesystem copies at the cost of page
# cache and NAS load.
autolink_workers: 2
`

// ListenAddr returns the TCP address for http.Server.Addr. An empty Host
// keeps the previous all-interfaces behavior (":port").
func (c Config) ListenAddr() string {
	return net.JoinHostPort(strings.TrimSpace(c.Host), strconv.Itoa(c.Port))
}

// GetConfigPath returns the config file path for an explicit override
// (the --config flag), falling back to CODA_CONFIG and the per-OS default.
func GetConfigPath(explicitPath string) (string, error) {
	return getConfigPath(explicitPath)
}

// ValidateConfig normalizes conf in place (defaults, trimmed host, cleaned
// and symlink-resolved roots, canonical allowed hosts) and rejects invalid
// values. It is the single validation entry point shared by startup and
// the settings endpoint, so live edits cannot smuggle values startup would
// refuse.
func ValidateConfig(conf *Config) error {
	return validateConfig(conf)
}

// ApplyEnvOverrides lets CODA_* variables replace fields on conf in place.
func ApplyEnvOverrides(conf *Config) error {
	return applyEnvOverrides(conf)
}

// Clone returns a deep copy of the config (slice fields are copied).
func (c Config) Clone() Config {
	out := c
	out.Roots = append([]string(nil), c.Roots...)
	out.AllowedHosts = append([]string(nil), c.AllowedHosts...)
	return out
}

// EffectiveConfig returns a validated copy of fileCfg with CODA_* env
// overrides applied. The input is not mutated.
func EffectiveConfig(fileCfg *Config) (*Config, error) {
	if fileCfg == nil {
		return nil, fmt.Errorf("config: cannot compute effective config from nil")
	}
	conf := fileCfg.Clone()
	if err := applyEnvOverrides(&conf); err != nil {
		return nil, err
	}
	if err := validateConfig(&conf); err != nil {
		return nil, fmt.Errorf("config: config file invalid: %w", err)
	}
	return &conf, nil
}

// EnvOverrides reports which config keys are currently overridden by a
// CODA_* environment variable, mapping the yaml key to the variable name.
// The matching rules mirror applyEnvOverrides exactly (empty/blank values
// never override), so the settings UI can warn honestly.
func EnvOverrides() map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(os.Getenv("CODA_HOST")) != "" {
		out["host"] = "CODA_HOST"
	}
	if strings.TrimSpace(os.Getenv("CODA_PORT")) != "" {
		out["port"] = "CODA_PORT"
	}
	if strings.TrimSpace(os.Getenv("CODA_ROOTS")) != "" {
		out["roots"] = "CODA_ROOTS"
	}
	if raw, ok := os.LookupEnv("CODA_ALLOWED_HOSTS"); ok && strings.TrimSpace(raw) != "" {
		out["allowed_hosts"] = "CODA_ALLOWED_HOSTS"
	}
	if strings.TrimSpace(os.Getenv("CODA_SCAN_TIMEOUT")) != "" {
		out["scan_timeout"] = "CODA_SCAN_TIMEOUT"
	}
	if strings.TrimSpace(os.Getenv("CODA_AUTOLINK_WORKERS")) != "" {
		out["autolink_workers"] = "CODA_AUTOLINK_WORKERS"
	}
	return out
}

// LoadFileConfig loads config.yaml alone (creating it with defaults on
// first run), strictly decodes it, and validates/normalizes the result
// without applying CODA_* env overrides. It returns the resolved path
// alongside the config so callers (the settings endpoint) can read and
// rewrite the same file.
func LoadFileConfig(log utils.Logger, explicitPath string) (*Config, string, error) {
	log = utils.OrNoop(log)
	var conf Config

	path, err := getConfigPath(explicitPath)
	if err != nil {
		return nil, "", fmt.Errorf("config: cannot get config path: %w", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if _, err := os.Stat(path); err != nil &&
			errors.Is(err, os.ErrNotExist) {

			// Does not exist -> Create config file
			log.Info("config file not found, creating default")
			log.Debugf("config path: %s", path)

			dir := filepath.Dir(path)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, path, fmt.Errorf("config: create dir %q: %w", path, err)
			}

			f, err := os.Create(path)
			if err != nil {
				return nil, path, fmt.Errorf("config: create config file %q: %w", path, err)
			}
			defer func() { _ = f.Close() }()

			data = []byte(defaultConfigTemplate)

			if _, err := f.Write(data); err != nil {
				return nil, path, fmt.Errorf("config: write default config: %w", err)
			}

		} else {
			// Config file exists but cannot read it
			return nil, path, fmt.Errorf("config: read config file: %w", err)
		}
	}

	// Strict decoding: an unknown key (a typo like `prt:`) is an error
	// naming the field instead of being silently ignored.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&conf); err != nil && !errors.Is(err, io.EOF) {
		return nil, path, fmt.Errorf("config: parse config file: %w", err)
	}

	if err := validateConfig(&conf); err != nil {
		return nil, path, fmt.Errorf("config: config file invalid: %w", err)
	}

	return &conf, path, nil
}

// GetConfig loads config.yaml (creating it with defaults on first run),
// applies CODA_* env overrides, validates host, roots and port, and
// returns the effective config. A non-empty explicitPath (the --config
// flag) wins over CODA_CONFIG and the per-OS default location.
func GetConfig(log utils.Logger, explicitPath string) (*Config, error) {
	log = utils.OrNoop(log)
	conf, _, err := LoadFileConfig(log, explicitPath)
	if err != nil {
		return nil, err
	}
	if err := applyEnvOverrides(conf); err != nil {
		return nil, err
	}
	if err := validateConfig(conf); err != nil {
		return nil, fmt.Errorf("config: config file invalid: %w", err)
	}
	return conf, nil
}

// applyEnvOverrides lets CODA_HOST, CODA_PORT, CODA_ROOTS,
// CODA_ALLOWED_HOSTS, CODA_SCAN_TIMEOUT and CODA_AUTOLINK_WORKERS override
// the file.
// CODA_ROOTS uses the OS path list (filepath.SplitList): colon-separated
// on macOS/Linux, semicolon-separated on Windows. Empty entries are dropped.
// CODA_ALLOWED_HOSTS is comma-separated and replaces the file's
// allowed_hosts. An empty CODA_HOST leaves the file's host untouched.
// CODA_SCAN_TIMEOUT is a Go duration (e.g. "15m"); empty leaves the file's
// scan_timeout untouched. CODA_AUTOLINK_WORKERS is an integer 1-8; empty
// leaves the file's autolink_workers untouched. Zero values left behind
// here (neither file nor env set them) are defaulted by applyDefaults in
// validateConfig.
func applyEnvOverrides(conf *Config) error {
	if h := strings.TrimSpace(os.Getenv("CODA_HOST")); h != "" {
		conf.Host = h
	}
	if p := strings.TrimSpace(os.Getenv("CODA_PORT")); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil {
			return fmt.Errorf("config: invalid CODA_PORT %q: %w", p, err)
		}
		conf.Port = port
	}
	if r := strings.TrimSpace(os.Getenv("CODA_ROOTS")); r != "" {
		var roots []string
		for _, part := range filepath.SplitList(r) {
			if part = strings.TrimSpace(part); part != "" {
				roots = append(roots, part)
			}
		}
		conf.Roots = roots
	}
	if raw, ok := os.LookupEnv("CODA_ALLOWED_HOSTS"); ok && strings.TrimSpace(raw) != "" {
		var hosts []string
		for part := range strings.SplitSeq(raw, ",") {
			if part = strings.TrimSpace(part); part != "" {
				hosts = append(hosts, part)
			}
		}
		conf.AllowedHosts = hosts
	}
	if raw := strings.TrimSpace(os.Getenv("CODA_SCAN_TIMEOUT")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("config: invalid CODA_SCAN_TIMEOUT %q: %w", raw, err)
		}
		conf.ScanTimeout = d
	}
	if raw := strings.TrimSpace(os.Getenv("CODA_AUTOLINK_WORKERS")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("config: invalid CODA_AUTOLINK_WORKERS %q: %w", raw, err)
		}
		conf.AutolinkWorkers = n
	}
	return nil
}

// applyDefaults fills zero-valued fields with their defaults. Zero means
// "omitted" (neither the file nor the env set the field) for scan_timeout
// and autolink_workers, so old configs without those keys keep working.
// It is the single place defaults are applied; validateConfig calls it
// before checking ranges.
func applyDefaults(conf *Config) {
	if conf.ScanTimeout == 0 {
		conf.ScanTimeout = DefaultScanTimeout
	}
	if conf.AutolinkWorkers == 0 {
		conf.AutolinkWorkers = DefaultAutolinkWorkers
	}
}

// normalizeHost trims whitespace, unwraps bracketed IPv6 ("[::1]" -> "::1"),
// and rejects values that are not a bare hostname or IP. Empty stays empty
// (listen on all interfaces). A "host:port" value is rejected — the port
// belongs in `port` / CODA_PORT.
func normalizeHost(conf *Config) error {
	h := strings.TrimSpace(conf.Host)
	if h == "" {
		conf.Host = ""
		return nil
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = strings.TrimSpace(h[1 : len(h)-1])
		if h == "" {
			return fmt.Errorf("host must not be empty")
		}
	}
	if strings.ContainsAny(h, " \t\r\n/") {
		return fmt.Errorf("host %q is invalid: must be a bare hostname or IP", conf.Host)
	}
	if strings.Contains(h, ":") && net.ParseIP(h) == nil {
		return fmt.Errorf("host %q is invalid: must be a bare hostname or IP, not host:port", conf.Host)
	}
	conf.Host = h
	return nil
}

// validateConfig applies defaults (see applyDefaults), cleans root paths,
// resolves symlinks, and rejects empty, relative, duplicate, or nested
// roots plus invalid hosts/ports, non-directories, non-positive scan
// timeouts, and out-of-range autolink workers.
func validateConfig(conf *Config) error {
	applyDefaults(conf)
	if conf.Port < 1 || conf.Port > 65535 {
		return fmt.Errorf("port must be between 1-65535")
	}
	if conf.ScanTimeout <= 0 {
		return fmt.Errorf("scan_timeout must be positive")
	}
	if conf.AutolinkWorkers < 1 || conf.AutolinkWorkers > MaxAutolinkWorkers {
		return fmt.Errorf("autolink_workers must be between 1-%d", MaxAutolinkWorkers)
	}

	if err := normalizeHost(conf); err != nil {
		return err
	}

	if err := normalizeAllowedHosts(conf); err != nil {
		return err
	}

	for i, r := range conf.Roots {
		r = strings.TrimSpace(r)
		if r == "" {
			return fmt.Errorf("root #%d is invalid: cannot be empty", i)
		}

		if !filepath.IsAbs(r) {
			return fmt.Errorf("root #%d is invalid: needs to be an absolute path", i)
		}

		r = filepath.Clean(r)

		var err error
		r, err = filepath.EvalSymlinks(r)
		if err != nil {
			return fmt.Errorf("root #%d is invalid: %w", i, err)
		}

		conf.Roots[i] = r
	}

	// Reject nesting
	pathCount := len(conf.Roots)

	for i := range pathCount {
		for j := i + 1; j < pathCount; j++ {
			a := conf.Roots[i]
			b := conf.Roots[j]

			if a == b {
				return fmt.Errorf(
					"root #%d %q duplicates root #%d",
					j,
					conf.Roots[j],
					i,
				)
			}

			if strings.HasPrefix(b, a+string(os.PathSeparator)) {
				return fmt.Errorf(
					"root #%d %q is inside root #%d %q",
					j,
					conf.Roots[j],
					i,
					conf.Roots[i],
				)
			}

			if strings.HasPrefix(a, b+string(os.PathSeparator)) {
				return fmt.Errorf(
					"root #%d %q is inside root #%d %q",
					i,
					conf.Roots[i],
					j,
					conf.Roots[j],
				)
			}
		}

		// Check if dir
		f, err := os.Stat(conf.Roots[i])
		if err != nil {
			return fmt.Errorf("cannot get stat of root #%d %q: %w", i, conf.Roots[i], err)
		}

		if !f.IsDir() {
			return fmt.Errorf("root #%d %q is not a directory", i, conf.Roots[i])
		}
	}

	return nil
}

// normalizeAllowedHosts trims, lowercases, unwraps bracketed IPv6,
// drops a trailing dot, and rejects empty, wildcard, URL/path, or
// host:port values. Duplicates collapse silently. IP literals need not be
// listed (the server always allows them) but are accepted when present.
func normalizeAllowedHosts(conf *Config) error {
	seen := make(map[string]struct{}, len(conf.AllowedHosts))
	out := make([]string, 0, len(conf.AllowedHosts))
	for i, raw := range conf.AllowedHosts {
		h := strings.TrimSpace(raw)
		if h == "" {
			return fmt.Errorf("allowed_hosts #%d is invalid: cannot be empty", i)
		}
		if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
			h = strings.TrimSpace(h[1 : len(h)-1])
			if h == "" {
				return fmt.Errorf("allowed_hosts #%d is invalid: must not be empty", i)
			}
		}
		if strings.ContainsAny(h, " \t\r\n/") || strings.Contains(h, "\\") {
			return fmt.Errorf("allowed_hosts #%d %q is invalid: must be a bare hostname or IP", i, raw)
		}
		h = strings.ToLower(h)
		h = strings.TrimSuffix(h, ".")
		if h == "" {
			return fmt.Errorf("allowed_hosts #%d is invalid: must not be empty", i)
		}
		if h == "*" {
			return fmt.Errorf("allowed_hosts #%d is invalid: %q is not allowed", i, raw)
		}
		if strings.Contains(h, ":") {
			ip := h
			if j := strings.LastIndex(ip, "%"); j != -1 {
				ip = ip[:j]
			}
			if net.ParseIP(ip) == nil {
				return fmt.Errorf("allowed_hosts #%d %q is invalid: must be a bare hostname or IP, not host:port", i, raw)
			}
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	conf.AllowedHosts = out
	return nil
}

// getConfigPath returns the config path: explicitPath (the --config flag)
// wins, then CODA_CONFIG, then the per-OS default.
func getConfigPath(explicitPath string) (string, error) {
	if explicitPath != "" {
		return explicitPath, nil
	}
	if p := os.Getenv("CODA_CONFIG"); p != "" {
		return p, nil
	}
	return defaultConfigPath()
}

// defaultConfigPath returns the per-OS default config.yaml location.
func defaultConfigPath() (string, error) {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "coda", ConfigName), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf(
			"config: cannot determine home directory for config path: %w",
			err,
		)
	}
	if home == "" {
		return "", fmt.Errorf("config: empty home directory")
	}
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(home, "AppData", "Roaming", "Coda", ConfigName), nil
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Coda", ConfigName), nil
	default:
		return filepath.Join(home, ".config", "coda", ConfigName), nil
	}
}
