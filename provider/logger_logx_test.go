package provider

import "testing"

// TestNewLogxLoggerSmoke pins the provider bridge contract: non-nil and all
// four levels callable without any consumer-installed logx backend (the lazy
// resolution guarantee itself is logx's tested feature).
func TestNewLogxLoggerSmoke(t *testing.T) {
	l := NewLogxLogger("provider-test")
	if l == nil {
		t.Fatal("NewLogxLogger returned nil")
	}
	l.Debug("d", "k", "v")
	l.Info("i", "k", "v")
	l.Warn("w", "k", "v")
	l.Error("e", "k", "v")
}
