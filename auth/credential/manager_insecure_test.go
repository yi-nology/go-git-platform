package credential

import (
	"strings"
	"testing"
)

func TestManager_BuildSSHCommandInsecure(t *testing.T) {
	m := NewManager()
	if got := m.BuildSSHCommandInsecure(""); got != "" {
		t.Fatalf("empty key path must yield empty command, got %q", got)
	}
	got := m.BuildSSHCommandInsecure("/tmp/$HOME `id` key")
	if !strings.Contains(got, "StrictHostKeyChecking=no") || !strings.Contains(got, "UserKnownHostsFile=/dev/null") {
		t.Fatalf("insecure flags missing: %s", got)
	}
	if !strings.Contains(got, `'/tmp/$HOME `+"`id`"+` key'`) {
		t.Fatalf("key path not shell-quoted: %s", got)
	}
}
