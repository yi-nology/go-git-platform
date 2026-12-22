package gitbackend

import "testing"

func TestNoopLoggerSmoke(t *testing.T) {
	l := NewNoopLogger()
	if l == nil {
		t.Fatal("NewNoopLogger returned nil")
	}
	l.Debug("d", "k", "v")
	l.Info("i", "k", "v")
	l.Warn("w", "k", "v")
	l.Error("e", "k", "v")
}
