package utils

import (
	"fmt"
	"io"
	"os"
	"sync/atomic"
)

// Logger is the shared logging facade used across packages. New and
// NewWithWriter return the stderr-backed implementation; Noop returns one
// that discards everything. Constructors that accept a Logger treat nil as
// Noop (see OrNoop), so call sites never need nil checks.
type Logger interface {
	Info(msg string)
	Error(msg string)
	Infof(format string, args ...any)
	Errorf(format string, args ...any)
	Warn(msg string)
	Warnf(format string, args ...any)
	Debug(msg string)
	Debugf(format string, args ...any)
	SetDebug(enabled bool)
	DebugEnabled() bool
}

type logger struct {
	w     io.Writer
	debug atomic.Bool
}

var (
	_ Logger = (*logger)(nil)
	_ Logger = noopLogger{}
)

// New returns a Logger writing to stderr with debug honors CODA_DEBUG/CODA_LOG_LEVEL.
func New() Logger { return NewWithWriter(os.Stderr) }

// NewWithWriter returns a Logger writing to w with debug honors CODA_DEBUG/CODA_LOG_LEVEL.
func NewWithWriter(w io.Writer) Logger {
	if w == nil {
		w = io.Discard
	}
	l := &logger{w: w}
	l.debug.Store(debugFromEnv())
	return l
}

// Noop returns a Logger that discards all output.
func Noop() Logger { return noopLogger{} }

// OrNoop returns l, or a noop Logger when l is nil, so constructors can
// accept an optional logger and store a non-nil one.
func OrNoop(l Logger) Logger {
	if l == nil {
		return noopLogger{}
	}
	return l
}

// SetDebug toggles debug output (used by tests and CLI flags).
func (l *logger) SetDebug(enabled bool) { l.debug.Store(enabled) }

// DebugEnabled reports whether debug output is enabled.
func (l *logger) DebugEnabled() bool { return l.debug.Load() }

// Info writes an INFO line.
func (l *logger) Info(msg string) { l.print("INFO", msg) }

// Error writes an ERROR line.
func (l *logger) Error(msg string) { l.print("ERROR", msg) }

// Infof writes a formatted INFO line.
func (l *logger) Infof(format string, args ...any) { l.print("INFO", fmt.Sprintf(format, args...)) }

// Errorf writes a formatted ERROR line.
func (l *logger) Errorf(format string, args ...any) { l.print("ERROR", fmt.Sprintf(format, args...)) }

// Warn writes a WARN line.
func (l *logger) Warn(msg string) { l.print("WARN", msg) }

// Warnf writes a formatted WARN line.
func (l *logger) Warnf(format string, args ...any) { l.print("WARN", fmt.Sprintf(format, args...)) }

// Debug writes a DEBUG line when debug is enabled.
func (l *logger) Debug(msg string) {
	if l.debug.Load() {
		l.print("DEBUG", msg)
	}
}

// Debugf writes a formatted DEBUG line when debug is enabled.
func (l *logger) Debugf(format string, args ...any) {
	if l.debug.Load() {
		l.print("DEBUG", fmt.Sprintf(format, args...))
	}
}

// noopLogger discards all output.
type noopLogger struct{}

func (noopLogger) Info(msg string)                   {}
func (noopLogger) Error(msg string)                  {}
func (noopLogger) Infof(format string, args ...any)  {}
func (noopLogger) Errorf(format string, args ...any) {}
func (noopLogger) Warn(msg string)                   {}
func (noopLogger) Warnf(format string, args ...any)  {}
func (noopLogger) Debug(msg string)                  {}
func (noopLogger) Debugf(format string, args ...any) {}
func (noopLogger) SetDebug(enabled bool)             {}
func (noopLogger) DebugEnabled() bool                { return false }
