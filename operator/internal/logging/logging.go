// Package logging builds the operator's logger. It accepts the zap-style flags operator-sdk's helm-operator
// took (--zap-encoder, --zap-log-level, ...), so existing `extraArgs` keep working, but is built on log/slog.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/go-logr/logr"
)

// Options mirrors the subset of controller-runtime's zap flags that were in use.
type Options struct {
	Encoder string // json (default) or console
	Level   string // debug, info, error, or a positive integer (more verbose)
	Devel   bool   // development mode: console encoder, debug level
}

// New returns a logr.Logger writing to w.
func New(w io.Writer, o Options) (logr.Logger, error) {
	level, err := parseLevel(o.Level)
	if err != nil {
		return logr.Logger{}, err
	}
	enc := strings.ToLower(o.Encoder)
	if o.Devel {
		if enc == "" {
			enc = "console"
		}
		if o.Level == "" {
			level = slog.LevelDebug
		}
	}
	opts := &slog.HandlerOptions{Level: level, ReplaceAttr: replaceLevel}
	switch enc {
	case "", "json":
		return logr.FromSlogHandler(slog.NewJSONHandler(w, opts)), nil
	case "console":
		return logr.FromSlogHandler(slog.NewTextHandler(w, opts)), nil
	default:
		return logr.Logger{}, fmt.Errorf("unknown --zap-encoder %q (want json or console)", o.Encoder)
	}
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "error":
		return slog.LevelError, nil
	}
	// zap accepts a positive integer meaning "V-level up to N"; any value means debug.
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return slog.LevelDebug, nil
	}
	return 0, fmt.Errorf("unknown --zap-log-level %q (want debug, info, error or a positive integer)", s)
}

// replaceLevel writes levels the way zap does: lowercase, with every verbosity below info reported as "debug"
// (logr maps V(n) to slog levels such as DEBUG+3, which would otherwise leak into the log).
func replaceLevel(_ []string, a slog.Attr) slog.Attr {
	if a.Key != slog.LevelKey {
		return a
	}
	l, ok := a.Value.Any().(slog.Level)
	if !ok {
		return a
	}
	switch {
	case l < slog.LevelInfo:
		a.Value = slog.StringValue("debug")
	case l < slog.LevelWarn:
		a.Value = slog.StringValue("info")
	case l < slog.LevelError:
		a.Value = slog.StringValue("warn")
	default:
		a.Value = slog.StringValue("error")
	}
	return a
}
