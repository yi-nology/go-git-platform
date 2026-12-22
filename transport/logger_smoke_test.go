package transport

import (
	"log/slog"
	"testing"

	"github.com/oekit/logx"
)

func TestLoggerImplementationsSmoke(t *testing.T) {
	n := NoopLogger()
	n.Debug("d", "k", "v")
	n.Info("i", "k", "v")
	n.Warn("w", "k", "v")
	n.Error("e", "k", "v")

	var calls []string
	f := LoggerFunc{
		DebugFunc: func(string, ...any) { calls = append(calls, "debug") },
		InfoFunc:  func(string, ...any) { calls = append(calls, "info") },
		WarnFunc:  func(string, ...any) { calls = append(calls, "warn") },
		ErrorFunc: func(string, ...any) { calls = append(calls, "error") },
	}
	f.Debug("d")
	f.Info("i")
	f.Warn("w")
	f.Error("e")
	if len(calls) != 4 {
		t.Fatalf("LoggerFunc calls = %v, want 4 levels", calls)
	}
	LoggerFunc{}.Debug("d")
	LoggerFunc{}.Info("i")
	LoggerFunc{}.Warn("w")
	LoggerFunc{}.Error("e")

	var zero SlogLogger
	zero.Debug("d")
	zero.Info("i")
	zero.Warn("w")
	zero.Error("e")
	if zero.Enabled(logx.LevelInfo) {
		t.Fatal("nil slog logger must not be enabled")
	}
	active := SlogLogger{Logger: slog.New(slog.NewTextHandler(discardWriter{}, nil))}
	active.Debug("d")
	active.Info("i")
	active.Warn("w")
	active.Error("e")
	if !active.Enabled(logx.LevelInfo) || active.Enabled(logx.LevelDebug) {
		t.Fatal("info-level slog logger Enabled mapping mismatch")
	}

	t.Setenv("GO_GIT_PLATFORM_DEBUG", "1")
	debugLogger := NewDebugLogger()
	if debugLogger == nil {
		t.Fatal("NewDebugLogger returned nil")
	}
	if en, ok := debugLogger.(interface{ Enabled(logx.Level) bool }); !ok || !en.Enabled(logx.LevelDebug) {
		t.Fatal("GO_GIT_PLATFORM_DEBUG=1 must enable debug logging")
	}
	t.Setenv("GO_GIT_PLATFORM_DEBUG", "no")
	infoLogger := NewDebugLogger()
	if en, ok := infoLogger.(interface{ Enabled(logx.Level) bool }); !ok || en.Enabled(logx.LevelDebug) {
		t.Fatal("non-debug env must keep debug disabled")
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
