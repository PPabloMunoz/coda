package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/ppablomunoz/coda/internal/config"
	apperrors "github.com/ppablomunoz/coda/internal/errors"
)

// settingsApplier is the live-apply surface the settings endpoint drives.
// Main wires the store, runner, and queue through one adapter so the
// handler never depends on the concrete types.
type settingsApplier interface {
	RootPaths() []string
	SetRoots(ctx context.Context, roots []string) error
	SetScanTimeout(d time.Duration)
	SetAutolinkWorkers(n int)
	EnqueueScan(force bool)
}

// settingsConfigDTO is the wire shape of one config layer. ScanTimeout
// travels as a Go duration string ("15m"); the config package's
// time.Duration would otherwise marshal as a nanosecond integer.
type settingsConfigDTO struct {
	Host            string   `json:"host"`
	Port            int      `json:"port"`
	Roots           []string `json:"roots"`
	AllowedHosts    []string `json:"allowed_hosts"`
	ScanTimeout     string   `json:"scan_timeout"`
	AutolinkWorkers int      `json:"autolink_workers"`
}

type settingsSnapshot struct {
	Path            string            `json:"path"`
	File            settingsConfigDTO `json:"file"`
	Effective       settingsConfigDTO `json:"effective"`
	EnvOverrides    map[string]string `json:"env_overrides"`
	RestartRequired []string          `json:"restart_required"`
}

func settingsDTOFromConfig(c *config.Config) settingsConfigDTO {
	dto := settingsConfigDTO{
		Host:            c.Host,
		Port:            c.Port,
		Roots:           c.Roots,
		AllowedHosts:    c.AllowedHosts,
		ScanTimeout:     c.ScanTimeout.String(),
		AutolinkWorkers: c.AutolinkWorkers,
	}
	if dto.Roots == nil {
		dto.Roots = []string{}
	}
	if dto.AllowedHosts == nil {
		dto.AllowedHosts = []string{}
	}
	return dto
}

// settingsInvalidInput builds a 400 whose public message is the specific
// validation failure (a root path, a range), not the generic sentinel
// text — the settings form cannot be corrected from "Invalid input" alone.
func settingsInvalidInput(message string, cause error) error {
	return &apperrors.AppError{
		Code:    apperrors.ErrInvalidInput.Code,
		Message: message,
		Cause:   cause,
	}
}

func canonicalListenHost(s string) string {
	v := normalizeAllowlistEntry(s)
	switch v {
	case "", "0.0.0.0", "::":
		return ""
	}
	return v
}

// snapshotFrom builds the settings response from a validated file config:
// the effective layer applies CODA_* env overrides, and restart_required
// lists host/port when the effective values differ from the listener the
// process started with (those two are never rebound live).
func (h *Handler) snapshotFrom(fileCfg *config.Config) (settingsSnapshot, error) {
	effective, err := config.EffectiveConfig(fileCfg)
	if err != nil {
		return settingsSnapshot{}, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("compute effective settings: %w", err),
		)
	}
	restart := []string{}
	// listenHost/runningPort are set once at construction and never
	// rebound (host/port edits are restart-required), so no lock is
	// needed here — and putSettings already holds settingsMu.
	runningHost, runningPort := h.listenHost, h.runningPort
	if canonicalListenHost(effective.Host) != runningHost {
		restart = append(restart, "host")
	}
	if runningPort != 0 && effective.Port != runningPort {
		restart = append(restart, "port")
	}
	overrides := config.EnvOverrides()
	if overrides == nil {
		overrides = map[string]string{}
	}
	// Report an absolute, cleaned path so the UI's copy button yields a
	// value that works verbatim in a terminal from any directory (a
	// relative CODA_CONFIG would otherwise depend on the caller's cwd).
	path := h.settingsPath
	if abs, absErr := filepath.Abs(path); absErr == nil {
		path = filepath.Clean(abs)
	}
	return settingsSnapshot{
		Path:            path,
		File:            settingsDTOFromConfig(fileCfg),
		Effective:       settingsDTOFromConfig(effective),
		EnvOverrides:    overrides,
		RestartRequired: restart,
	}, nil
}

