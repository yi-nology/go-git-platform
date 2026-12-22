package credential

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestSSHKeyHelper_TempKeyFileLifecycle(t *testing.T) {
	h := NewSSHKeyHelper()
	path, err := h.CreateTempKeyFile("PRIVATE-KEY-CONTENT")
	if err != nil {
		t.Fatalf("CreateTempKeyFile: %v", err)
	}
	t.Cleanup(func() { h.CleanupTempFile(path) })

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat temp key file: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("temp key file mode = %o, want 0600", perm)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read temp key file: %v", err)
	}
	if string(data) != "PRIVATE-KEY-CONTENT" {
		t.Fatalf("temp key file content = %q", data)
	}

	h.CleanupTempFile(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("temp key file still exists after cleanup: %v", err)
	}
	h.CleanupTempFile("") // safe no-op
}

func TestSSHKeyHelper_DetectAndExtractFromEncryptedFixture(t *testing.T) {
	encPEM, err := keyFixtures.ReadFile("testdata/enc_ed25519.pem")
	if err != nil {
		t.Fatal(err)
	}
	pubPEM, err := keyFixtures.ReadFile("testdata/enc_ed25519.pub")
	if err != nil {
		t.Fatal(err)
	}
	h := NewSSHKeyHelper()
	if got := h.DetectKeyType(string(encPEM), "pkgcred-pass"); got != "ed25519" {
		t.Fatalf("DetectKeyType = %q, want ed25519", got)
	}
	if got := h.DetectKeyType("not a key", ""); got != "unknown" {
		t.Fatalf("DetectKeyType(garbage) = %q, want unknown", got)
	}
	got, err := h.ExtractPublicKeyFromPrivateKey(string(encPEM), "pkgcred-pass")
	if err != nil {
		t.Fatalf("ExtractPublicKeyFromPrivateKey: %v", err)
	}
	gotFields, wantFields := strings.Fields(got), strings.Fields(string(pubPEM))
	if len(gotFields) < 2 || len(wantFields) < 2 || gotFields[0] != wantFields[0] || gotFields[1] != wantFields[1] {
		t.Fatalf("extracted public key = %q, want %q", got, strings.TrimSpace(string(pubPEM)))
	}
	if _, err := h.ExtractPublicKeyFromPrivateKey(string(encPEM), "wrong-passphrase"); err == nil {
		t.Fatal("wrong passphrase must surface the parse error")
	}
}

func TestSSHKeyHelper_BuildSSHCommandInsecure(t *testing.T) {
	h := &SSHKeyHelper{}
	got := h.BuildSSHCommandInsecure("/tmp/$HOME `id` key")
	if !strings.Contains(got, "StrictHostKeyChecking=no") || !strings.Contains(got, "UserKnownHostsFile=/dev/null") {
		t.Fatalf("insecure command flags missing: %s", got)
	}
	if !strings.Contains(got, `'/tmp/$HOME `+"`id`"+` key'`) {
		t.Fatalf("key path not shell-quoted: %s", got)
	}
}