func (h *Handler) loadSettingsFile() (*config.Config, error) {
	fileCfg, _, err := config.LoadFileConfig(h.log, h.settingsPath)
	if err != nil {
		return nil, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("load settings file: %w", err),
		)
	}
	return fileCfg, nil
}

// getSettings returns the file layer, the effective (env-merged) layer,
// which keys env overrides win, and any restart-required differences.
func (h *Handler) getSettings(c *gin.Context) {
	fileCfg, err := h.loadSettingsFile()
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	snap, err := h.snapshotFrom(fileCfg)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	c.JSON(http.StatusOK, snap)
}

// putSettings validates, persists, and live-applies a full settings
// replacement. Order matters: validate the file layer, write it
// atomically, then apply the effective (env-merged) subset live — roots
// (with a scan enqueued when they changed), scan timeout, workers, and
// the Host allowlist. Host/port are saved but take effect on restart.
func (h *Handler) putSettings(c *gin.Context) {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()

	var dto settingsConfigDTO
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dto); err != nil {
		h.writeAppError(c, settingsInvalidInput(
			"Settings body is invalid: check the field types and remove unknown fields.",
			fmt.Errorf("decode settings body: %w", err)))
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		h.writeAppError(c, settingsInvalidInput(
			"Settings body is invalid: expected a single JSON object.",
			fmt.Errorf("decode settings body: trailing data")))
		return
	}

	timeout, err := time.ParseDuration(strings.TrimSpace(dto.ScanTimeout))
	if err != nil {
		h.writeAppError(c, settingsInvalidInput(
			fmt.Sprintf("scan_timeout %q is invalid: use a Go duration like \"15m\" or \"1h30m\".", dto.ScanTimeout),
			fmt.Errorf("parse scan_timeout: %w", err)))
		return
	}

	candidate := config.Config{
		Host:            dto.Host,
		Port:            dto.Port,
		Roots:           dto.Roots,
		AllowedHosts:    dto.AllowedHosts,
		ScanTimeout:     timeout,
		AutolinkWorkers: dto.AutolinkWorkers,
	}
	if candidate.Roots == nil {
		candidate.Roots = []string{}
	}
	if candidate.AllowedHosts == nil {
		candidate.AllowedHosts = []string{}
	}
	if err := config.ValidateConfig(&candidate); err != nil {
		h.writeAppError(c, settingsInvalidInput(err.Error(), err))
		return
	}

	effective, err := config.EffectiveConfig(&candidate)
	if err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("compute effective settings: %w", err)))
		return
	}

	rootsChanged := !slices.Equal(h.settingsApplier.RootPaths(), effective.Roots)

	if err := config.WriteConfigFile(h.settingsPath, candidate); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("write settings file: %w", err)))
		return
	}

	h.setAllowedHosts(effective.AllowedHosts)
	ctx := c.Request.Context()
	if err := h.settingsApplier.SetRoots(ctx, effective.Roots); err != nil {
		h.writeAppError(c, apperrors.Wrap(
			apperrors.ErrInternal,
			fmt.Errorf("apply settings roots: %w", err)))
		return
	}
	h.settingsApplier.SetScanTimeout(effective.ScanTimeout)
	h.settingsApplier.SetAutolinkWorkers(effective.AutolinkWorkers)
	if rootsChanged {
		h.settingsApplier.EnqueueScan(false)
	}

	snap, err := h.snapshotFrom(&candidate)
	if err != nil {
		h.writeAppError(c, err)
		return
	}
	c.JSON(http.StatusOK, snap)
}

// setAllowedHosts swaps the Host allowlist snapshot live.
func (h *Handler) setAllowedHosts(hosts []string) {
	allowed := make(map[string]struct{}, len(hosts))
	for _, raw := range hosts {
		if v := normalizeAllowlistEntry(raw); v != "" {
			allowed[v] = struct{}{}
		}
	}
	h.hostsMu.Lock()
	defer h.hostsMu.Unlock()
	h.allowedHosts = allowed
}
